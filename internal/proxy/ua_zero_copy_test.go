package proxy

// ADR-11 regression: the User-Agent read via c.Get is zero-copy (backed by
// fasthttp's per-connection request buffer) and the log is written
// asynchronously. Without cloning, a later request on the same connection
// overwrites the bytes before the batch flushes.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"goga/internal/usagelog"
)

func TestLogUserAgentSurvivesNextRequestOnSameConnection(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }}
	srv := httptest.NewServer(up)
	defer srv.Close()
	// Long flush interval so the batch is still queued while the next request
	// reuses the connection's read buffer.
	e := newEnvWithLogConfig(t, usagelog.Config{FlushInterval: 10 * time.Second})
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")
	base := e.serve()

	client := &http.Client{Timeout: 5 * time.Second}
	send := func(ua string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", strings.NewReader(goodBody))
		req.Header.Set("Authorization", e.bearer())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", ua)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	}
	send("opencode/1.0")
	// Shorter UA reuses the buffer bytes without growing it.
	send("x")
	rows := e.waitLog(2)
	for _, r := range rows {
		if r["user_agent"] == "opencode/1.0" {
			return
		}
	}
	t.Fatalf("user_agent = %q, want opencode/1.0", rows[0]["user_agent"])
}
