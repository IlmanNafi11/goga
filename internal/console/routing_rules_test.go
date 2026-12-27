package console

// O19-O23 routing rules CRUD through the console API (Y5, ADR-9).

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// seedRuleEnv creates two providers with models through the API and returns
// their ids as JSON number text plus the provider id for convenience.
func seedRuleEnv(t *testing.T, e *env) (p1, p2 string) {
	t.Helper()
	for i, name := range []string{"openai-prod", "azure-east"} {
		resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
			`{"name":"`+name+`","base_url":"https://`+name+`.example.com/v1","connections":[{"api_key":"sk-`+name+`-123456789","enabled":true}]}`, "ok")
		if resp.StatusCode != 200 {
			t.Fatalf("create provider %s = %d %v", name, resp.StatusCode, v)
		}
		pid := toJS(v["id"])
		for _, m := range []string{"gpt-4o", "gpt-4o-mini"} {
			resp, v = e.do(http.MethodPost, "/admin/api/providers/"+pid+"/models", `{"model":"`+m+`"}`, "ok")
			if resp.StatusCode != 201 {
				t.Fatalf("add model %s/%s = %d %v", name, m, resp.StatusCode, v)
			}
		}
		if i == 0 {
			p1 = pid
		} else {
			p2 = pid
		}
	}
	return p1, p2
}

func ruleBody(identifier, targetProvider, targetModel, fallbacks string) string {
	return `{"identifier":"` + identifier + `","target":{"provider_id":` + targetProvider + `,"model":"` + targetModel + `"},"fallbacks":` + fallbacks + `}`
}

// O20/O19/O21/O22/O23 happy path through the console, including pagination,
// full-replace update and delete.
func TestRoutingRuleCRUDAPI(t *testing.T) {
	e := newEnv(t)
	p1, p2 := seedRuleEnv(t, e)

	// Create with target + two fallbacks -> 201 view.
	resp, v := e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("fast-chat", p1, "gpt-4o", `[{"provider_id":`+p2+`,"model":"gpt-4o-mini"},{"provider_id":`+p1+`,"model":"gpt-4o-mini"}]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	if v["identifier"] != "fast-chat" {
		t.Fatalf("created = %v", v)
	}
	target, _ := v["target"].(map[string]any)
	if target["provider_id"] != jsonNum(p1) || target["provider_name"] != "openai-prod" ||
		target["provider_missing"] != false || target["model"] != "gpt-4o" {
		t.Fatalf("target = %v", target)
	}
	fbs, _ := v["fallbacks"].([]any)
	if len(fbs) != 2 {
		t.Fatalf("fallbacks = %v", fbs)
	}
	fb0, _ := fbs[0].(map[string]any)
	if fb0["provider_id"] != jsonNum(p2) || fb0["provider_name"] != "azure-east" || fb0["model"] != "gpt-4o-mini" {
		t.Fatalf("fallback 0 = %v", fb0)
	}
	if v["created_at"] == "" || v["updated_at"] == "" {
		t.Fatalf("timestamps missing: %v", v)
	}
	id := toJS(v["id"])
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "sk-openai-prod") || strings.Contains(string(raw), "sk-azure-east") {
		t.Fatalf("rule response leaked provider secret: %s", raw)
	}

	// Second rule for pagination.
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("smart-code", p2, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("second create = %d %v", resp.StatusCode, v)
	}
	if fbs, ok := v["fallbacks"].([]any); !ok || len(fbs) != 0 {
		t.Fatalf("empty fallbacks = %v, want []", v["fallbacks"])
	}
	id2 := toJS(v["id"])

	// List pagination.
	resp, v = e.do(http.MethodGet, "/admin/api/routing-rules?page=1&page_size=1", "", "ok")
	if resp.StatusCode != 200 || v["total"] != float64(2) || v["page"] != float64(1) || v["page_size"] != float64(1) {
		t.Fatalf("list = %d %v", resp.StatusCode, v)
	}
	rules, _ := v["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("page 1 rules = %v", rules)
	}
	first, _ := rules[0].(map[string]any)
	if toJS(first["id"]) != id {
		t.Fatalf("page 1 first id = %v, want %s", first["id"], id)
	}
	resp, v = e.do(http.MethodGet, "/admin/api/routing-rules?page=2&page_size=1", "", "ok")
	rules, _ = v["rules"].([]any)
	if resp.StatusCode != 200 || len(rules) != 1 || toJS(rules[0].(map[string]any)["id"]) != id2 {
		t.Fatalf("page 2 = %d %v", resp.StatusCode, v)
	}

	// Get one.
	resp, v = e.do(http.MethodGet, "/admin/api/routing-rules/"+id, "", "ok")
	if resp.StatusCode != 200 || v["identifier"] != "fast-chat" {
		t.Fatalf("get = %d %v", resp.StatusCode, v)
	}

	// Update is a full replace: identifier, target, fallbacks.
	resp, v = e.do(http.MethodPut, "/admin/api/routing-rules/"+id,
		ruleBody("fast-chat-v2", p2, "gpt-4o", `[{"provider_id":`+p1+`,"model":"gpt-4o"}]`), "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("update = %d %v", resp.StatusCode, v)
	}
	if v["identifier"] != "fast-chat-v2" {
		t.Fatalf("updated identifier = %v", v["identifier"])
	}
	updTarget, _ := v["target"].(map[string]any)
	if updTarget["provider_id"] != jsonNum(p2) {
		t.Fatalf("updated target = %v", updTarget)
	}
	updFbs, _ := v["fallbacks"].([]any)
	if len(updFbs) != 1 {
		t.Fatalf("updated fallbacks = %v", updFbs)
	}

	// Delete: 204, second delete 404 not_found.
	resp, _ = e.do(http.MethodDelete, "/admin/api/routing-rules/"+id, "", "ok")
	if resp.StatusCode != 204 {
		t.Fatalf("delete = %d, want 204", resp.StatusCode)
	}
	resp, v = e.do(http.MethodDelete, "/admin/api/routing-rules/"+id, "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("delete again = %d %v, want 404 not_found", resp.StatusCode, v)
	}

	// Unknown rule get/update -> 404 not_found.
	resp, v = e.do(http.MethodGet, "/admin/api/routing-rules/9999", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("get unknown = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPut, "/admin/api/routing-rules/9999", ruleBody("x", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("update unknown = %d %v", resp.StatusCode, v)
	}
}

// O20/O22 error mapping: 400 invalid body, 409 conflict, 422 validation,
// 404 provider_not_found, 422 non-numeric id, 401 without session.
func TestRoutingRuleAPIFailures(t *testing.T) {
	e := newEnv(t)
	p1, p2 := seedRuleEnv(t, e)

	// Valid first rule plus a second one to rename onto the taken identifier.
	resp, v := e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("taken", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules",
		ruleBody("other", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create other = %d %v", resp.StatusCode, v)
	}

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"malformed body", http.MethodPost, "/admin/api/routing-rules", `not-json`, 400, "invalid_request"},
		{"non-object body", http.MethodPost, "/admin/api/routing-rules", `[]`, 400, "invalid_request"},
		{"duplicate identifier", http.MethodPost, "/admin/api/routing-rules", ruleBody("taken", p1, "gpt-4o", `[]`), 409, "conflict"},
		{"invalid identifier", http.MethodPost, "/admin/api/routing-rules", ruleBody("Bad Identifier", p1, "gpt-4o", `[]`), 422, "validation_failed"},
		{"missing target", http.MethodPost, "/admin/api/routing-rules", `{"identifier":"x","target":{"provider_id":` + p1 + `,"model":""},"fallbacks":[]}`, 422, "validation_failed"},
		{"unknown target model", http.MethodPost, "/admin/api/routing-rules", ruleBody("x", p1, "nope", `[]`), 422, "validation_failed"},
		{"unknown fallback model", http.MethodPost, "/admin/api/routing-rules", ruleBody("x", p1, "gpt-4o", `[{"provider_id":`+p1+`,"model":"nope"}]`), 422, "validation_failed"},
		{"unknown target provider", http.MethodPost, "/admin/api/routing-rules", ruleBody("x", "9999", "gpt-4o", `[]`), 404, "provider_not_found"},
		{"unknown fallback provider", http.MethodPost, "/admin/api/routing-rules", ruleBody("x", p1, "gpt-4o", `[{"provider_id":9999,"model":"gpt-4o"}]`), 404, "provider_not_found"},
		{"too many fallbacks", http.MethodPost, "/admin/api/routing-rules", ruleBody("x", p1, "gpt-4o",
			`[{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"},{"provider_id":`+p1+`,"model":"gpt-4o"}]`), 422, "validation_failed"},
		{"non-numeric get id", http.MethodGet, "/admin/api/routing-rules/abc", "", 422, "validation_failed"},
		{"non-numeric put id", http.MethodPut, "/admin/api/routing-rules/abc", ruleBody("x", p1, "gpt-4o", `[]`), 422, "validation_failed"},
		{"non-numeric delete id", http.MethodDelete, "/admin/api/routing-rules/abc", "", 422, "validation_failed"},
		{"non-numeric probe id", http.MethodPost, "/admin/api/routing-rules/abc/probe", "", 422, "validation_failed"},
		{"list page 0", http.MethodGet, "/admin/api/routing-rules?page=0", "", 422, "validation_failed"},
		{"list page_size 101", http.MethodGet, "/admin/api/routing-rules?page_size=101", "", 422, "validation_failed"},
		{"list page non-numeric", http.MethodGet, "/admin/api/routing-rules?page=abc", "", 422, "validation_failed"},
		{"list page_size 0", http.MethodGet, "/admin/api/routing-rules?page_size=0", "", 422, "validation_failed"},
		{"put duplicate identifier", http.MethodPut, "/admin/api/routing-rules/2",
			ruleBody("taken", p2, "gpt-4o", `[]`), 409, "conflict"},
		{"delete unknown", http.MethodDelete, "/admin/api/routing-rules/9999", "", 404, "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, v := e.do(tc.method, tc.path, tc.body, "ok")
			if resp.StatusCode != tc.wantStatus || errorCode(t, v) != tc.wantCode {
				t.Fatalf("%s %s = %d %v, want %d %s", tc.method, tc.path, resp.StatusCode, v, tc.wantStatus, tc.wantCode)
			}
		})
	}

	// Without session: all routing-rules methods 401 unauthorized_admin.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/admin/api/routing-rules", ""},
		{http.MethodPost, "/admin/api/routing-rules", ruleBody("noauth", p1, "gpt-4o", `[]`)},
		{http.MethodGet, "/admin/api/routing-rules/1", ""},
		{http.MethodPut, "/admin/api/routing-rules/1", ruleBody("noauth", p1, "gpt-4o", `[]`)},
		{http.MethodDelete, "/admin/api/routing-rules/1", ""},
		{http.MethodPost, "/admin/api/routing-rules/1/probe", ""},
	} {
		resp, v := e.do(tc.method, tc.path, tc.body, "")
		if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
			t.Fatalf("%s %s without session = %d %v, want 401 unauthorized_admin", tc.method, tc.path, resp.StatusCode, v)
		}
	}
}

// jsonNum returns the JSON-decoded float64 for a numeric id string, so map
// comparisons against decoded JSON work.
func jsonNum(id string) any {
	var v any
	_ = json.Unmarshal([]byte(id), &v)
	return v
}
