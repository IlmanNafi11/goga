package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// E5: an upstream body past the 32 MB cap is an error, not a silently
// truncated 200. The client gets a 502 envelope and the log records it.
func TestBodyCapUpstreamTooLarge(t *testing.T) {
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		// 32 MB + 1 KB of JSON padding.
		chunk := make([]byte, 1<<20)
		for i := range chunk {
			chunk[i] = 'x'
		}
		for range 32 {
			w.Write(chunk)
		}
		w.Write(chunk[:1024])
	}}
	srv := httptest.NewServer(up)
	defer srv.Close()

	e := newEnv(t)
	e.addProvider(localURL(srv.URL)+"/v1", "sk-up-123456789")

	resp := e.chat(goodBody, e.bearer())
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 for oversized upstream body", resp.StatusCode)
	}
	errBody := decodeError(t, resp)
	if errBody["code"] != "provider_unavailable" {
		t.Fatalf("error code = %v, want provider_unavailable", errBody["code"])
	}
	rows := e.waitLog(1)
	if got := rows[0]["error_code"]; got != "provider_unavailable" {
		t.Fatalf("log error_code = %v, want provider_unavailable", got)
	}
	if got := rows[0]["status"]; got != float64(502) {
		t.Fatalf("log status = %v, want 502", got)
	}
}
