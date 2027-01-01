package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/registry"
	"goga/pkg/openaiapi"
)

// sseBuf is the read buffer per upstream chunk; small so bytes leave as soon
// as the provider flushes them (rank 1: streaming must never be buffered whole).
const sseBuf = 4 << 10

// forwardStream relays an SSE completion as a true passthrough: each provider
// chunk is written to the client and flushed before the next is read. Failover
// is allowed only before the first byte. After the first byte, an upstream
// error becomes one SSE error event with the contract envelope, then
// data: [DONE]; the log row keeps status 200 with error_code set and the
// latency sentinel 0.
//
// The log row is submitted from inside the stream writer, when the stream has
// actually ended: fasthttp serves the body after the handler returns, so the
// handler cannot wait for the outcome without delaying the response.
func (p *Proxy) forwardStream(c fiber.Ctx, st *requestState, body []byte, cands []candidate) error {
	ctx, cancel := context.WithCancel(c.Context())

	resp, ok := p.openStream(ctx, c, st, body, cands)
	if !ok {
		cancel()
		return nil // error response already written and logged
	}

	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-cache")
	c.Set("Connection", "keep-alive")
	c.Set("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	streamErr := c.SendStreamWriter(func(w *bufio.Writer) {
		// Idle timeout: cancel the upstream request when no chunk arrives for
		// p.idleTimeout. Starts only once the stream is active (resp is open)
		// and is reset on every line read.
		timer := time.AfterFunc(p.idleTimeout, cancel)
		defer timer.Stop()
		defer cancel()
		defer resp.Body.Close()

		firstByteSent := false
		wroteDone := false
		var finalErr error
		var usage openaiapi.Usage
		var hasUsage bool

		reader := bufio.NewReaderSize(resp.Body, sseBuf)
		for {
			// ReadSlice returns a slice into the reader's buffer (no
			// allocation per line); w.Write copies it before the next read,
			// so the slice stays valid. A line longer than the buffer falls
			// back to ReadBytes, which owns its bytes (plan v13 E7).
			line, err := reader.ReadSlice('\n')
			if err == bufio.ErrBufferFull {
				// ReadSlice consumed the buffer prefix; copy it out (it
				// aliases the reader's buffer) and append the rest read to
				// the delimiter.
				prefix := append([]byte(nil), line...)
				rest, rerr := reader.ReadBytes('\n')
				line = append(prefix, rest...)
				err = rerr
			}
			timer.Reset(p.idleTimeout)
			if len(line) > 0 {
				if u, ok := usageFromEvent(line); ok {
					usage, hasUsage = u, true
				}
				if isDoneEvent(line) {
					wroteDone = true
				}
				if _, werr := w.Write(line); werr != nil {
					finalErr = werr
					break
				}
				if werr := w.Flush(); werr != nil {
					finalErr = werr
					break
				}
				if !firstByteSent {
					// TTFT: ms from request start to the first flushed SSE chunk
					// (same measure as the provider/rule probe's first byte).
					ttft := int(time.Since(st.started).Milliseconds())
					if ttft < 0 {
						ttft = 0
					}
					st.ttftMS = ttft
				}
				firstByteSent = true
			}
			if err != nil {
				if err != io.EOF {
					finalErr = err
				}
				break
			}
		}

		if finalErr != nil {
			// The upstream failed (before or after its first byte): tell the
			// client in-band and keep status 200 per contract O4.
			env := openaiapi.NewError(st.id, openaiapi.CodeProviderUnavailable, "stream provider terputus")
			ev, _ := json.Marshal(env)
			fmt.Fprintf(w, "data: %s\n\n", ev)
			if !wroteDone {
				io.WriteString(w, "data: [DONE]\n\n")
			}
			_ = w.Flush()
		}

		st.status = http.StatusOK
		if finalErr != nil {
			st.errCode = string(openaiapi.CodeProviderUnavailable)
			if firstByteSent {
				st.latencyOverride = true // sentinel 0
			}
		}
		if hasUsage {
			st.prompt, st.completion, st.hasUsage = usage.PromptTokens, usage.CompletionTokens, true
			p.limiter.addTokens(st.principal.APIKeyID, st.policy.Limits, usage.PromptTokens+usage.CompletionTokens)
		}
		p.submitLog(st)
	})
	return streamErr
}

// openStream performs the pre-first-byte phase: selection and failover over
// retryable upstream responses (connect error, 401, 429, 5xx). A
// non-retryable non-200 is relayed as-is: status, Content-Type and body are
// copied to the client like the non-stream path and the request is logged with
// that status. ok=false means the response was already written and logged.
func (p *Proxy) openStream(ctx context.Context, c fiber.Ctx, st *requestState, body []byte, cands []candidate) (*http.Response, bool) {
	for _, cand := range cands {
		if st.attempts >= maxAttempts {
			break
		}
		resp, err := p.streamAttempt(ctx, c, st, body, cand)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusOK && cand.model != "" {
			st.resolvedModel = cand.model
		}
		if retryable(resp.StatusCode, nil) {
			resp.Body.Close()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			// Non-retryable non-200: relay status, Content-Type and body like
			// the non-stream path; do not open an SSE stream for an error.
			payload, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
			ct := resp.Header.Get("Content-Type")
			resp.Body.Close()
			st.status = resp.StatusCode
			st.errCode = codeForStatus(resp.StatusCode)
			if len(payload) > 0 {
				ttft := int(time.Since(st.started).Milliseconds())
				if ttft < 0 {
					ttft = 0
				}
				st.ttftMS = ttft
			}
			p.submitLog(st)
			if ct != "" {
				c.Set("Content-Type", ct)
			}
			c.Status(resp.StatusCode)
			_ = c.Send(payload)
			return nil, false
		}
		return resp, true
	}
	st.status, st.errCode = 502, string(openaiapi.CodeProviderUnavailable)
	p.submitLog(st)
	writeError(c, st.id, openaiapi.CodeProviderUnavailable, "semua connection provider gagal; coba lagi dengan backoff")
	return nil, false
}

// sendAttempt books one attempt against a candidate: records the connection,
// builds the upstream request and performs it, charging the failover state on
// a transport error. Both the non-stream and the stream paths share it.
func (p *Proxy) sendAttempt(ctx context.Context, st *requestState, body []byte, cand candidate, stream bool) (*http.Response, registry.Connection, error) {
	conn := cand.conn
	st.attempts++
	st.conn = &conn
	req, err := buildUpstreamRequest(ctx, st, body, cand, stream)
	if err != nil {
		return nil, conn, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		p.fo.fail(conn.ID)
		return nil, conn, err
	}
	return resp, conn, nil
}

// streamAttempt sends the request to one candidate and returns the open
// upstream response (body still unread) or a transport error.
func (p *Proxy) streamAttempt(ctx context.Context, c fiber.Ctx, st *requestState, body []byte, cand candidate) (*http.Response, error) {
	resp, conn, err := p.sendAttempt(ctx, st, body, cand, true)
	if err != nil {
		return nil, err
	}
	if retryable(resp.StatusCode, nil) {
		p.fo.fail(conn.ID)
	} else {
		p.fo.succeed(conn.ID)
	}
	return resp, nil
}

var (
	sseDataPrefix = []byte("data:")
	sseDone       = []byte("[DONE]")
	// sseUsageKey is the JSON key a usage object always carries; most chunks
	// do not, so the gate skips a JSON parse per line (plan v14 G10).
	sseUsageKey = []byte(`"usage"`)
)

// isDoneEvent reports whether an SSE line is the [DONE] terminator, matching
// the payload exactly rather than by substring: a token whose content contains
// "[DONE]" must not be mistaken for the end of the stream.
func isDoneEvent(line []byte) bool {
	payload, ok := bytes.CutPrefix(bytes.TrimSpace(line), sseDataPrefix)
	if !ok {
		return false
	}
	return bytes.Equal(bytes.TrimSpace(payload), sseDone)
}

// usageFromEvent extracts usage from one SSE data line when present. The JSON
// is parsed only when the line carries a "usage" key; a line without one (the
// common case) costs a byte scan and no allocation.
func usageFromEvent(line []byte) (openaiapi.Usage, bool) {
	payload, ok := bytes.CutPrefix(bytes.TrimSpace(line), sseDataPrefix)
	if !ok {
		return openaiapi.Usage{}, false
	}
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || bytes.Equal(payload, sseDone) {
		return openaiapi.Usage{}, false
	}
	if !bytes.Contains(payload, sseUsageKey) {
		return openaiapi.Usage{}, false
	}
	var v struct {
		Usage *openaiapi.Usage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &v); err != nil || v.Usage == nil {
		return openaiapi.Usage{}, false
	}
	return *v.Usage, true
}
