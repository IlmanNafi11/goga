package proxy

// ADR-11: the proxy records client IP (peer socket, never X-Forwarded-For),
// first-byte time and the User-Agent on the request_log row.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLogRecordsClientIPTTFTUserAgent(t *testing.T) {
	up := &stubProvider{}
	up.handler = func(w http.ResponseWriter, r *http.Request) { completionJSON(w, "m") }
	srv := httptest.NewServer(up)
	defer srv.Close()
	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(goodBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", e.bearer())
	req.Header.Set("User-Agent", "opencode/1.0")
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	req.Header.Set("X-Test-Remote-IP", "203.0.113.24")
	resp, err := e.app.Test(req, fiberTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	rows := e.waitLog(1)
	row := rows[0]
	if row["client_ip"] != "203.0.113.24" {
		t.Fatalf("client_ip = %v, want 203.0.113.24 (socket peer, XFF ignored)", row["client_ip"])
	}
	if row["user_agent"] != "opencode/1.0" {
		t.Fatalf("user_agent = %v, want opencode/1.0", row["user_agent"])
	}
	ttft, ok := row["ttft_ms"].(float64)
	if !ok || ttft < 0 {
		t.Fatalf("ttft_ms = %v, want a non-negative number", row["ttft_ms"])
	}
	if latency, _ := row["latency_ms"].(float64); ttft > latency {
		t.Fatalf("ttft_ms %v > latency_ms %v", ttft, latency)
	}
}
