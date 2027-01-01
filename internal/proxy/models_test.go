package proxy

// GET /v1/models (O25) tests: auth codes, ordered dedup list, method check,
// and no request_log rows.

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"goga/internal/access"
	"goga/internal/registry"
)

func decodeModelIDs(t *testing.T, resp *http.Response) (string, []string) {
	t.Helper()
	defer resp.Body.Close()
	var out struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("body not JSON: %v", err)
	}
	ids := make([]string, 0, len(out.Data))
	for _, d := range out.Data {
		if d.Object != "model" || d.OwnedBy != "goga" || d.Created <= 0 {
			t.Fatalf("model entry = %+v", d)
		}
		ids = append(ids, d.ID)
	}
	return out.Object, ids
}

func TestModelsEndpoint(t *testing.T) {
	e := newEnv(t)
	p1 := e.addProviderWithModels("https://api.example.com/v1", "p1", "gpt-4o", "alpha")
	p2 := e.addProviderWithModels("https://api.example.com/v1", "p2", "gpt-4o-mini", "zeta")
	_ = p2
	e.createRule("zeta-rule", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})
	e.createRule("alpha", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})

	// Missing key -> 401 invalid_api_key; bad key -> 401 invalid_api_key.
	for _, auth := range []string{"", "Bearer not-a-goga-key"} {
		resp := e.do(http.MethodGet, "/v1/models", "", auth)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("auth %q: status = %d (%s), want 401", auth, resp.StatusCode, body)
		}
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &env); err != nil || env.Error.Code != "invalid_api_key" {
			t.Fatalf("auth %q: body = %s", auth, body)
		}
	}

	// Expired key -> 401 api_key_expired.
	issued, err := e.access.IssueAPIKey(t.Context(), e.userID, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE api_keys SET expires_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, issued.ID); err != nil {
		t.Fatal(err)
	}
	resp := e.do(http.MethodGet, "/v1/models", "", "Bearer "+issued.APIKey)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 401 || !strings.Contains(string(body), `"api_key_expired"`) {
		t.Fatalf("expired key = %d %s, want 401 api_key_expired", resp.StatusCode, body)
	}

	// Authenticated GET -> 200 with rule identifiers first (asc), then models (asc), deduped.
	resp = e.do(http.MethodGet, "/v1/models", "", e.bearer())
	if resp.StatusCode != 200 {
		t.Fatalf("GET /v1/models = %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id")
	}
	obj, ids := decodeModelIDs(t, resp)
	if obj != "list" {
		t.Fatalf("object = %q, want list", obj)
	}
	want := []string{"alpha", "zeta-rule", "gpt-4o", "gpt-4o-mini", "zeta"}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids = %v, want %v", ids, want)
		}
	}

	// POST -> 405 invalid_request.
	resp = e.do(http.MethodPost, "/v1/models", "{}", e.bearer())
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 405 || !strings.Contains(string(body), `"invalid_request"`) {
		t.Fatalf("POST /v1/models = %d %s, want 405 invalid_request", resp.StatusCode, body)
	}

	// /v1/models never writes request_log.
	if rows := e.logRows(); len(rows) != 0 {
		t.Fatalf("request_log rows = %d, want 0", len(rows))
	}
}

// G12: O25 does not pass checkVirtualKey. A key whose request limit is already
// exhausted (429 on chat) still lists models: the endpoint enforces auth and
// scope only, per the documented contract.
func TestModelsEndpointSkipsRateLimit(t *testing.T) {
	_, srv := newModelStub(t, "gpt-4o")
	e := newEnv(t)
	_, m1 := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")
	key := e.createVK(access.VirtualKeyInput{
		Name:  "limited",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{m1}},
		Limits: access.VirtualKeyLimitsInput{
			MaxRequests: new(int64(1)), MaxRequestsPeriod: new("1m"),
		},
	})
	// First chat uses the one allowed request.
	resp := e.chat(chatBody("gpt-4o"), "Bearer "+key)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("first chat = %d, want 200", resp.StatusCode)
	}
	// Second chat is rate limited.
	resp = e.chat(chatBody("gpt-4o"), "Bearer "+key)
	resp.Body.Close()
	if resp.StatusCode != 429 {
		t.Fatalf("second chat = %d, want 429", resp.StatusCode)
	}
	// /v1/models is not rate limited.
	for range 3 {
		resp := e.do(http.MethodGet, "/v1/models", "", "Bearer "+key)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("GET /v1/models = %d, want 200 (no rate limit on O25)", resp.StatusCode)
		}
	}
}

// K2: when the registry refs map cannot be loaded, a scoped key must get 503
// apikey_store_unavailable, not 403 model_not_allowed: an empty map is not the
// same as a model with no grants.
func TestScopeDecisionDBErrorReturns503(t *testing.T) {
	up, srv := newModelStub(t, "gpt-4o")
	e := newEnv(t)
	_, m1 := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")
	key := e.createVK(access.VirtualKeyInput{
		Name:  "scoped",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{m1}},
	})

	// Break the refs loader: the next reload fails.
	if _, err := e.db.Exec(`DROP TABLE provider_models`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	e.registry.Invalidate()

	resp := e.chat(chatBody("gpt-4o"), "Bearer "+key)
	defer resp.Body.Close()
	if resp.StatusCode != 503 || errorCodeOf(t, resp) != "apikey_store_unavailable" {
		t.Fatalf("status=%d code=%s, want 503 apikey_store_unavailable", resp.StatusCode, errorCodeOf(t, resp))
	}
	if up.calls.Load() != 0 {
		t.Fatalf("provider called %d times on a refs load failure", up.calls.Load())
	}

	// O25 for a scoped key is also 503 rather than an empty list.
	resp = e.do(http.MethodGet, "/v1/models", "", "Bearer "+key)
	defer resp.Body.Close()
	if resp.StatusCode != 503 || errorCodeOf(t, resp) != "apikey_store_unavailable" {
		t.Fatalf("models status=%d code=%s, want 503 apikey_store_unavailable", resp.StatusCode, errorCodeOf(t, resp))
	}
}

// Empty list is a valid JSON array, not null.
func TestModelsEndpointEmptyList(t *testing.T) {
	e := newEnv(t)
	resp := e.do(http.MethodGet, "/v1/models", "", e.bearer())
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	obj, ids := decodeModelIDs(t, resp)
	if obj != "list" || len(ids) != 0 {
		t.Fatalf("object=%q ids=%v, want empty list", obj, ids)
	}
}
