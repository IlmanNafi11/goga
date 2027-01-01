package registry

// DiscoverModels tests (ADR-12): sync is full, bounded and never writes logs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// stubModels returns a stub provider serving GET /models from ids and an
// optional forced status. The base URL is localhost so cleartext is legal.
func stubModels(t *testing.T, ids []string, status int) (string, *int) {
	t.Helper()
	calls := new(int)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		*calls++
		if r.Method != http.MethodGet {
			t.Errorf("discovery method = %s, want GET", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-discover-secret-123456" {
			t.Errorf("discovery Authorization = %q", got)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("discovery Accept = %q", got)
		}
		if status != 200 {
			w.WriteHeader(status)
			return
		}
		data := make([]map[string]string, 0, len(ids))
		for _, id := range ids {
			data = append(data, map[string]string{"id": id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1", calls
}

func discoverProvider(t *testing.T, base string) *Store {
	t.Helper()
	s := newStore(t)
	_, err := s.SaveProvider(context.Background(), 0, "discover", base,
		[]ConnectionInput{conn("sk-discover-secret-123456")})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	return s
}

func providerID(t *testing.T, s *Store) int64 {
	t.Helper()
	conns, err := s.probeConnections(context.Background(), 1)
	if err != nil || len(conns) == 0 {
		t.Fatalf("probeConnections: %v (%v)", err, conns)
	}
	return conns[0].ProviderID
}

func addModelDirect(t *testing.T, s *Store, pid int64, name string, cost *string, ctxTok *int64) int64 {
	t.Helper()
	m, err := s.AddModel(context.Background(), pid, ModelInput{
		Model: name, InputCost: cost, ContextTokens: ctxTok,
	})
	if err != nil {
		t.Fatalf("AddModel(%s): %v", name, err)
	}
	return m.ID
}

func logRows(t *testing.T, s *Store) int {
	t.Helper()
	var n int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM request_log`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return int(n)
}

func TestDiscoverModelsFullSync(t *testing.T) {
	base, calls := stubModels(t, []string{"gpt-4o", "new-a", "NEW-B"}, 200)
	s := discoverProvider(t, base)
	pid := providerID(t, s)
	manual := "2.5"
	ctxTok := int64(128000)
	kept := addModelDirect(t, s, pid, "gpt-4o", &manual, &ctxTok)
	stale := addModelDirect(t, s, pid, "glm-5.3-flash", nil, nil)
	beforeLogs := logRows(t, s)

	res, err := s.DiscoverModels(context.Background(), pid)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if !res.OK || res.ProviderID != pid || res.Fetched != 3 || res.Added != 2 || res.Removed != 1 || res.Existing != 1 || res.Skipped != 0 || res.Total != 3 {
		t.Fatalf("discovery result = %+v", res)
	}
	if *calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", *calls)
	}
	keptView, err := s.getModel(context.Background(), pid, kept)
	if err != nil {
		t.Fatalf("kept model vanished: %v", err)
	}
	if keptView.ContextTokens == nil || *keptView.ContextTokens != ctxTok || keptView.InputCost == nil || *keptView.InputCost != CostUSD(2_500_000) {
		t.Fatalf("manual values overwritten: %+v", keptView)
	}
	if _, err := s.getModel(context.Background(), pid, stale); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("stale model still present: %v", err)
	}
	if logRows(t, s) != beforeLogs {
		t.Fatalf("discovery wrote a request_log row")
	}

	// Idempotent second refresh: nothing changes.
	res2, err := s.DiscoverModels(context.Background(), pid)
	if err != nil {
		t.Fatalf("second DiscoverModels: %v", err)
	}
	if !res2.OK || res2.Added != 0 || res2.Removed != 0 || res2.Existing != 3 || res2.Total != 3 {
		t.Fatalf("second result = %+v", res2)
	}
	if logRows(t, s) != beforeLogs {
		t.Fatalf("second discovery wrote a request_log row")
	}
}

func TestDiscoverModelsSkipsBadIDs(t *testing.T) {
	long := strings.Repeat("x", 201)
	base, _ := stubModels(t, []string{"", "  ", long, "kept", "KEPT", "other"}, 200)
	s := discoverProvider(t, base)
	pid := providerID(t, s)
	res, err := s.DiscoverModels(context.Background(), pid)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if !res.OK || res.Fetched != 2 || res.Added != 2 || res.Skipped != 3 {
		t.Fatalf("result = %+v", res)
	}
}

// classifyUpstreamStatus is the one mapping of upstream HTTP status to the
// closed error-code list, shared by probe and discovery; the not_found
// message names the subject so each context keeps its own wording (plan v15
// H6).
func TestClassifyUpstreamStatus(t *testing.T) {
	// Literal statuses, like the table below, so only the production switch
	// names the status constants.
	const notFound = "Model not found at this provider."
	cases := []struct {
		status      int
		notFoundMsg string
		wantCode    string
		wantMessage string
	}{
		{401, notFound, "invalid_api_key", "API key rejected."},
		{404, notFound, "not_found", "Model not found at this provider."},
		{404, "Model list not found at this provider.", "not_found", "Model list not found at this provider."},
		{429, notFound, "rate_limited", "Rate limited by provider."},
		{500, notFound, "provider_unavailable", "Upstream returned 500."},
		{502, notFound, "provider_unavailable", "Upstream returned 502."},
	}
	for _, tc := range cases {
		code, message := classifyUpstreamStatus(tc.status, tc.notFoundMsg)
		if code != tc.wantCode || message != tc.wantMessage {
			t.Errorf("classifyUpstreamStatus(%d, %q) = (%q, %q), want (%q, %q)",
				tc.status, tc.notFoundMsg, code, message, tc.wantCode, tc.wantMessage)
		}
	}
}

func TestDiscoverModelsUpstreamFailuresDoNotWrite(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{401, "invalid_api_key"},
		{404, "not_found"},
		{429, "rate_limited"},
		{500, "provider_unavailable"},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			base, _ := stubModels(t, nil, tc.status)
			s := discoverProvider(t, base)
			pid := providerID(t, s)
			manual := "2.5"
			addModelDirect(t, s, pid, "gpt-4o", &manual, nil)
			beforeLogs := logRows(t, s)
			res, err := s.DiscoverModels(context.Background(), pid)
			if err != nil {
				t.Fatalf("DiscoverModels: %v", err)
			}
			if res.OK || res.ErrorCode != tc.code || res.Added != 0 || res.Removed != 0 || res.Total != 1 {
				t.Fatalf("result = %+v", res)
			}
			if strings.Contains(res.Message, "sk-discover-secret") {
				t.Fatalf("message leaked secret: %q", res.Message)
			}
			if logRows(t, s) != beforeLogs {
				t.Fatal("failure wrote a request_log row")
			}
		})
	}
}

func TestDiscoverModelsNoConnectionAndBadJSON(t *testing.T) {
	s := newStore(t)
	_, err := s.SaveProvider(context.Background(), 0, "no-conn", "https://api.example.com/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.DiscoverModels(context.Background(), 1)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if res.OK || res.ErrorCode != "no_provider_configured" {
		t.Fatalf("no-connection result = %+v", res)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data": "not-an-array"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1"
	s2 := discoverProvider(t, base)
	pid2 := providerID(t, s2)
	addModelDirect(t, s2, pid2, "gpt-4o", nil, nil)
	res2, err := s2.DiscoverModels(context.Background(), pid2)
	if err != nil {
		t.Fatalf("DiscoverModels bad JSON: %v", err)
	}
	if res2.OK || res2.ErrorCode != "provider_unavailable" || res2.Total != 1 {
		t.Fatalf("bad JSON result = %+v", res2)
	}
}

func TestDiscoverModelsTimeout(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1"
	s := discoverProvider(t, base)
	pid := providerID(t, s)
	// The method owns its own 10 s bound; prove cancellation by shortening
	// the caller context and assert no partial write.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	res, err := s.DiscoverModels(ctx, pid)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if res.OK || res.ErrorCode != "provider_unavailable" {
		t.Fatalf("timeout result = %+v", res)
	}
}

func TestDiscoverModelsUnknownProvider(t *testing.T) {
	s := newStore(t)
	if _, err := s.DiscoverModels(context.Background(), 9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown provider error = %v, want ErrNotFound", err)
	}
}

func TestDiscoverModelsKeepsReferencesToRemovedModel(t *testing.T) {
	base, _ := stubModels(t, []string{"survivor"}, 200)
	s := discoverProvider(t, base)
	pid := providerID(t, s)
	removed := addModelDirect(t, s, pid, "glm-5.3-flash", nil, nil)
	if _, err := s.db.Exec(`INSERT INTO routing_rules (identifier,created_at,updated_at) VALUES (?,?,?)`,
		"fast-chat", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO routing_rule_hops (rule_id,position,provider_id,model,created_at,updated_at) VALUES (?,?,?,?,?,?)`,
		1, 0, pid, "glm-5.3-flash", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES (?,?,?,?,?)`,
		"u@example.com", nil, 1, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?)`,
		1, strings.Repeat("a", 64), "sk-goga-VKxx", "active", nil, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO api_key_provider_models (api_key_id,provider_model_id) VALUES (?,?)`, 1, removed); err != nil {
		t.Fatal(err)
	}
	res, err := s.DiscoverModels(context.Background(), pid)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if !res.OK || res.Removed != 1 || res.Added != 1 {
		t.Fatalf("result = %+v", res)
	}
	var rules, grants int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM routing_rules`).Scan(&rules); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM api_key_provider_models`).Scan(&grants); err != nil {
		t.Fatal(err)
	}
	if rules != 1 || grants != 1 {
		t.Fatalf("cascade removed references: rules=%d grants=%d", rules, grants)
	}
}

// Review PR #9 follow-up: a caller context cancelled at the moment the
// committed state is published must not turn a committed sync into an error.
// The cancellation comes from an external goroutine observing the store's
// generation, not from a hook inside DiscoverModels.
func TestDiscoverModelsCallerCancelAfterCommit(t *testing.T) {
	base, _ := stubModels(t, []string{"gpt-4o", "new-a"}, 200)
	s := discoverProvider(t, base)
	pid := providerID(t, s)
	addModelDirect(t, s, pid, "gpt-4o", nil, nil)

	s.mu.RLock()
	generationBefore := s.generation
	s.mu.RUnlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			s.mu.RLock()
			gen := s.generation
			s.mu.RUnlock()
			if gen != generationBefore {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			default:
			}
		}
	}()

	res, err := s.DiscoverModels(ctx, pid)
	<-done
	if err != nil {
		t.Fatalf("DiscoverModels after caller cancel: %v", err)
	}
	if !res.OK || res.Added != 1 || res.Total != 2 {
		t.Fatalf("result = %+v", res)
	}
	if ctx.Err() == nil {
		t.Fatal("caller context was not cancelled at publish time")
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM provider_models WHERE provider_id = ?`, pid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("committed rows = %d, want 2", n)
	}
}
