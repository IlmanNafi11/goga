package console

// Virtual keys admin API tests (Z3, ADR-10): O26 list, O27 create, O28 get,
// O29 update, O30 delete, with grant validation across Access + Registry.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"goga/internal/registry"
)

func vkBody(name, expiresAt string, providerModels string, rules string, limits string, ips string) string {
	if expiresAt == "" {
		expiresAt = "null"
	}
	if providerModels == "" {
		providerModels = "[]"
	}
	if rules == "" {
		rules = "[]"
	}
	if limits == "" {
		limits = `{"max_tokens":null,"max_tokens_period":null,"max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null}`
	}
	if ips == "" {
		ips = "[]"
	}
	return `{"name":"` + name + `","expires_at":` + expiresAt +
		`,"scope":{"provider_models":` + providerModels + `,"routing_rules":` + rules +
		`},"limits":` + limits + `,"allowed_ips":` + ips + `}`
}

// O27/O26/O28/O29/O30 happy path: create issues a one-time key, list is
// paginated and joined to provider/rule names, get returns one view, update
// replaces grants, delete is an idempotent soft revoke.
func TestVirtualKeyCRUDAPI(t *testing.T) {
	e := newEnv(t)
	p1, p2 := seedRuleEnv(t, e)

	// A routing rule to grant.
	resp, v := e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("fast-chat", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create rule = %d %v", resp.StatusCode, v)
	}
	ruleID := toJS(v["id"])

	// Create with two provider models + one rule + limits + allowed IPs -> 201.
	body := vkBody("Claude Code — laptop", "",
		`[{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o-mini"}]`,
		`[`+ruleID+`]`,
		`{"max_tokens":1000000,"max_tokens_period":"1m","max_requests":120,"max_requests_period":"1m","max_ips":5,"max_ips_period":"1h"}`,
		`["203.0.113.24","198.51.100.0/24"]`)
	resp, v = e.do(http.MethodPost, "/admin/api/virtual-keys", body, "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	key, _ := v["api_key"].(string)
	if !strings.HasPrefix(key, "sk-goga-") || v["api_key_prefix"] != key[:12] {
		t.Fatalf("issued = %v", v)
	}
	if v["name"] != "Claude Code — laptop" || v["expires_at"] != nil || v["user_id"] == nil {
		t.Fatalf("issued = %v", v)
	}
	scope, _ := v["scope"].(map[string]any)
	if scope == nil {
		t.Fatalf("scope missing: %v", v)
	}
	models, _ := scope["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("scope.models = %v, want 2", models)
	}
	m0, _ := models[0].(map[string]any)
	if m0["provider_id"] != jsonNum(p1) || m0["provider_name"] != "openai-prod" || m0["provider_missing"] != false || m0["model"] != "gpt-4o" {
		t.Fatalf("scope.models[0] = %v", m0)
	}
	providers, _ := scope["providers"].([]any)
	if len(providers) != 1 {
		t.Fatalf("scope.providers = %v, want 1 grouped provider", providers)
	}
	grp, _ := providers[0].(map[string]any)
	if grp["provider_name"] != "openai-prod" || grp["provider_missing"] != false {
		t.Fatalf("scope.providers[0] = %v", grp)
	}
	if gmodels, _ := grp["models"].([]any); len(gmodels) != 2 {
		t.Fatalf("grouped models = %v, want 2", gmodels)
	}
	rules, _ := scope["routing_rules"].([]any)
	if len(rules) != 1 || rules[0].(map[string]any)["identifier"] != "fast-chat" {
		t.Fatalf("scope.routing_rules = %v", rules)
	}
	limits, _ := v["limits"].(map[string]any)
	if limits["max_tokens"] != float64(1000000) || limits["max_tokens_period"] != "1m" ||
		limits["max_requests"] != float64(120) || limits["max_ips"] != float64(5) || limits["max_ips_period"] != "1h" {
		t.Fatalf("limits = %v", limits)
	}
	ips, _ := v["allowed_ips"].([]any)
	if len(ips) != 2 || ips[0] != "203.0.113.24" || ips[1] != "198.51.100.0/24" {
		t.Fatalf("allowed_ips = %v", ips)
	}
	id := toJS(v["id"])

	// A second key for pagination (with an explicit user).
	u := e.mkUser("owner@example.com")
	resp, v = e.do(http.MethodPost, "/admin/api/virtual-keys",
		`{"name":"second","expires_at":"2030-01-01T00:00:00Z","user_id":`+itoa(u.ID)+
			`,"scope":{"provider_models":[{"provider_id":`+p2+`,"model":"gpt-4o-mini"}],"routing_rules":[]},"limits":{"max_tokens":null,"max_tokens_period":null,"max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null},"allowed_ips":[]}`,
		"ok")
	if resp.StatusCode != 201 {
		t.Fatalf("second create = %d %v", resp.StatusCode, v)
	}
	if v["user_id"] != jsonNum(itoa(u.ID)) {
		t.Fatalf("explicit user_id = %v, want %d", v["user_id"], u.ID)
	}
	secondKey, _ := v["api_key"].(string)
	id2 := toJS(v["id"])

	// List pagination: page 1 size 1 -> first id; page 2 -> second id. No plaintext.
	resp, v = e.do(http.MethodGet, "/admin/api/virtual-keys?page=1&page_size=1", "", "ok")
	if resp.StatusCode != 200 || v["total"] != float64(2) || v["page"] != float64(1) || v["page_size"] != float64(1) {
		t.Fatalf("list = %d %v", resp.StatusCode, v)
	}
	list, _ := v["virtual_keys"].([]any)
	if len(list) != 1 || toJS(list[0].(map[string]any)["id"]) != id {
		t.Fatalf("page 1 = %v, want id %s", list, id)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), key) || strings.Contains(string(raw), secondKey) {
		t.Fatalf("list leaked plaintext key: %s", raw)
	}
	resp, v = e.do(http.MethodGet, "/admin/api/virtual-keys?page=2&page_size=1", "", "ok")
	list, _ = v["virtual_keys"].([]any)
	if resp.StatusCode != 200 || len(list) != 1 || toJS(list[0].(map[string]any)["id"]) != id2 {
		t.Fatalf("page 2 = %d %v", resp.StatusCode, v)
	}

	// Get one (no plaintext).
	resp, v = e.do(http.MethodGet, "/admin/api/virtual-keys/"+id, "", "ok")
	if resp.StatusCode != 200 || v["name"] != "Claude Code — laptop" {
		t.Fatalf("get = %d %v", resp.StatusCode, v)
	}
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), key) {
		t.Fatalf("get leaked plaintext key")
	}
	if v["updated_at"] == nil || v["created_at"] == nil {
		t.Fatalf("timestamps missing: %v", v)
	}

	// Update: full replace (one provider model, two rules).
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("smart-code", p2, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create second rule = %d %v", resp.StatusCode, v)
	}
	ruleID2 := toJS(v["id"])
	resp, v = e.do(http.MethodPut, "/admin/api/virtual-keys/"+id,
		vkBody("Claude Code — desktop", `"2030-01-01T00:00:00Z"`,
			`[{"provider_id":`+p1+`,"model":"gpt-4o"}]`,
			`[`+ruleID+`,`+ruleID2+`]`,
			`{"max_tokens":500,"max_tokens_period":"1d","max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null}`,
			`[]`), "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("update = %d %v", resp.StatusCode, v)
	}
	if v["name"] != "Claude Code — desktop" || v["expires_at"] != "2030-01-01T00:00:00Z" {
		t.Fatalf("updated = %v", v)
	}
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), key) {
		t.Fatalf("update leaked plaintext key")
	}
	scope, _ = v["scope"].(map[string]any)
	if ms, _ := scope["models"].([]any); len(ms) != 1 {
		t.Fatalf("updated scope.models = %v, want 1", ms)
	}
	if rs, _ := scope["routing_rules"].([]any); len(rs) != 2 {
		t.Fatalf("updated scope.routing_rules = %v, want 2", rs)
	}

	// The key still validates after update.
	if _, err := e.access.ValidateAPIKey(t.Context(), key); err != nil {
		t.Fatalf("ValidateAPIKey after update: %v", err)
	}

	// Delete: 204 twice, then unknown id -> 404 not_found.
	for range 2 {
		resp, v = e.do(http.MethodDelete, "/admin/api/virtual-keys/"+id, "", "ok")
		if resp.StatusCode != 204 || v != nil {
			t.Fatalf("delete = %d %v, want 204 empty", resp.StatusCode, v)
		}
	}
	resp, v = e.do(http.MethodDelete, "/admin/api/virtual-keys/9999", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("delete unknown = %d %v", resp.StatusCode, v)
	}
}

// Errors: malformed body 400, missing scope/name/expiry in the past 422,
// unknown provider 404 provider_not_found, unknown model 422, unknown rule
// 404 not_found, unknown user 404 user_not_found, revoked update 422,
// non-numeric id 422, bad pagination 422, no session 401.
func TestVirtualKeyAPIFailures(t *testing.T) {
	e := newEnv(t)
	p1, _ := seedRuleEnv(t, e)
	resp, v := e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("fast-chat", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create rule = %d %v", resp.StatusCode, v)
	}
	ruleID := toJS(v["id"])

	// Create one key for update/revoked checks.
	resp, v = e.do(http.MethodPost, "/admin/api/virtual-keys",
		vkBody("base", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create base = %d %v", resp.StatusCode, v)
	}
	baseID := toJS(v["id"])

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"malformed body", http.MethodPost, "/admin/api/virtual-keys", `not-json`, 400, "invalid_request"},
		{"non-object body", http.MethodPost, "/admin/api/virtual-keys", `[]`, 400, "invalid_request"},
		{"empty name", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), 422, "validation_failed"},
		{"empty scope", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", "", "", "", "", ""), 422, "validation_failed"},
		{"unknown provider", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", "", `[{"provider_id":9999,"model":"gpt-4o"}]`, "", "", ""), 404, "provider_not_found"},
		{"unknown model under provider", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", "", `[{"provider_id":`+p1+`,"model":"nope"}]`, "", "", ""), 422, "validation_failed"},
		{"unknown rule", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", "", "", `[9999]`, "", ""), 404, "not_found"},
		{"unknown explicit user", http.MethodPost, "/admin/api/virtual-keys",
			`{"name":"x","user_id":9999,"scope":{"provider_models":[{"provider_id":` + p1 + `,"model":"gpt-4o"}],"routing_rules":[]},"limits":{},"allowed_ips":[]}`,
			404, "user_not_found"},
		{"expired in the past", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", `"2020-01-01T00:00:00Z"`, `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), 422, "validation_failed"},
		{"bad expiry format", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", `"tomorrow"`, `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), 422, "validation_failed"},
		{"limit without period", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "",
				`{"max_tokens":10,"max_tokens_period":null,"max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null}`, ""),
			422, "validation_failed"},
		{"bad period", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "",
				`{"max_tokens":10,"max_tokens_period":"2m","max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null}`, ""),
			422, "validation_failed"},
		{"bad allowed ip", http.MethodPost, "/admin/api/virtual-keys",
			vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", `["not-an-ip"]`),
			422, "validation_failed"},
		{"get unknown", http.MethodGet, "/admin/api/virtual-keys/9999", "", 404, "not_found"},
		{"get non-numeric id", http.MethodGet, "/admin/api/virtual-keys/abc", "", 422, "validation_failed"},
		{"put unknown", http.MethodPut, "/admin/api/virtual-keys/9999",
			vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), 404, "not_found"},
		{"put non-numeric id", http.MethodPut, "/admin/api/virtual-keys/abc",
			vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), 422, "validation_failed"},
		{"delete non-numeric id", http.MethodDelete, "/admin/api/virtual-keys/abc", "", 422, "validation_failed"},
		{"list page 0", http.MethodGet, "/admin/api/virtual-keys?page=0", "", 422, "validation_failed"},
		{"list page_size 101", http.MethodGet, "/admin/api/virtual-keys?page_size=101", "", 422, "validation_failed"},
		{"list page non-numeric", http.MethodGet, "/admin/api/virtual-keys?page=abc", "", 422, "validation_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, v := e.do(tc.method, tc.path, tc.body, "ok")
			if resp.StatusCode != tc.wantStatus || errorCode(t, v) != tc.wantCode {
				t.Fatalf("%s %s = %d %v, want %d %s", tc.method, tc.path, resp.StatusCode, v, tc.wantStatus, tc.wantCode)
			}
		})
	}

	// Revoke then try to update -> 422 validation_failed with the contract message.
	resp, v = e.do(http.MethodDelete, "/admin/api/virtual-keys/"+baseID, "", "ok")
	if resp.StatusCode != 204 {
		t.Fatalf("revoke = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPut, "/admin/api/virtual-keys/"+baseID,
		vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), "ok")
	if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" ||
		!strings.Contains(v["error"].(map[string]any)["message"].(string), "Revoked keys cannot be changed.") {
		t.Fatalf("update revoked = %d %v, want 422 with 'Revoked keys cannot be changed.'", resp.StatusCode, v)
	}

	// Without session: 401 unauthorized_admin for every method.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/admin/api/virtual-keys", ""},
		{http.MethodPost, "/admin/api/virtual-keys", vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", "")},
		{http.MethodGet, "/admin/api/virtual-keys/1", ""},
		{http.MethodPut, "/admin/api/virtual-keys/1", vkBody("x", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", "")},
		{http.MethodDelete, "/admin/api/virtual-keys/1", ""},
	} {
		resp, v := e.do(tc.method, tc.path, tc.body, "")
		if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
			t.Fatalf("%s %s without session = %d %v, want 401 unauthorized_admin", tc.method, tc.path, resp.StatusCode, v)
		}
	}

	// Unknown rule on update -> 404 not_found.
	resp, v = e.do(http.MethodPost, "/admin/api/virtual-keys",
		vkBody("base2", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, "", "", ""), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create base2 = %d %v", resp.StatusCode, v)
	}
	base2ID := toJS(v["id"])
	resp, v = e.do(http.MethodPut, "/admin/api/virtual-keys/"+base2ID,
		vkBody("base2", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, `[9999]`, "", ""), "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("update unknown rule = %d %v, want 404 not_found", resp.StatusCode, v)
	}
	// Double-check the base rule id is usable by update.
	resp, v = e.do(http.MethodPut, "/admin/api/virtual-keys/"+base2ID,
		vkBody("base2", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, `[`+ruleID+`]`, "", ""), "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("update with rule = %d %v", resp.StatusCode, v)
	}
}

// Creating a key with a provider/model that is later deleted keeps listing it
// with provider_missing=true and empty provider_name; a deleted rule grant is
// omitted from routing_rules.
func TestVirtualKeyViewWithMissingTargets(t *testing.T) {
	e := newEnv(t)
	p1, p2 := seedRuleEnv(t, e)
	resp, v := e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("fast-chat", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create rule = %d %v", resp.StatusCode, v)
	}
	ruleID := toJS(v["id"])

	resp, v = e.do(http.MethodPost, "/admin/api/virtual-keys",
		vkBody("dangling", "",
			`[{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p2+`,"model":"gpt-4o-mini"}]`,
			`[`+ruleID+`]`, "", ""), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	id := toJS(v["id"])

	// Delete provider p2 (cascades its models), delete the rule.
	resp, v = e.do(http.MethodDelete, "/admin/api/providers/"+p2, "", "ok")
	if resp.StatusCode != 204 {
		t.Fatalf("delete provider = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodDelete, "/admin/api/routing-rules/"+ruleID, "", "ok")
	if resp.StatusCode != 204 {
		t.Fatalf("delete rule = %d %v", resp.StatusCode, v)
	}

	resp, v = e.do(http.MethodGet, "/admin/api/virtual-keys/"+id, "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("get = %d %v", resp.StatusCode, v)
	}
	scope, _ := v["scope"].(map[string]any)
	if rs, _ := scope["routing_rules"].([]any); len(rs) != 0 {
		t.Fatalf("deleted rule still listed: %v", rs)
	}
	models, _ := scope["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("scope.models = %v, want 2 stored grants", models)
	}
	// A grant whose provider/model row vanished (provider delete cascades
	// provider_models) can no longer resolve: it stays in scope.models flagged
	// provider_missing and is excluded from the grouped providers view.
	foundMissing := false
	for _, item := range models {
		m, _ := item.(map[string]any)
		if m["provider_missing"] == true {
			if m["provider_name"] != "" || m["model"] != "" {
				t.Fatalf("dangling grant = %v, want provider_missing true / empty name+model", m)
			}
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("grant to deleted provider not flagged in scope.models: %v", models)
	}
	providers, _ := scope["providers"].([]any)
	if len(providers) != 1 {
		t.Fatalf("scope.providers = %v, want only existing provider group", providers)
	}
	_ = p2

	// Grant tables keep the dangling rows (Registry delete never touches Access).
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM api_key_provider_models WHERE api_key_id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("stored provider model grants = %d, want 2 (dangling rows kept)", n)
	}
}

// Duplicate provider_models grant in one request is accepted and de-duplicated;
// a model name is matched case-insensitively (provider_models is NOCASE).
func TestVirtualKeyCreateDeduplicatesAndCaseInsensitiveModel(t *testing.T) {
	e := newEnv(t)
	p1, _ := seedRuleEnv(t, e)
	resp, v := e.do(http.MethodPost, "/admin/api/virtual-keys",
		vkBody("dup", "",
			`[{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"GPT-4O"}]`,
			"", "", ""), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	scope, _ := v["scope"].(map[string]any)
	if ms, _ := scope["models"].([]any); len(ms) != 1 {
		t.Fatalf("scope.models = %v, want 1 after dedupe", ms)
	}
}

// Validation and conflict messages shown to admins must not leak internal
// sentinel prefixes ("access: validation failed:", etc.) or mention the wrong
// resource on a routing rule conflict.
func TestConsoleErrorMessagesClean(t *testing.T) {
	e := newEnv(t)
	p1, _ := seedRuleEnv(t, e)

	// Invalid virtual key body: empty name -> 422 with a clean message.
	resp, v := e.do(http.MethodPost, "/admin/api/virtual-keys", vkBody("", "", "", "", "", ""), "ok")
	if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
		t.Fatalf("invalid virtual key = %d %v, want 422 validation_failed", resp.StatusCode, v)
	}
	msg, _ := v["error"].(map[string]any)["message"].(string)
	if strings.Contains(msg, "validation failed:") || strings.Contains(msg, "access:") {
		t.Fatalf("validation message leaks internal sentinel: %q", msg)
	}
	if !strings.Contains(msg, "Name is required") {
		t.Fatalf("validation message = %q, want the user-facing reason", msg)
	}

	// Duplicate routing rule identifier -> 409 conflict without provider wording.
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules", ruleBody("dup-rule", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create rule = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules", ruleBody("dup-rule", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 409 || errorCode(t, v) != "conflict" {
		t.Fatalf("duplicate rule = %d %v, want 409 conflict", resp.StatusCode, v)
	}
	msg, _ = v["error"].(map[string]any)["message"].(string)
	if strings.Contains(strings.ToLower(msg), "provider") || strings.Contains(strings.ToLower(msg), "connection secret") {
		t.Fatalf("routing rule conflict message mentions provider/connection secret: %q", msg)
	}
}

// The virtual keys list resolves provider/model/rule names for every row:
// with multiple keys across different providers, models and rules, each row
// has its names filled in (the reference lookup is loaded once per request,
// not per row).
func TestListVirtualKeysResolvesNames(t *testing.T) {
	e := newEnv(t)
	p1, p2 := seedRuleEnv(t, e)
	resp, v := e.do(http.MethodPost, "/admin/api/routing-rules", ruleBody("rule-one", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create rule-one = %d %v", resp.StatusCode, v)
	}
	rule1 := toJS(v["id"])
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules", ruleBody("rule-two", p2, "gpt-4o-mini", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create rule-two = %d %v", resp.StatusCode, v)
	}
	rule2 := toJS(v["id"])

	keys := []struct {
		name, body string
		wantProv   string
		wantModel  string
		wantRule   string
	}{
		{"key-one", vkBody("key-one", "", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, `[`+rule1+`]`, "", ""), "openai-prod", "gpt-4o", "rule-one"},
		{"key-two", vkBody("key-two", "", `[{"provider_id":`+p2+`,"model":"gpt-4o-mini"}]`, `[`+rule2+`]`, "", ""), "azure-east", "gpt-4o-mini", "rule-two"},
	}
	for _, k := range keys {
		resp, v := e.do(http.MethodPost, "/admin/api/virtual-keys", k.body, "ok")
		if resp.StatusCode != 201 {
			t.Fatalf("create %s = %d %v", k.name, resp.StatusCode, v)
		}
	}

	resp, v = e.do(http.MethodGet, "/admin/api/virtual-keys?page=1&page_size=10", "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("list = %d %v", resp.StatusCode, v)
	}
	rows, _ := v["virtual_keys"].([]any)
	if len(rows) != 2 {
		t.Fatalf("virtual_keys = %d, want 2", len(rows))
	}
	for _, item := range rows {
		row, _ := item.(map[string]any)
		name, _ := row["name"].(string)
		var want struct{ prov, model, rule string }
		if name == "key-one" {
			want = struct{ prov, model, rule string }{"openai-prod", "gpt-4o", "rule-one"}
		} else {
			want = struct{ prov, model, rule string }{"azure-east", "gpt-4o-mini", "rule-two"}
		}
		scope, _ := row["scope"].(map[string]any)
		models, _ := scope["models"].([]any)
		if len(models) != 1 {
			t.Fatalf("%s scope.models = %v, want 1", name, models)
		}
		m, _ := models[0].(map[string]any)
		if m["provider_name"] != want.prov || m["model"] != want.model || m["provider_missing"] != false {
			t.Fatalf("%s model view = %v, want provider=%s model=%s", name, m, want.prov, want.model)
		}
		rules, _ := scope["routing_rules"].([]any)
		if len(rules) != 1 {
			t.Fatalf("%s scope.routing_rules = %v, want 1", name, rules)
		}
		r, _ := rules[0].(map[string]any)
		if r["identifier"] != want.rule {
			t.Fatalf("%s rule view = %v, want identifier=%s", name, r, want.rule)
		}
		providers, _ := scope["providers"].([]any)
		if len(providers) != 1 {
			t.Fatalf("%s scope.providers = %v, want 1", name, providers)
		}
		pr, _ := providers[0].(map[string]any)
		if pr["provider_name"] != want.prov {
			t.Fatalf("%s provider view = %v, want provider_name=%s", name, pr, want.prov)
		}
	}
}

// K4 end to end: a virtual key with 20 model grants and 5 rule grants is
// created through the console API, which is what the batched validation
// resolves for.
func TestResolveVirtualKeyInputBatchQueries(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.reg.SaveProvider(ctx, 0, "big", "https://big.example.com/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	var pmPairs []string
	for i := range 20 {
		model := "model-" + strconv.Itoa(i)
		if _, err := e.reg.AddModel(ctx, p.ID, registry.ModelInput{Model: model}); err != nil {
			t.Fatalf("AddModel %s: %v", model, err)
		}
		pmPairs = append(pmPairs, `{"provider_id":`+toJS(p.ID)+`,"model":"`+model+`"}`)
	}
	var ruleIDs []string
	for i := range 5 {
		rule, err := e.reg.CreateRule(ctx, registry.RoutingRuleInput{
			Identifier: "rule-" + strconv.Itoa(i),
			Target:     registry.RoutingHopInput{ProviderID: p.ID, Model: "model-0"},
		})
		if err != nil {
			t.Fatalf("CreateRule: %v", err)
		}
		ruleIDs = append(ruleIDs, toJS(rule.ID))
	}

	body := vkBody("bulk", "", `[`+strings.Join(pmPairs, ",")+`]`, `[`+strings.Join(ruleIDs, ",")+`]`, "", "")
	resp, v := e.do(http.MethodPost, "/admin/api/virtual-keys", body, "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	scope, _ := v["scope"].(map[string]any)
	models, _ := scope["models"].([]any)
	if len(models) != 20 {
		t.Fatalf("scope.models = %d, want 20", len(models))
	}
	rules, _ := scope["routing_rules"].([]any)
	if len(rules) != 5 {
		t.Fatalf("scope.routing_rules = %d, want 5", len(rules))
	}
}

// A provider can list more than one page of models (100 per page); granting a
// model beyond the first 100 must resolve it directly instead of scanning pages.
func TestVirtualKeyCreateModelBeyondFirst100(t *testing.T) {
	e := newEnv(t)
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"big","base_url":"https://big.example.com/v1","connections":[{"api_key":"sk-big-123456789","enabled":true}]}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create provider = %d %v", resp.StatusCode, v)
	}
	pID := toJS(v["id"])
	for i := 1; i <= 105; i++ {
		resp, v := e.do(http.MethodPost, "/admin/api/providers/"+pID+"/models",
			`{"model":"model-`+strconvItoa(i)+`"}`, "ok")
		if resp.StatusCode != 201 {
			t.Fatalf("add model %d = %d %v", i, resp.StatusCode, v)
		}
	}
	resp, v = e.do(http.MethodPost, "/admin/api/virtual-keys",
		vkBody("big-grant", "", `[{"provider_id":`+pID+`,"model":"model-105"}]`, "", "", ""), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create with model-105 = %d %v, want 201", resp.StatusCode, v)
	}
	scope, _ := v["scope"].(map[string]any)
	models, _ := scope["models"].([]any)
	if len(models) != 1 {
		t.Fatalf("scope.models = %v, want 1", models)
	}
	m, _ := models[0].(map[string]any)
	if m["model"] != "model-105" || m["provider_missing"] != false {
		t.Fatalf("model view = %v", m)
	}
}

func strconvItoa(i int) string { return strconv.Itoa(i) }
