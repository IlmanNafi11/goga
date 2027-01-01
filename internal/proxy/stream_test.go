package proxy

// SSE tests (U6). These run against a real Fiber listener, not app.Test:
// app.Test buffers the whole response, which is exactly the behavior the
// passthrough must not have.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// serve starts the env's Fiber app on a real loopback listener.
func (e *testEnv) serve() string {
	e.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.app.Listener(ln)
	}()
	e.t.Cleanup(func() {
		_ = e.app.Shutdown()
		<-done
	})
	return "http://" + ln.Addr().String()
}

// ssePost sends a streaming request and returns the live response body.
// The 10 s client timeout keeps a buffering proxy a clean test failure
// instead of a hang; every SSE test finishes well within it once the
// passthrough is real.
func ssePost(t *testing.T, base, body, auth string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

const streamBody = `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`

// writeSSE sends chunks as the provider would: one event, then flush.
func writeSSE(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	for _, ev := range events {
		io.WriteString(w, ev)
		fl.Flush()
	}
}

var chunkEvent = "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Halo\"},\"finish_reason\":null}]}\n\n"

// The first provider chunk must reach the client before the provider has
// finished: proves passthrough, not buffer-then-send.
func TestSSEFirstByteBeforeUpstreamFinishes(t *testing.T) {
	release := make(chan struct{})
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, chunkEvent) // first chunk, flushed
		<-release               // provider has NOT finished
		writeSSE(w, "data: [DONE]\n\n")
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	// Registered after srv.Close, so it runs before it (defers are LIFO):
	// a blocked provider handler would otherwise make Close wait forever.
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	first := make(chan string, 1)
	go func() {
		br := bufio.NewReader(resp.Body)
		line, _ := br.ReadString('\n')
		first <- line
	}()
	select {
	case line := <-first:
		if !strings.Contains(line, "chat.completion.chunk") {
			t.Fatalf("first line = %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first chunk not delivered while upstream was still open (response was buffered)")
	}
	close(release)
	rest, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("stream did not end with [DONE]: %q", rest)
	}
}

// An EOF from the provider mid-stream (after first byte) becomes one SSE error
// event with the contract envelope, then [DONE]; status stays 200 and the log
// row records error_code with latency sentinel 0.
func TestSSEMidStreamError(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, chunkEvent)
		w.(http.Flusher).Flush()
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("stub cannot hijack")
			return
		}
		conn, _, _ := hj.Hijack()
		conn.Close() // abrupt upstream close, no [DONE]
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200 (headers already sent)", resp.StatusCode)
	}
	data, _ := io.ReadAll(resp.Body)
	text := string(data)
	if !strings.Contains(text, chunkEvent[:len("data: {\"id\"")]) {
		t.Fatalf("partial chunk not forwarded: %q", text)
	}
	idx := strings.LastIndex(text, "data: {")
	if idx < 0 {
		t.Fatalf("no error event: %q", text)
	}
	last := text[idx:]
	evLine, _, _ := strings.Cut(strings.TrimPrefix(last, "data: "), "\n")
	var env struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(evLine), &env); err != nil {
		t.Fatalf("error event not JSON: %q (%v)", evLine, err)
	}
	for _, k := range []string{"message", "type", "code", "request_id"} {
		if _, ok := env.Error[k]; !ok {
			t.Fatalf("error event missing %q: %v", k, env.Error)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(text), "data: [DONE]") {
		t.Fatalf("stream must end with [DONE]: %q", text)
	}
	row := e.waitLog(1)[0]
	if row["status"] != float64(200) || row["error_code"] == "" || row["latency_ms"] != float64(0) {
		t.Fatalf("log row = %v, want status 200, error_code set, latency 0", row)
	}
}

// 50 concurrent streams through one proxy process stay stable and correct.
func TestSSEConcurrentStreams(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, chunkEvent, chunkEvent, "data: [DONE]\n\n")
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := ssePost(t, base, streamBody, e.bearer())
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if err != nil {
				errs <- err
				return
			}
			if got := strings.Count(string(data), "chat.completion.chunk"); got != 2 {
				errs <- fmt.Errorf("got %d chunks, want 2", got)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// Usage reported by the provider is extracted and logged for a stream.
func TestSSEUsageExtracted(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w,
			chunkEvent,
			"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":3,\"total_tokens\":12}}\n\n",
			"data: [DONE]\n\n")
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	row := e.waitLog(1)[0]
	if row["prompt_tokens"] != float64(9) || row["completion_tokens"] != float64(3) {
		t.Fatalf("usage not logged: %v", row)
	}
	if row["error_code"] != "" || row["status"] != float64(200) {
		t.Fatalf("clean stream row = %v", row)
	}
}

// Failover still applies for a stream when the error is before the first byte.
func TestSSEFailoverPreFirstByte(t *testing.T) {
	bad := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }}
	badSrv := httptest.NewServer(bad)
	defer badSrv.Close()
	good := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, chunkEvent, "data: [DONE]\n\n")
	}}
	goodSrv := httptest.NewServer(good)
	defer goodSrv.Close()
	e := newEnv(t)
	e.addProvider(localURL(badSrv.URL)+"/v1", "sk-bad-123456789")
	e.addProvider(localURL(goodSrv.URL)+"/v1", "sk-good-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(data), "[DONE]") {
		t.Fatalf("status=%d body=%q, want failover to the good stream", resp.StatusCode, data)
	}
	row := e.waitLog(1)[0]
	if row["attempts"] != float64(2) {
		t.Fatalf("attempts = %v, want 2", row["attempts"])
	}
}

// A silent upstream is cut off at the idle timeout: the read is bounded, the
// client gets an in-band error event and [DONE], and the log row records it.
// (Per-connection client-disconnect detection is not exposed by fasthttp's
// RequestCtx, so the idle bound is the documented guarantee tested here.)
func TestSSEIdleTimeout(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, chunkEvent)
		<-r.Context().Done() // then go silent until the proxy gives up
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t, Timeouts{Idle: 300 * time.Millisecond})
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	start := time.Now()
	resp := ssePost(t, base, streamBody, e.bearer())
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	elapsed := time.Since(start)
	if elapsed > 5*time.Second {
		t.Fatalf("idle timeout did not bound the stream: %v", elapsed)
	}
	text := string(data)
	if !strings.Contains(text, "provider_unavailable") || !strings.HasSuffix(strings.TrimSpace(text), "data: [DONE]") {
		t.Fatalf("stream did not end with an error event + [DONE]: %q", text)
	}
	row := e.waitLog(1)[0]
	if row["status"] != float64(200) || row["error_code"] != "provider_unavailable" || row["latency_ms"] != float64(0) {
		t.Fatalf("log row = %v", row)
	}
}

// A non-retryable non-200 on the stream path is relayed as-is: status, body
// and Content-Type from the provider, not an empty 200 SSE stream.
func TestSSENonRetryable400Relayed(t *testing.T) {
	const upstreamBody = `{"error":{"message":"bad model","type":"invalid_request_error"}}`
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, upstreamBody)
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want upstream 400 relayed", resp.StatusCode)
	}
	if string(body) != upstreamBody {
		t.Fatalf("body = %q, want upstream body %q", body, upstreamBody)
	}
	row := e.waitLog(1)[0]
	if row["status"] != float64(400) || row["error_code"] != "invalid_request" {
		t.Fatalf("log row = %v, want status 400 error_code invalid_request", row)
	}
}

// The idle timer must only exist while a stream is active: a slow upstream
// that answers within the connect timeout but takes longer than the idle
// timeout to send its first byte (e.g. a non-stream 400 or a slow reasoning
// start) must not be cut off before SendStreamWriter runs.
func TestSSEIdleTimerStartsAfterUpstreamResponse(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		writeSSE(w, chunkEvent, "data: [DONE]\n\n")
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t, Timeouts{Idle: 100 * time.Millisecond})
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "[DONE]") {
		t.Fatalf("status=%d body=%q, want full stream despite pre-first-byte delay", resp.StatusCode, body)
	}
	row := e.waitLog(1)[0]
	if row["error_code"] != "" || row["status"] != float64(200) {
		t.Fatalf("log row = %v, want clean 200", row)
	}
}

// E6: an upstream that returns 200 then dies before its first byte must still
// produce an in-band error event and [DONE] instead of an empty 200 stream.
func TestSSEPreFirstByteErrorEmitsEvent(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("stub cannot hijack")
			return
		}
		conn, _, _ := hj.Hijack()
		conn.Close() // close before any body byte
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200 (contract O4)", resp.StatusCode)
	}
	if !strings.Contains(string(body), `"error"`) || !strings.Contains(string(body), "data: [DONE]") {
		t.Fatalf("pre-first-byte error body = %q, want an error event and [DONE]", body)
	}
	row := e.waitLog(1)[0]
	if row["error_code"] != "provider_unavailable" {
		t.Fatalf("log row = %v, want error_code provider_unavailable", row)
	}
}

// E6: a token whose content literally contains "[DONE]" must not be treated
// as the stream terminator; the real data: [DONE] must still be written.
func TestSSEDoneTextInsideTokenNotTerminator(t *testing.T) {
	ev := "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"see [DONE] here\"},\"finish_reason\":null}]}\n\n"
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, ev)
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("stub cannot hijack")
			return
		}
		conn, _, _ := hj.Hijack()
		conn.Close() // abrupt close: proxy must add its own [DONE]
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	lines := strings.Split(string(body), "\n")
	hasDone := false
	for _, l := range lines {
		if strings.TrimSpace(l) == "data: [DONE]" {
			hasDone = true
		}
	}
	if !hasDone {
		t.Fatalf("stream body = %q, want a real data: [DONE] terminator", body)
	}
}

// G10: usageFromEvent only parses JSON when the line contains a "usage" key,
// and isDoneEvent only matches the exact [DONE] payload. The fast gate must
// not change any result, including a token whose content contains "usage".
func TestSSEUsageFromEventGate(t *testing.T) {
	cases := []struct {
		name    string
		line    string
		wantOK  bool
		wantTok int
	}{
		{"usage present", `data: {"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":3,"total_tokens":12}}`, true, 12},
		{"no usage key", `data: {"choices":[{"delta":{"content":"hello"}}]}`, false, 0},
		{"usage inside content is not a usage object", `data: {"choices":[{"delta":{"content":"usage"}}]}`, false, 0},
		{"usage as part of another key", `data: {"x_usage":1}`, false, 0},
		{"not a data line", `event: message`, false, 0},
		{"done", `data: [DONE]`, false, 0},
	}
	for _, c := range cases {
		u, ok := usageFromEvent([]byte(c.line + "\n"))
		if ok != c.wantOK || u.TotalTokens != c.wantTok {
			t.Fatalf("%s: usageFromEvent = (%+v, %v), want ok=%v total=%d", c.name, u, ok, c.wantOK, c.wantTok)
		}
	}
}

func TestSSEIsDoneEventGate(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"data: [DONE]\n", true},
		{"data:[DONE]\n", true},
		{"  data:   [DONE]  \n", true},
		{"data: {\"choices\":[{\"delta\":{\"content\":\"see [DONE] here\"}}]}\n", false},
		{"data: [DONE]x\n", false},
		{"event: done\n", false},
		{"data: \n", false},
	}
	for _, c := range cases {
		if got := isDoneEvent([]byte(c.line)); got != c.want {
			t.Fatalf("isDoneEvent(%q) = %v, want %v", c.line, got, c.want)
		}
	}
}

// G10: one forwarded SSE line costs a scan, no JSON parse, no allocation.
func BenchmarkSSE(b *testing.B) {
	line := []byte("data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, ok := usageFromEvent(line); ok {
			b.Fatal("content line reported usage")
		}
		if isDoneEvent(line) {
			b.Fatal("content line reported done")
		}
	}
}

// G10: a fake "usage" token inside content must not be mistaken for a usage
// object, and the stream is forwarded byte-identically.
func TestSSEUsageGateForwardedIntact(t *testing.T) {
	ev := "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"usage\"},\"finish_reason\":null}]}\n\n"
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, ev, "data: [DONE]\n\n")
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), `"content":"usage"`) {
		t.Fatalf("stream body = %q, want the content token intact", body)
	}
	row := e.waitLog(1)[0]
	if row["prompt_tokens"] != nil || row["completion_tokens"] != nil {
		t.Fatalf("fake usage token logged as usage: %v", row)
	}
}

// E7: a line longer than the 4 KB read buffer must be forwarded intact, so
// the ReadSlice fast path needs a fallback for bufio.ErrBufferFull.
func TestSSELongLineForwardedIntact(t *testing.T) {
	long := "data: {\"id\":\"c1\",\"choices\":[{\"delta\":{\"content\":\"" +
		strings.Repeat("y", 12<<10) + "\"}}]}\n\n"
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, long, "data: [DONE]\n\n")
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	resp := ssePost(t, base, streamBody, e.bearer())
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != long+"data: [DONE]\n\n" {
		t.Fatalf("streamed %d bytes, want %d bytes byte-identical", len(body), len(long)+len("data: [DONE]\n\n"))
	}
}
