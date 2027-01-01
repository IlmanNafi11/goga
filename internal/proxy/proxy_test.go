package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/platform"
	"goga/internal/platform/platformtest"
	"goga/internal/registry"
	"goga/internal/usagelog"
	"goga/pkg/openaiapi"
)

// --- fakes: only what cannot run here (upstream provider) ----------------

// stubProvider is a controllable upstream: per-path scripted responses.
type stubProvider struct {
	mu       sync.Mutex
	calls    atomic.Int64
	handler  func(w http.ResponseWriter, r *http.Request)
	lastAuth []string
}

func (p *stubProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.calls.Add(1)
	p.mu.Lock()
	p.lastAuth = append(p.lastAuth, r.Header.Get("Authorization"))
	h := p.handler
	p.mu.Unlock()
	if h == nil {
		http.Error(w, "no handler", 500)
		return
	}
	h(w, r)
}

func (p *stubProvider) auths() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.lastAuth...)
}

// testEnv is a real access/registry/usagelog over a temp SQLite plus a Fiber app.
type testEnv struct {
	t        *testing.T
	db       *platform.DB
	access   *access.Store
	registry *registry.Store
	usagelog *usagelog.Store
	app      *fiber.App
	proxy    *Proxy

	userID int64
	rawKey string
}

func newEnv(t *testing.T, timeouts ...Timeouts) *testEnv {
	t.Helper()
	return newEnvWithLogConfig(t, usagelog.Config{FlushInterval: 20 * time.Millisecond}, timeouts...)
}

// newEnvWithLogConfig is newEnv with an explicit Usage Log config, for tests
// that need the async writer to hold a batch longer than the default.
func newEnvWithLogConfig(t *testing.T, logCfg usagelog.Config, timeouts ...Timeouts) *testEnv {
	t.Helper()
	db := platformtest.OpenDB(t)

	acc := access.New(db)
	u, err := acc.CreateUser(context.Background(), "dev@example.com", "Dev")
	if err != nil {
		t.Fatal(err)
	}
	issued, err := acc.IssueAPIKey(context.Background(), u.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	reg, err := registry.New(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	ul := usagelog.New(db, logCfg)
	t.Cleanup(ul.Close)

	env := &testEnv{t: t, db: db, access: acc, registry: reg, usagelog: ul, userID: u.ID, rawKey: issued.APIKey}
	env.proxy = New(acc, reg, ul, timeouts...)
	env.app = fiber.New()
	// The in-memory test connection always reports peer 0.0.0.0; tests that
	// exercise the allowed-IPs policy pass the intended socket peer via this
	// header, mirroring a real TCP connection from that address.
	env.app.Use(func(c fiber.Ctx) error {
		if ip := c.Get("X-Test-Remote-IP"); ip != "" {
			c.RequestCtx().SetRemoteAddr(&net.TCPAddr{IP: net.ParseIP(ip), Port: 12345})
		}
		return c.Next()
	})
	env.app.All("/v1/chat/completions", env.proxy.Handler())
	env.app.All("/v1/models", env.proxy.ModelsHandler())
	env.app.All("/*", env.proxy.Handler())
	return env
}

// localURL rewrites a test server address to localhost, the only cleartext
// host the schema allows (base_url is https:// or http://localhost:).
func localURL(u string) string {
	u = strings.Replace(u, "127.0.0.1", "localhost", 1)
	return strings.Replace(u, "[::1]", "localhost", 1)
}

// addProvider registers a provider pointing at the given base URL.
func (e *testEnv) addProvider(baseURL string, keys ...string) {
	e.t.Helper()
	var conns []registry.ConnectionInput
	for _, k := range keys {
		conns = append(conns, registry.ConnectionInput{APIKey: k, Enabled: true})
	}
	if _, err := e.registry.SaveProvider(context.Background(), 0, "p-"+strings.TrimPrefix(baseURL, "http://"), baseURL, conns); err != nil {
		e.t.Fatal(err)
	}
}

// newRequest builds one JSON request with the shared test headers;
// do and doFrom run it through the app with the shared test config.
func (e *testEnv) newRequest(method, path, body, auth string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "test-client/1.0")
	return req
}

func (e *testEnv) do(method, path, body, auth string) *http.Response {
	e.t.Helper()
	resp, err := e.app.Test(e.newRequest(method, path, body, auth), fiberTestConfig())
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *testEnv) chat(body, auth string) *http.Response {
	return e.do(http.MethodPost, "/v1/chat/completions", body, auth)
}

func (e *testEnv) bearer() string { return "Bearer " + e.rawKey }

// waitLog polls until the async log has n rows, then returns them.
func (e *testEnv) waitLog(n int) []map[string]any {
	e.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rows := e.logRows()
		if len(rows) >= n {
			return rows
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("log rows = %d, want %d", len(rows), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *testEnv) logRows() []map[string]any {
	e.usagelog.Flush()
	res, err := e.usagelog.Query(context.Background(), usagelog.QueryFilter{Limit: 200})
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]map[string]any, 0, len(res.Rows))
	for _, r := range res.Rows {
		b, _ := json.Marshal(r)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		out = append(out, m)
	}
	return out
}

func decodeError(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var env struct {
		Error map[string]any `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("error body not JSON: %v", err)
	}
	return env.Error
}

const goodBody = `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":false}`

func completionJSON(w http.ResponseWriter, model string) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","created":1766300000,"model":"`+model+
		`","choices":[{"index":0,"message":{"role":"assistant","content":"Halo!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`)
}

// --- tests ----------------------------------------------------------------

// K1: an upstream that flushes headers then stalls the body must not hang the
// non-stream path: the read is bounded by the idle timeout, the attempt fails
// over to the next candidate, and the request finishes fast.
func TestNonStreamBodyStallFailsOver(t *testing.T) {
	stall := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done() // header sent, body never arrives
	}}
	stallSrv := httptest.NewServer(stall)
	defer stallSrv.Close()
	good := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	goodSrv := httptest.NewServer(good)
	defer goodSrv.Close()

	e := newEnv(t, Timeouts{Connect: 300 * time.Millisecond, Idle: 300 * time.Millisecond})
	e.addProvider(localURL(stallSrv.URL)+"/v1", "sk-stall-123456789")
	e.addProvider(localURL(goodSrv.URL)+"/v1", "sk-good-123456789")

	start := time.Now()
	resp := e.chat(goodBody, e.bearer())
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("stalled body was not bounded: %v", elapsed)
	}
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"chat.completion"`) {
		t.Fatalf("status=%d body=%s, want failover to the good provider", resp.StatusCode, body)
	}
	row := e.waitLog(1)[0]
	if row["attempts"] != float64(2) {
		t.Fatalf("attempts = %v, want 2", row["attempts"])
	}
}

func TestNonStreamSuccess(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	srv := httptest.NewServer(up)
	defer srv.Close()

	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")

	resp := e.chat(goodBody, e.bearer())
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id")
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `"chat.completion"`) || !strings.Contains(string(body), `"usage"`) {
		t.Fatalf("body = %s", body)
	}
	if got := up.auths(); len(got) != 1 || got[0] != "Bearer sk-up-123456789" {
		t.Fatalf("upstream auth = %v", got)
	}
	// The provider secret must never reach the client.
	if strings.Contains(string(body), "sk-up-123456789") || strings.Contains(resp.Header.Get("X-Request-Id"), "sk-up") {
		t.Fatal("provider secret leaked to client")
	}

	rows := e.waitLog(1)
	if len(rows) != 1 {
		t.Fatalf("log rows = %d, want exactly 1", len(rows))
	}
	row := rows[0]
	if row["status"] != float64(200) || row["error_code"] != "" || row["attempts"] != float64(1) {
		t.Fatalf("log row = %v", row)
	}
	if row["user_id"] != float64(e.userID) || row["provider_id"] == nil || row["connection_id"] == nil {
		t.Fatalf("log ids = %v", row)
	}
	if row["model"] != "m" || row["endpoint"] != "/v1/chat/completions" {
		t.Fatalf("log fields = %v", row)
	}
	if row["prompt_tokens"] != float64(8) || row["completion_tokens"] != float64(2) {
		t.Fatalf("usage tokens = %v", row)
	}
}

func TestAuthErrors(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name, auth, code string
	}{
		{"missing", "", "invalid_api_key"},
		{"malformed", "Bearer not-a-goga-key", "invalid_api_key"},
		{"wrong scheme", "Basic " + e.rawKey, "invalid_api_key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := e.chat(goodBody, c.auth)
			if resp.StatusCode != 401 {
				t.Fatalf("status = %d, want 401", resp.StatusCode)
			}
			if got := decodeError(t, resp)["code"]; got != c.code {
				t.Fatalf("code = %v, want %s", got, c.code)
			}
		})
	}
	if n := len(e.logRows()); n != 0 {
		t.Fatalf("rejected requests logged %d rows; auth rejections are not client requests", n)
	}
}

func TestExpiredKey(t *testing.T) {
	e := newEnv(t)
	issued, err := e.access.IssueAPIKey(context.Background(), e.userID, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE api_keys SET expires_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, issued.ID); err != nil {
		t.Fatal(err)
	}
	resp := e.chat(goodBody, "Bearer "+issued.APIKey)
	if resp.StatusCode != 401 || decodeError(t, resp)["code"] != "api_key_expired" {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestNoProviderConfigured(t *testing.T) {
	e := newEnv(t)
	resp := e.chat(goodBody, e.bearer())
	if resp.StatusCode != 503 {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if got := decodeError(t, resp)["code"]; got != "no_provider_configured" {
		t.Fatalf("code = %v", got)
	}
	e.waitLog(1) // a completed request is logged even when rejected
}

func TestInvalidRequest(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")

	for _, body := range []string{`not json`, `{"model":"m"}`, `{"messages":[{"role":"user","content":"x"}]}`} {
		resp := e.chat(body, e.bearer())
		if resp.StatusCode != 400 {
			t.Fatalf("body %q: status = %d, want 400", body, resp.StatusCode)
		}
		if code := decodeError(t, resp)["code"]; code != "invalid_request" {
			t.Fatalf("body %q: code = %v", body, code)
		}
	}
	if up.calls.Load() != 0 {
		t.Fatalf("invalid requests reached upstream %d times", up.calls.Load())
	}
}

func TestUnsupportedEndpoint(t *testing.T) {
	e := newEnv(t)
	resp := e.do(http.MethodGet, "/v1/embeddings", "", e.bearer())
	if resp.StatusCode != 404 || decodeError(t, resp)["code"] != "unsupported_endpoint" {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// Failover is error-only (401/429/5xx/timeout) and only before first byte.
func TestFailoverOnErrorStatus(t *testing.T) {
	for _, code := range []int{401, 429, 500, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			bad := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				io.WriteString(w, `{"error":{"message":"upstream"}}`)
			}}
			badSrv := httptest.NewServer(bad)
			defer badSrv.Close()
			good := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
			goodSrv := httptest.NewServer(good)
			defer goodSrv.Close()

			e := newEnv(t)
			e.addProvider(localURL(badSrv.URL)+"/v1", "sk-bad-123456789")
			e.addProvider(localURL(goodSrv.URL)+"/v1", "sk-good-123456789")

			resp := e.chat(goodBody, e.bearer())
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d (%s), want failover to 200", resp.StatusCode, body)
			}
			if bad.calls.Load() == 0 || good.calls.Load() == 0 {
				t.Fatalf("calls bad=%d good=%d, want both tried", bad.calls.Load(), good.calls.Load())
			}
			row := e.waitLog(1)[0]
			if row["attempts"] != float64(2) || row["status"] != float64(200) {
				t.Fatalf("log row = %v, want attempts 2 status 200", row)
			}
		})
	}
}

// A 400 from upstream is the client's fault: returned as-is, no failover.
func TestNoFailoverOnClientError(t *testing.T) {
	first := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"bad model","type":"invalid_request_error"}}`)
	}}
	firstSrv := httptest.NewServer(first)
	defer firstSrv.Close()
	second := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	secondSrv := httptest.NewServer(second)
	defer secondSrv.Close()

	e := newEnv(t)
	e.addProvider(localURL(firstSrv.URL)+"/v1", "sk-a-123456789")
	e.addProvider(localURL(secondSrv.URL)+"/v1", "sk-b-123456789")

	resp := e.chat(goodBody, e.bearer())
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("status = %d, want upstream 400 passed through", resp.StatusCode)
	}
	if second.calls.Load() != 0 {
		t.Fatalf("failover happened on a 400")
	}
	row := e.waitLog(1)[0]
	if row["status"] != float64(400) || row["attempts"] != float64(1) {
		t.Fatalf("log row = %v", row)
	}
}

// At most 3 attempts total; all failing -> provider_unavailable 502.
func TestExhaustedFailover(t *testing.T) {
	var servers []*httptest.Server
	for range 4 { // 4 connections, only 3 may be tried
		up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }}
		srv := httptest.NewServer(up)
		defer srv.Close()
		servers = append(servers, srv)
	}
	e := newEnv(t)
	for i, srv := range servers {
		e.addProvider(localURL(srv.URL)+"/v1", strings.Repeat("sk-"+string(rune('a'+i))+"-", 2)+"12345")
	}
	var logged strings.Builder
	restore := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(restore)
	resp := e.chat(goodBody, e.bearer())
	if resp.StatusCode != 502 || decodeError(t, resp)["code"] != "provider_unavailable" {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(logged.String(), "all connections failed") {
		t.Errorf("failover exhaustion was not logged; got %q", logged.String())
	}
	var total int64
	for _, srv := range servers {
		total += int64(strings.Count(srv.URL, "?")) // keep srv referenced
	}
	row := e.waitLog(1)[0]
	if row["attempts"] != float64(maxAttempts) {
		t.Fatalf("attempts = %v, want %d", row["attempts"], maxAttempts)
	}
	if row["error_code"] != "provider_unavailable" {
		t.Fatalf("error_code = %v", row["error_code"])
	}
}

// A connect failure/timeout is retried like an error status.
func TestFailoverOnConnectError(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close() // nothing listens now
	good := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	goodSrv := httptest.NewServer(good)
	defer goodSrv.Close()

	e := newEnv(t, Timeouts{Connect: 500 * time.Millisecond})
	e.addProvider(localURL(deadURL)+"/v1", "sk-dead-123456789")
	e.addProvider(localURL(goodSrv.URL)+"/v1", "sk-good-123456789")

	resp := e.chat(goodBody, e.bearer())
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200 after failover", resp.StatusCode)
	}
}

// After an error, that connection cools down: the next request tries the
// healthy one first.
func TestCooldownSkipsFailedConnection(t *testing.T) {
	flaky := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }}
	flakySrv := httptest.NewServer(flaky)
	defer flakySrv.Close()
	good := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	goodSrv := httptest.NewServer(good)
	defer goodSrv.Close()

	e := newEnv(t)
	e.addProvider(localURL(flakySrv.URL)+"/v1", "sk-flaky-123456789")
	e.addProvider(localURL(goodSrv.URL)+"/v1", "sk-good-123456789")

	e.chat(goodBody, e.bearer()).Body.Close()
	before := flaky.calls.Load()
	e.chat(goodBody, e.bearer()).Body.Close()
	if flaky.calls.Load() != before {
		t.Fatalf("cooled-down connection was retried (%d -> %d)", before, flaky.calls.Load())
	}
}

// Round-robin spreads requests across healthy connections.
func TestRoundRobin(t *testing.T) {
	var hits [2]atomic.Int64
	var servers [2]*httptest.Server
	for i := range 2 {
		idx := i
		up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
			hits[idx].Add(1)
			completionJSON(w, "m")
		}}
		servers[i] = httptest.NewServer(up)
		defer servers[i].Close()
	}
	e := newEnv(t)
	e.addProvider(localURL(servers[0].URL)+"/v1", "sk-a-123456789")
	e.addProvider(localURL(servers[1].URL)+"/v1", "sk-b-123456789")

	for range 4 {
		e.chat(goodBody, e.bearer()).Body.Close()
	}
	if hits[0].Load() != 2 || hits[1].Load() != 2 {
		t.Fatalf("hits = %d/%d, want 2/2", hits[0].Load(), hits[1].Load())
	}
}

// Upstream error bodies never leak the connection secret.
func TestUpstreamErrorDoesNotLeakSecret(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		io.WriteString(w, `{"error":{"message":"Authorization: Bearer sk-leak-123456789"}}`)
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-leak-123456789")

	resp := e.chat(goodBody, e.bearer())
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "sk-leak-123456789") {
		t.Fatalf("upstream body leaked the secret: %s", body)
	}
	if resp.Header.Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id on error")
	}
}

// The store being down is 503 apikey_store_unavailable, not 401.
func TestStoreUnavailable(t *testing.T) {
	e := newEnv(t)
	e.addProvider("http://localhost:1/v1", "sk-a-123456789")
	if _, err := e.db.Exec(`PRAGMA query_only = ON`); err != nil {
		t.Fatal(err)
	}
	e.db.Close()
	resp := e.chat(goodBody, e.bearer())
	if resp.StatusCode != 503 || decodeError(t, resp)["code"] != "apikey_store_unavailable" {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// Method not allowed on the completions path.
func TestMethodNotAllowed(t *testing.T) {
	e := newEnv(t)
	resp := e.do(http.MethodGet, "/v1/chat/completions", "", e.bearer())
	if resp.StatusCode != 405 {
		t.Fatalf("status = %d, want 405", resp.StatusCode)
	}
}

func intPtr(v int) *int { return &v }

var _ = errors.Is

// Weighted selection: connections with weight 10 and 20 split traffic ≈ 1:2.
func TestWeightedSelection(t *testing.T) {
	var hits [2]atomic.Int64
	var servers [2]*httptest.Server
	for i := range 2 {
		idx := i
		up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
			hits[idx].Add(1)
			completionJSON(w, "m")
		}}
		servers[i] = httptest.NewServer(up)
		defer servers[i].Close()
	}
	e := newEnv(t)
	// Two connections on the same provider, weight 10 vs 20.
	_, err := e.registry.SaveProvider(context.Background(), 0, "weighted", localURL(servers[0].URL)+"/v1",
		[]registry.ConnectionInput{
			{APIKey: "sk-light-123456789", Enabled: true, Weight: intPtr(10)},
		})
	if err != nil {
		t.Fatal(err)
	}
	// Add the second server as a separate provider with weight 20: weighted
	// selection is across the candidate set, and providers share the weights.
	p, err := e.registry.SaveProvider(context.Background(), 0, "weighted-2", localURL(servers[1].URL)+"/v1",
		[]registry.ConnectionInput{
			{APIKey: "sk-heavy-123456789", Enabled: true, Weight: intPtr(20)},
		})
	if err != nil {
		t.Fatal(err)
	}
	_ = p
	for range 300 {
		e.chat(goodBody, e.bearer()).Body.Close()
	}
	// Deterministic smooth weighted round-robin over 300 requests: exactly 100
	// and 200 for weights 10:20.
	if hits[0].Load() != 100 || hits[1].Load() != 200 {
		t.Fatalf("hits = %d/%d, want 100/200 (weight 10:20)", hits[0].Load(), hits[1].Load())
	}
}

// Caller-supplied X-Request-Id values are logged exactly once each: the id
// must not alias fasthttp's recycled request buffer while the async log waits
// for its flush (it would otherwise be overwritten by the next request).
func TestRequestIDNotCorruptedByReuse(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-a-123456789")

	const n = 20
	for i := range n {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(goodBody))
		req.Header.Set("Authorization", e.bearer())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-Id", fmt.Sprintf("reuse-id-%02d", i))
		resp, err := e.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	rows := e.waitLog(n)
	got := map[string]int{}
	for _, r := range rows {
		id, _ := r["request_id"].(string)
		got[id]++
	}
	for i := range n {
		id := fmt.Sprintf("reuse-id-%02d", i)
		if got[id] != 1 {
			t.Fatalf("row %s logged %d times; got ids %v", id, got[id], got)
		}
	}
	if len(rows) != n {
		t.Fatalf("rows = %d, want %d", len(rows), n)
	}
}

// ordered collects orderEach's candidates for the tests that assert on the
// returned slice.
func ordered(f *failover, conns []registry.Connection, live []registry.Connection) []registry.Connection {
	var out []registry.Connection
	f.orderEach(conns, live, nil, func(c registry.Connection) { out = append(out, c) })
	return out
}

// Selection state for connections that no longer exist must not be retained
// forever: after ordering with connections 1,2 then 1,3, id 2 is pruned from
// f.weights and the weighted distribution over 1,3 stays correct.
func TestFailoverPrunesWeightsForRemovedConnections(t *testing.T) {
	f := newFailover(time.Minute)
	c1 := registry.Connection{ID: 1, Weight: 10}
	c2 := registry.Connection{ID: 2, Weight: 20}
	c3 := registry.Connection{ID: 3, Weight: 30}

	ordered(f, []registry.Connection{c1, c2}, []registry.Connection{c1, c2})
	if _, ok := f.weights[2]; !ok {
		t.Fatal("connection 2 missing from weights before removal")
	}
	// Connection 2 is removed; ordering the new set must prune it.
	ordered(f, []registry.Connection{c1, c3}, []registry.Connection{c1, c3})
	if _, ok := f.weights[2]; ok {
		t.Fatalf("weights still retain removed connection 2: %v", f.weights)
	}

	// Distribution over 1 (10) and 3 (30) is 1:3 (reset state first so earlier
	// calls do not skew the count).
	f = newFailover(time.Minute)
	counts := map[int64]int{}
	for range 400 {
		got := ordered(f, []registry.Connection{c1, c3}, []registry.Connection{c1, c3})
		counts[got[0].ID]++
	}
	if counts[1] != 100 || counts[3] != 300 {
		t.Fatalf("weighted distribution = %v, want 100/300 (10:30)", counts)
	}
}

// Regression A7/R2: failover weight pruning is against all live connections,
// not just the current hop subset; ordering a fallback hop must not reset the
// target hop's rotation state (A36).
func TestFailoverWeightsKeptAcrossHopSubsets(t *testing.T) {
	f := newFailover(time.Minute)
	live := []registry.Connection{
		{ID: 1, Weight: 10},
		{ID: 2, Weight: 20},
		{ID: 3, Weight: 10},
	}
	// A hop subset of provider A, then a hop subset of provider B.
	ordered(f, []registry.Connection{live[0], live[1]}, live)
	ordered(f, []registry.Connection{live[2]}, live)
	for _, id := range []int64{1, 2} {
		if _, ok := f.weights[id]; !ok {
			t.Fatalf("hop-subset pruning dropped weight state for connection %d: %v", id, f.weights)
		}
	}

	// Distribution over 300 calls on the first hop stays 100/200.
	var hits [2]int
	for range 300 {
		got := ordered(f, []registry.Connection{live[0], live[1]}, live)
		if got[0].ID == 1 {
			hits[0]++
		} else {
			hits[1]++
		}
		ordered(f, []registry.Connection{live[2]}, live)
	}
	if hits[0] != 100 || hits[1] != 200 {
		t.Fatalf("hits = %d/%d, want 100/200 (weight 10:20)", hits[0], hits[1])
	}
}

// R12-0 characterization: MarshalEnvelope serializes envelopes exactly as the
// internal_error fallback literal in handler.go (empty request id).
func TestMustJSONEnvelopeBytes(t *testing.T) {
	got := openaiapi.MarshalEnvelope(openaiapi.NewError("", openaiapi.CodeInternalError, "internal"))
	want := `{"error":{"message":"internal","type":"server_error","code":"internal_error","param":null,"request_id":""}}`
	if string(got) != want {
		t.Fatalf("MarshalEnvelope = %s, want %s", got, want)
	}
}
