package proxy

// Virtual key policy enforcement tests (Z2, ADR-10): allowed IPs, the three
// in-memory fixed-window rate limits, per-key scope on /v1/chat/completions
// and /v1/models, and the candidate restriction for granted raw models.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/pkg/periods"
)

// addGrantedModel registers a provider with a model and returns the provider
// view plus the provider_models id the grant table references.
func (e *testEnv) addGrantedModel(baseURL, name, model string) (registry.ProviderView, int64) {
	e.t.Helper()
	p := e.addProviderWithModels(baseURL, name, model)
	page, err := e.registry.ListModels(context.Background(), p.ID, 1, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, m := range page.Models {
		if m.Model == model {
			return p, m.ID
		}
	}
	e.t.Fatalf("model %s not found under provider %s", model, name)
	return p, 0
}

// createVK issues a virtual key through Access and returns the plaintext.
func (e *testEnv) createVK(in access.VirtualKeyInput) string {
	e.t.Helper()
	if in.UserID == 0 {
		in.UserID = e.userID
	}
	issued, err := e.access.CreateVirtualKey(context.Background(), in)
	if err != nil {
		e.t.Fatalf("CreateVirtualKey: %v", err)
	}
	return issued.APIKey
}

// doFrom sends a request whose socket peer IP is ip (via the test env's
// remote-addr shim, since app.Test's in-memory connection reports 0.0.0.0).
func (e *testEnv) doFrom(ip, method, path, body, key string) *http.Response {
	e.t.Helper()
	req := e.newRequest(method, path, body, "Bearer "+key)
	req.Header.Set("X-Test-Remote-IP", ip)
	resp, err := e.app.Test(req, fiberTestConfig())
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

// findLogRow returns the newest log row matching status and error_code.
func findLogRow(t *testing.T, rows []map[string]any, status int, code string) map[string]any {
	t.Helper()
	for _, r := range rows {
		if r["status"] == float64(status) && r["error_code"] == code {
			return r
		}
	}
	t.Fatalf("no log row with status=%d error_code=%q in %v", status, code, rows)
	return nil
}

func errorCodeOf(t *testing.T, resp *http.Response) string {
	t.Helper()
	errObj := decodeError(t, resp)
	code, _ := errObj["code"].(string)
	return code
}

func newModelStub(t *testing.T, model string) (*stubProvider, *httptest.Server) {
	t.Helper()
	up := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) { completionJSON(w, model) }}
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	return up, srv
}

// (a) Allowed IPs: a peer IP outside every prefix/CIDR gets 403 ip_not_allowed
// with a log row; X-Forwarded-For is ignored; empty list allows all.
func TestVirtualKeyAllowedIPs(t *testing.T) {
	up, srv := newModelStub(t, "gpt-4o")
	e := newEnv(t)
	_, modelID := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")

	key := e.createVK(access.VirtualKeyInput{
		Name:       "ip-limited",
		Scope:      access.VirtualKeyScopeInput{ProviderModelIDs: []int64{modelID}},
		AllowedIPs: []string{"203.0.113.24", "198.51.100.0/24"},
	})

	// Allowed exact IP.
	resp := e.doFrom("203.0.113.24", http.MethodPost, "/v1/chat/completions", chatBody("gpt-4o"), key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("allowed IP = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
	// Allowed CIDR.
	resp = e.doFrom("198.51.100.77", http.MethodPost, "/v1/chat/completions", chatBody("gpt-4o"), key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("allowed CIDR = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
	callsBefore := up.calls.Load()

	// Disallowed IP -> 403 ip_not_allowed, no upstream call, one log row.
	resp = e.doFrom("203.0.113.25", http.MethodPost, "/v1/chat/completions", chatBody("gpt-4o"), key)
	if resp.StatusCode != 403 || errorCodeOf(t, resp) != "ip_not_allowed" {
		t.Fatalf("disallowed IP = %d, want 403 ip_not_allowed", resp.StatusCode)
	}
	if up.calls.Load() != callsBefore {
		t.Fatalf("provider was called %d times for a rejected IP", up.calls.Load()-callsBefore)
	}
	row := findLogRow(t, e.waitLog(3), 403, "ip_not_allowed")
	if row["provider_id"] != nil || row["connection_id"] != nil || row["attempts"] != float64(1) {
		t.Fatalf("log row for IP rejection = %v", row)
	}

	// Spoofed X-Forwarded-For does not bypass the allowlist.
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatBody("gpt-4o")))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "203.0.113.24")
	req.Header.Set("X-Test-Remote-IP", "192.0.2.10")
	resp, err := e.app.Test(req, fiberTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 403 || errorCodeOf(t, resp) != "ip_not_allowed" {
		t.Fatalf("XFF spoof with disallowed peer IP = %d, want 403 ip_not_allowed", resp.StatusCode)
	}
	if up.calls.Load() != callsBefore {
		t.Fatalf("provider was called for a spoofed XFF request")
	}

	// Empty allowed IPs allows every IP.
	openKey := e.createVK(access.VirtualKeyInput{
		Name:  "ip-open",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{modelID}},
	})
	resp = e.doFrom("192.0.2.10", http.MethodPost, "/v1/chat/completions", chatBody("gpt-4o"), openKey)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("empty allowed IPs = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
}

// (b) max_requests: 2 requests pass, the 3rd is 429 rate_limited with a log
// row and no upstream call.
func TestVirtualKeyRateLimitRequests(t *testing.T) {
	up, srv := newModelStub(t, "gpt-4o")
	e := newEnv(t)
	_, modelID := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")
	key := e.createVK(access.VirtualKeyInput{
		Name:  "req-limited",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{modelID}},
		Limits: access.VirtualKeyLimitsInput{
			MaxRequests: new(int64(2)), MaxRequestsPeriod: new("1m"),
		},
	})
	for i := 1; i <= 2; i++ {
		resp := e.chat(chatBody("gpt-4o"), "Bearer "+key)
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("request %d = %d %s, want 200", i, resp.StatusCode, body)
		}
		resp.Body.Close()
	}
	callsBefore := up.calls.Load()
	resp := e.chat(chatBody("gpt-4o"), "Bearer "+key)
	if resp.StatusCode != 429 || errorCodeOf(t, resp) != "rate_limited" {
		t.Fatalf("3rd request = %d, want 429 rate_limited", resp.StatusCode)
	}
	if up.calls.Load() != callsBefore {
		t.Fatalf("provider called on the rate-limited request")
	}
	row := findLogRow(t, e.waitLog(3), 429, "rate_limited")
	if row["provider_id"] != nil || row["connection_id"] != nil || row["attempts"] != float64(1) {
		t.Fatalf("rate-limit log row = %v", row)
	}
}

// (b) max_ips: distinct IPs count per window; a new IP above the limit is 429
// rate_limited, a repeat of an already-seen IP is still allowed.
func TestVirtualKeyRateLimitIPs(t *testing.T) {
	_, srv := newModelStub(t, "gpt-4o")
	e := newEnv(t)
	_, modelID := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")
	key := e.createVK(access.VirtualKeyInput{
		Name:  "ip-limit",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{modelID}},
		Limits: access.VirtualKeyLimitsInput{
			MaxIPs: new(int64(1)), MaxIPsPeriod: new("1m"),
		},
	})
	// First IP allowed.
	resp := e.doFrom("198.51.100.1", http.MethodPost, "/v1/chat/completions", chatBody("gpt-4o"), key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("first IP = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
	// Same IP again allowed.
	resp = e.doFrom("198.51.100.1", http.MethodPost, "/v1/chat/completions", chatBody("gpt-4o"), key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("same IP again = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
	// Second distinct IP rejected.
	resp = e.doFrom("198.51.100.2", http.MethodPost, "/v1/chat/completions", chatBody("gpt-4o"), key)
	if resp.StatusCode != 429 || errorCodeOf(t, resp) != "rate_limited" {
		t.Fatalf("second IP = %d, want 429 rate_limited", resp.StatusCode)
	}
}

// (b) max_tokens: tokens reported by the provider accumulate; once the sum
// reaches the limit, the next request is 429 rate_limited.
func TestVirtualKeyRateLimitTokens(t *testing.T) {
	_, srv := newModelStub(t, "gpt-4o") // reports usage 8 + 2 = 10 tokens
	e := newEnv(t)
	_, modelID := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")
	key := e.createVK(access.VirtualKeyInput{
		Name:  "tok-limit",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{modelID}},
		Limits: access.VirtualKeyLimitsInput{
			MaxTokens: new(int64(10)), MaxTokensPeriod: new("1m"),
		},
	})
	// First request passes and consumes 10 tokens (sum == limit).
	resp := e.chat(chatBody("gpt-4o"), "Bearer "+key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("first request = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
	e.waitLog(1)
	// Next request is rejected once the window has reached the limit.
	resp = e.chat(chatBody("gpt-4o"), "Bearer "+key)
	if resp.StatusCode != 429 || errorCodeOf(t, resp) != "rate_limited" {
		t.Fatalf("next request after token limit = %d, want 429 rate_limited", resp.StatusCode)
	}
	resp.Body.Close()
}

// (c) Scope on chat: a restricted key may only call granted rule identifiers
// or granted (provider_id, model) pairs; everything else is 403
// model_not_allowed with one log row and no upstream call. A key with no
// grants is an unrestricted legacy key.
func TestVirtualKeyScopeChat(t *testing.T) {
	up, srv := newModelStub(t, "gpt-4o")
	e := newEnv(t)
	p1, m1 := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")
	_, _ = e.addGrantedModel(localURL(srv.URL)+"/v1", "p1b", "gpt-4o-mini")
	rule := e.createRule("fast-chat", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})
	e.createRule("other-rule", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})

	key := e.createVK(access.VirtualKeyInput{
		Name:  "scoped",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{m1}, RuleIDs: []int64{rule.ID}},
	})
	// Granted raw model -> 200.
	resp := e.chat(chatBody("gpt-4o"), "Bearer "+key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("granted model = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
	// Granted rule identifier -> 200.
	resp = e.chat(chatBody("fast-chat"), "Bearer "+key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("granted rule = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
	callsBefore := up.calls.Load()
	// Ungranted raw model -> 403 model_not_allowed.
	resp = e.chat(chatBody("gpt-4o-mini"), "Bearer "+key)
	if resp.StatusCode != 403 || errorCodeOf(t, resp) != "model_not_allowed" {
		t.Fatalf("ungranted model = %d, want 403 model_not_allowed", resp.StatusCode)
	}
	// Ungranted rule identifier -> 403 model_not_allowed.
	resp = e.chat(chatBody("other-rule"), "Bearer "+key)
	if resp.StatusCode != 403 || errorCodeOf(t, resp) != "model_not_allowed" {
		t.Fatalf("ungranted rule = %d, want 403 model_not_allowed", resp.StatusCode)
	}
	// Unknown model -> 403 model_not_allowed.
	resp = e.chat(chatBody("nope"), "Bearer "+key)
	if resp.StatusCode != 403 || errorCodeOf(t, resp) != "model_not_allowed" {
		t.Fatalf("unknown model = %d, want 403 model_not_allowed", resp.StatusCode)
	}
	if up.calls.Load() != callsBefore {
		t.Fatalf("provider called %d times for scope rejections", up.calls.Load()-callsBefore)
	}
	rows := e.waitLog(5)
	scopeRows := 0
	for _, row := range rows {
		if row["status"] == float64(403) && row["error_code"] == "model_not_allowed" {
			scopeRows++
			if row["provider_id"] != nil || row["connection_id"] != nil {
				t.Fatalf("scope rejection row should have no provider/connection: %v", row)
			}
		}
	}
	if scopeRows != 3 {
		t.Fatalf("scope rejection rows = %d, want 3", scopeRows)
	}

	// Legacy key (no grants) can call any model.
	resp = e.chat(chatBody("gpt-4o-mini"), e.bearer())
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("legacy key = %d %s, want 200", resp.StatusCode, body)
	}
	resp.Body.Close()
}

// (c) candidates: when the same raw model exists on two providers and only one
// is granted, only that provider's connection is used.
func TestVirtualKeyScopeRestrictsProviders(t *testing.T) {
	upA, srvA := newModelStub(t, "shared-model")
	upB, srvB := newModelStub(t, "shared-model")
	e := newEnv(t)
	_, mA := e.addGrantedModel(localURL(srvA.URL)+"/v1", "pA", "shared-model")
	_, _ = e.addGrantedModel(localURL(srvB.URL)+"/v1", "pB", "shared-model")

	key := e.createVK(access.VirtualKeyInput{
		Name:  "only-a",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{mA}},
	})
	for range 4 {
		resp := e.chat(chatBody("shared-model"), "Bearer "+key)
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("chat = %d %s, want 200", resp.StatusCode, body)
		}
		resp.Body.Close()
	}
	if upA.calls.Load() == 0 || upB.calls.Load() != 0 {
		t.Fatalf("calls A=%d B=%d, want A>0 and B=0 (only granted provider)", upA.calls.Load(), upB.calls.Load())
	}
}

// (d) Scoped GET /v1/models: a restricted key sees only granted rule
// identifiers (sorted) then granted provider models (sorted, deduped). A
// legacy key sees everything.
func TestVirtualKeyScopedModelsEndpoint(t *testing.T) {
	_, srv := newModelStub(t, "gpt-4o")
	e := newEnv(t)
	p1, m1 := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1", "gpt-4o")
	_, m2 := e.addGrantedModel(localURL(srv.URL)+"/v1", "p1b", "gpt-4o-mini")
	e.createRule("zeta-rule", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})
	ruleAlpha := e.createRule("alpha-rule", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})
	_ = m2

	key := e.createVK(access.VirtualKeyInput{
		Name:  "models-scoped",
		Scope: access.VirtualKeyScopeInput{ProviderModelIDs: []int64{m1}, RuleIDs: []int64{ruleAlpha.ID}},
	})
	resp := e.do(http.MethodGet, "/v1/models", "", "Bearer "+key)
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /v1/models = %d %s, want 200", resp.StatusCode, body)
	}
	_, ids := decodeModelIDs(t, resp)
	want := []string{"alpha-rule", "gpt-4o"}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] {
		t.Fatalf("scoped /v1/models ids = %v, want %v", ids, want)
	}

	// Legacy key still sees everything.
	resp = e.do(http.MethodGet, "/v1/models", "", e.bearer())
	_, all := decodeModelIDs(t, resp)
	if len(all) != 4 {
		t.Fatalf("legacy /v1/models ids = %v, want 4 items", all)
	}
}

func fiberTestConfig() fiber.TestConfig {
	return fiber.TestConfig{Timeout: 5 * time.Second}
}

// Fixed-window rate limit: once the period bucket rolls over, the counters
// reset and requests are allowed again.
func TestVirtualKeyRateLimitWindowReset(t *testing.T) {
	rl := newRateLimiter()
	now := time.Date(2026, 12, 27, 10, 0, 5, 0, time.UTC)
	rl.now = func() time.Time { return now }
	lim := access.VirtualKeyLimitsView{MaxRequests: new(int64(1)), MaxRequestsPeriod: new("1m")}

	if !rl.take(42, "203.0.113.1", lim) {
		t.Fatal("first request within window rejected")
	}
	if rl.take(42, "203.0.113.1", lim) {
		t.Fatal("second request within the same window allowed")
	}
	// Advance into the next minute bucket: the counter resets.
	now = now.Add(time.Minute)
	if !rl.take(42, "203.0.113.1", lim) {
		t.Fatal("request after window reset rejected")
	}
}

// Rate limiter state must not be retained forever for keys that stopped
// sending traffic: entries idle for more than the longest window (30d) are
// evicted when the next request is evaluated.
func TestRateLimiterEvictsIdleKeys(t *testing.T) {
	rl := newRateLimiter()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	rl.now = func() time.Time { return now }
	lim := access.VirtualKeyLimitsView{MaxRequests: new(int64(5)), MaxRequestsPeriod: new("1m")}

	for id := int64(1); id <= 3; id++ {
		if !rl.take(id, "203.0.113.1", lim) {
			t.Fatalf("key %d first request rejected", id)
		}
	}
	if len(rl.windows) != 3 {
		t.Fatalf("windows = %d, want 3", len(rl.windows))
	}

	now = now.Add(31 * 24 * time.Hour)
	if !rl.take(4, "203.0.113.1", lim) {
		t.Fatal("key 4 first request rejected")
	}
	for id := int64(1); id <= 3; id++ {
		if _, ok := rl.windows[id]; ok {
			t.Errorf("idle key %d still retained after 31 days", id)
		}
	}
	if _, ok := rl.windows[4]; !ok {
		t.Fatal("active key 4 missing from windows")
	}
}

// A key whose policy becomes unlimited must not keep its limiter entry: the
// window is dropped once the key is seen without limits (#23: bounded leak).
func TestLimiterStaleEntryPrunedWhenLimitRemoved(t *testing.T) {
	rl := newRateLimiter()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	rl.now = func() time.Time { return now }
	limited := access.VirtualKeyLimitsView{MaxRequests: new(int64(1)), MaxRequestsPeriod: new("1m")}
	unlimited := access.VirtualKeyLimitsView{}

	if !rl.take(7, "203.0.113.1", limited) {
		t.Fatal("first limited request rejected")
	}
	if len(rl.windows) != 1 {
		t.Fatalf("windows = %d, want 1 while limited", len(rl.windows))
	}
	// Limit removed: the next take (and addTokens) sees unlimited and drops it.
	if !rl.take(7, "203.0.113.1", unlimited) {
		t.Fatal("unlimited take rejected")
	}
	if len(rl.windows) != 0 {
		t.Fatalf("windows = %d after limit removed, want 0", len(rl.windows))
	}
	// Tokens recorded after the removal must not resurrect the entry.
	rl.addTokens(7, unlimited, 10)
	if len(rl.windows) != 0 {
		t.Fatalf("windows = %d after addTokens on unlimited key, want 0", len(rl.windows))
	}
}

// Pruning is time-based, not per request: taking with many keys must not scan
// the whole window map every time (#20: 93 µs/request at 10k keys).
func TestLimiterPruneIsTimeBased(t *testing.T) {
	rl := newRateLimiter()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	rl.now = func() time.Time { return now }
	lim := access.VirtualKeyLimitsView{MaxRequests: new(int64(1000)), MaxRequestsPeriod: new("1m")}
	for id := int64(1); id <= 1000; id++ {
		rl.take(id, "203.0.113.1", lim)
	}
	rl.take(1001, "203.0.113.1", lim) // right after the sweep
	scans := rl.prunes
	rl.take(1002, "203.0.113.1", lim)
	if rl.prunes != scans {
		t.Fatalf("pruned again within the interval (%d -> %d), want time-based only", scans, rl.prunes)
	}
	now = now.Add(rateLimiterPruneInterval)
	for id := int64(2001); id <= 2010; id++ {
		rl.take(id, "203.0.113.1", lim)
	}
	if rl.prunes != scans+1 {
		t.Fatalf("prunes = %d after the interval, want one more sweep (%d)", rl.prunes, scans+1)
	}
}

// #27: the proxy derives every period window from pkg/periods, so the codes
// and lengths have one source; an unknown code yields no window.
func TestPeriodDurationMatchesPkgPeriods(t *testing.T) {
	for _, p := range periods.All {
		if got := periodDuration(p.Code); got != p.Duration || got <= 0 {
			t.Errorf("periodDuration(%q) = %v, want %v", p.Code, got, p.Duration)
		}
	}
	if got := periodDuration("2m"); got != 0 {
		t.Errorf("periodDuration(unknown) = %v, want 0", got)
	}
}
