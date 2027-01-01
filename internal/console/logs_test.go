package console

import (
	"net/http"
	"testing"
	"time"

	"goga/internal/usagelog"
)

// O8/O12/O32 enrichment (ADR-11): names resolved at read, client IP and TTFT
// forwarded, dashboard adds errors/p95/split/previous-window and O32 counts a
// window.
func TestLogEnrichmentAndDashboardMetrics(t *testing.T) {
	e := newEnv(t)
	p1, _ := seedRuleEnv(t, e)

	resp, v := e.do(http.MethodPost, "/admin/api/routing-rules", ruleBody("fast-chat", p1, "gpt-4o", `[]`), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create rule = %d %v", resp.StatusCode, v)
	}
	ruleID := v["id"].(float64)

	resp, v = e.do(http.MethodPost, "/admin/api/virtual-keys", vkBody("Claude Code — laptop", "",
		`[{"provider_id":`+p1+`,"model":"gpt-4o"}]`, `[`+toJS(int64(ruleID))+`]`, "", ""), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("create virtual key = %d %v", resp.StatusCode, v)
	}
	vkID := int64(v["id"].(float64))
	userID := int64(v["user_id"].(float64))
	provID := int64(1)
	ruleIntID := int64(ruleID)

	now := time.Now().UTC()
	base := now.Add(-time.Hour)
	ip := "203.0.113.24"
	if err := e.logs.Submit(usagelog.LogEvent{
		RequestID: "req_ENR1", UserID: userID, APIKeyID: vkID, ProviderID: provID,
		Endpoint: "/v1/chat/completions", Model: "fast-chat", Status: 200, Attempts: 1,
		PromptTokens: 8, CompletionTokens: 2, LatencyMS: 412, ClientIP: ip, TTFTMS: 120,
		UserAgent: "opencode/1.0", RoutingRuleID: ruleIntID, ResolvedModel: "gpt-4o",
		StartedAt: base,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.logs.Submit(usagelog.LogEvent{
		RequestID: "req_ENR2", UserID: userID, APIKeyID: vkID, ProviderID: provID,
		Endpoint: "/v1/chat/completions", Model: "gpt-4o", Status: 502, ErrorCode: "provider_unavailable",
		Attempts: 1, PromptTokens: -1, CompletionTokens: -1, LatencyMS: 1000, ClientIP: ip, TTFTMS: -1,
		StartedAt: base.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	// A row in the previous 24h window for the comparison fields.
	if err := e.logs.Submit(usagelog.LogEvent{
		RequestID: "req_PREV", UserID: userID, APIKeyID: vkID, ProviderID: provID,
		Endpoint: "/v1/chat/completions", Model: "gpt-4o", Status: 200, Attempts: 1,
		PromptTokens: 4, CompletionTokens: 1, LatencyMS: 300, StartedAt: now.Add(-30 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	e.logs.Flush()

	// O8 rows carry the resolved names and the enrichment columns.
	resp, v = e.do(http.MethodGet, "/admin/api/logs?limit=10", "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("logs = %d %v", resp.StatusCode, v)
	}
	rows, _ := v["rows"].([]any)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	first, _ := rows[0].(map[string]any)
	if first["request_id"] != "req_ENR2" {
		t.Fatalf("newest = %v, want req_ENR2", first)
	}
	if first["provider_name"] != "openai-prod" || first["virtual_key_name"] != "Claude Code — laptop" {
		t.Fatalf("names not resolved: %v", first)
	}
	if first["rule_identifier"] != "" || first["ttft_ms"] != nil {
		t.Fatalf("row without rule/ttft = %v", first)
	}
	second, _ := rows[1].(map[string]any)
	if second["rule_identifier"] != "fast-chat" || second["client_ip"] != ip || second["ttft_ms"] != float64(120) {
		t.Fatalf("enriched row = %v", second)
	}

	// O12: additive aggregate fields.
	resp, v = e.do(http.MethodGet, "/admin/api/dashboard", "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("dashboard = %d %v", resp.StatusCode, v)
	}
	if v["total_requests"] != float64(2) || v["success_requests"] != float64(1) || v["errors"] != float64(1) {
		t.Fatalf("dashboard counts = %v", v)
	}
	if v["total_tokens"] != float64(10) || v["prompt_tokens"] != float64(8) || v["completion_tokens"] != float64(2) {
		t.Fatalf("dashboard tokens = %v", v)
	}
	if v["p95_latency_ms"] != float64(1000) {
		t.Fatalf("p95_latency_ms = %v, want 1000", v["p95_latency_ms"])
	}
	if v["previous_total_requests"] != float64(1) || v["previous_success_requests"] != float64(1) {
		t.Fatalf("previous window = %v", v)
	}
	recent, _ := v["recent"].([]any)
	if len(recent) != 3 {
		t.Fatalf("recent = %d, want 3", len(recent))
	}
	recentSecond, _ := recent[1].(map[string]any)
	if recentSecond["provider_name"] != "openai-prod" || recentSecond["rule_identifier"] != "fast-chat" {
		t.Fatalf("recent row not enriched: %v", recentSecond)
	}

	// O32: count for the last 24h (2 rows), and a narrow explicit window.
	resp, v = e.do(http.MethodGet, "/admin/api/logs/summary", "", "ok")
	if resp.StatusCode != 200 || v["total_requests"] != float64(2) {
		t.Fatalf("logs summary = %d %v, want 2", resp.StatusCode, v)
	}
	from := base.Add(-time.Minute).Format(time.RFC3339)
	to := base.Add(30 * time.Second).Format(time.RFC3339)
	resp, v = e.do(http.MethodGet, "/admin/api/logs/summary?from="+from+"&to="+to, "", "ok")
	if resp.StatusCode != 200 || v["total_requests"] != float64(1) {
		t.Fatalf("logs summary window = %d %v, want 1", resp.StatusCode, v)
	}
	for _, q := range []string{"from=yesterday", "to=nope", "from=" + now.Format(time.RFC3339) + "&to=" + now.Add(-time.Hour).Format(time.RFC3339)} {
		resp, v = e.do(http.MethodGet, "/admin/api/logs/summary?"+q, "", "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("logs summary %s = %d %v, want 422 validation_failed", q, resp.StatusCode, v)
		}
	}
	// Both log endpoints share one from/to parser and word the 422 the same.
	for _, q := range []struct{ path, query, wantMsg string }{
		{"/admin/api/logs/summary", "from=yesterday", "from harus RFC3339"},
		{"/admin/api/logs/summary", "to=nope", "to harus RFC3339"},
		{"/admin/api/logs", "from=yesterday", "from harus RFC3339"},
		{"/admin/api/logs", "to=nope", "to harus RFC3339"},
	} {
		resp, v = e.do(http.MethodGet, q.path+"?"+q.query, "", "ok")
		if resp.StatusCode != 422 || v["error"].(map[string]any)["message"] != q.wantMsg {
			t.Fatalf("%s?%s = %d %v, want 422 %q", q.path, q.query, resp.StatusCode, v, q.wantMsg)
		}
	}
	resp, v = e.do(http.MethodGet, "/admin/api/logs/summary", "", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("logs summary without session = %d %v", resp.StatusCode, v)
	}
}
