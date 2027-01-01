package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/platform"
	"goga/internal/platform/platformtest"
	"goga/internal/registry"
	"goga/internal/usagelog"
)

// stubSession is the U8 session: no cookies, no Google. It reads a header so
// tests can switch between authorized, unauthorized and forbidden.
type stubSession struct {
	calls atomic.Int64
}

func (s *stubSession) Authenticate(c fiber.Ctx) (Admin, error) {
	s.calls.Add(1)
	switch c.Get("X-Test-Admin") {
	case "ok":
		return Admin{Subject: "local", Email: "admin@example.com", ID: 1}, nil
	case "forbidden":
		return Admin{}, ErrForbiddenAdmin
	default:
		return Admin{}, ErrUnauthorizedAdmin
	}
}

type env struct {
	t      *testing.T
	app    *fiber.App
	access *access.Store
	reg    *registry.Store
	logs   *usagelog.Store
	sess   *stubSession
	db     *platform.DB
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db := platformtest.OpenDB(t)
	acc := access.New(db)
	reg, err := registry.New(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	ul := usagelog.New(db, usagelog.Config{FlushInterval: 10 * time.Millisecond})
	t.Cleanup(ul.Close)
	sess := &stubSession{}
	k, err := Mount(Deps{Access: acc, Registry: reg, UsageLog: ul, Session: sess, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	app.All("/admin/api", k.Handler())
	return &env{t: t, app: app, access: acc, reg: reg, logs: ul, sess: sess, db: db}
}

func (e *env) do(method, path, body, admin string) (*http.Response, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if admin != "" {
		req.Header.Set("X-Test-Admin", admin)
	}
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if len(raw) == 0 {
		return resp, nil
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		e.t.Fatalf("%s %s: body not JSON: %q", method, path, raw)
	}
	return resp, v
}

// errorCode asserts the envelope shape and returns the machine code.
func errorCode(t *testing.T, v map[string]any) string {
	t.Helper()
	body, ok := v["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error envelope: %v", v)
	}
	for _, k := range []string{"message", "type", "code", "param", "request_id"} {
		if _, ok := body[k]; !ok {
			t.Fatalf("envelope missing %q: %v", k, body)
		}
	}
	code, _ := body["code"].(string)
	return code
}

// errorMessage returns the human message of the error envelope.
func errorMessage(t *testing.T, v map[string]any) string {
	t.Helper()
	body, ok := v["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error envelope: %v", v)
	}
	msg, _ := body["message"].(string)
	return msg
}

func (e *env) mkUser(email string) access.User {
	e.t.Helper()
	u, err := e.access.CreateUser(context.Background(), email, "")
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

// Every admin route requires a session (401 unauthorized_admin); auth routes
// are the only public ones. The deleted bootstrap route must stay gone (ADR-6).
func TestAuthRequired(t *testing.T) {
	e := newEnv(t)
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/admin/api/users"},
		{http.MethodPost, "/admin/api/users"},
		{http.MethodGet, "/admin/api/providers"},
		{http.MethodGet, "/admin/api/routing-rules"},
		{http.MethodGet, "/admin/api/logs"},
		{http.MethodDelete, "/admin/api/apikeys/1"},
		{http.MethodPost, "/admin/api/bootstrap"}, // deleted: no credential minting without a session
	} {
		resp, v := e.do(r.method, r.path, "{}", "")
		if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
			t.Fatalf("%s %s = %d %v, want 401 unauthorized_admin", r.method, r.path, resp.StatusCode, v)
		}
	}
}

func TestForbiddenAdmin(t *testing.T) {
	e := newEnv(t)
	resp, v := e.do(http.MethodGet, "/admin/api/users", "", "forbidden")
	if resp.StatusCode != 403 || errorCode(t, v) != "forbidden_admin" {
		t.Fatalf("= %d %v", resp.StatusCode, v)
	}
}

// O5: issue returns the plaintext key exactly once, 201, prefix + expiry.
func TestO5IssueAPIKey(t *testing.T) {
	e := newEnv(t)
	u := e.mkUser("a@example.com")
	exp := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	body, _ := json.Marshal(map[string]string{"expires_at": exp.Format(time.RFC3339)})

	resp, v := e.do(http.MethodPost, "/admin/api/users/"+itoa(u.ID)+"/apikeys", string(body), "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("status = %d %v", resp.StatusCode, v)
	}
	key, _ := v["api_key"].(string)
	if !strings.HasPrefix(key, "sk-goga-") {
		t.Fatalf("api_key = %q", key)
	}
	if v["api_key_prefix"] != key[:12] || v["user_id"] != float64(u.ID) {
		t.Fatalf("view = %v", v)
	}

	// The plaintext works at the gateway and is not stored: only the hash is.
	p, err := e.access.ValidateAPIKey(context.Background(), key)
	if err != nil || p.UserID != u.ID {
		t.Fatalf("issued key does not validate: %v", err)
	}
	// A second issue is a different key (not idempotent, per contract).
	_, v2 := e.do(http.MethodPost, "/admin/api/users/"+itoa(u.ID)+"/apikeys", string(body), "ok")
	if v2["api_key"] == key {
		t.Fatal("two issues returned the same key")
	}
	// Listing only shows prefixes.
	_, list := e.do(http.MethodGet, "/admin/api/users/"+itoa(u.ID)+"/apikeys", "", "ok")
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), key) {
		t.Fatal("list leaked the plaintext key")
	}
}

func TestO5Validation(t *testing.T) {
	e := newEnv(t)
	u := e.mkUser("a@example.com")
	path := "/admin/api/users/" + itoa(u.ID) + "/apikeys"
	cases := []struct{ name, body string }{
		{"missing expires_at", `{}`},
		{"null expires_at", `{"expires_at":null}`},
		{"bad format", `{"expires_at":"tomorrow"}`},
		{"past", `{"expires_at":"2020-01-01T00:00:00Z"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, v := e.do(http.MethodPost, path, c.body, "ok")
			if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
				t.Fatalf("= %d %v", resp.StatusCode, v)
			}
		})
	}
	resp, v := e.do(http.MethodPost, "/admin/api/users/9999/apikeys", `{"expires_at":"2030-01-01T00:00:00Z"}`, "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "user_not_found" {
		t.Fatalf("unknown user = %d %v", resp.StatusCode, v)
	}
}

// O6: revoke is idempotent 204 and one-way; unknown id is 404.
func TestO6Revoke(t *testing.T) {
	e := newEnv(t)
	u := e.mkUser("a@example.com")
	issued, err := e.access.IssueAPIKey(context.Background(), u.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	path := "/admin/api/apikeys/" + itoa(issued.ID)
	for range 2 {
		resp, v := e.do(http.MethodDelete, path, "", "ok")
		if resp.StatusCode != 204 || v != nil {
			t.Fatalf("revoke = %d %v, want 204 empty", resp.StatusCode, v)
		}
	}
	if _, err := e.access.ValidateAPIKey(context.Background(), issued.APIKey); err == nil {
		t.Fatal("revoked key still validates")
	}
	resp, v := e.do(http.MethodDelete, "/admin/api/apikeys/9999", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("unknown = %d %v", resp.StatusCode, v)
	}
}

// O7: PUT create/update, prefix-only response, conflict on duplicate name.
func TestO7Provider(t *testing.T) {
	e := newEnv(t)
	body := `{"name":"openrouter","base_url":"https://openrouter.ai/api/v1","connections":[{"api_key":"sk-or-secret-123456","enabled":true}]}`
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0", body, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	pid := v["id"]
	conns, _ := v["connections"].([]any)
	conn, _ := conns[0].(map[string]any)
	if _, ok := conn["api_key"]; ok {
		t.Fatalf("response carries a full secret: %v", conn)
	}
	if conn["api_key_prefix"] == "" {
		t.Fatalf("missing prefix: %v", conn)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "sk-or-secret-123456") {
		t.Fatal("secret leaked in response")
	}

	// Conflict: same name, different case (NOCASE unique).
	resp, v = e.do(http.MethodPut, "/admin/api/providers/0", `{"name":"OpenRouter","base_url":"https://x.example.com/v1","connections":[{"api_key":"sk-b-123456789","enabled":true}]}`, "ok")
	if resp.StatusCode != 409 || errorCode(t, v) != "conflict" {
		t.Fatalf("dup name = %d %v", resp.StatusCode, v)
	}
	// Validation: bad base_url.
	resp, v = e.do(http.MethodPut, "/admin/api/providers/0", `{"name":"p2","base_url":"ftp://x","connections":[{"api_key":"sk-b-123456789","enabled":true}]}`, "ok")
	if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
		t.Fatalf("bad url = %d %v", resp.StatusCode, v)
	}

	// Invalidate is triggered by the write: the snapshot sees the provider.
	if snap, _ := e.reg.Snapshot(); len(snap) != 1 {
		t.Fatalf("snapshot after console write = %d", len(snap))
	}

	// Update by id, keeping the secret (empty api_key).
	upd := `{"name":"openrouter","base_url":"https://openrouter.ai/api/v1","connections":[{"id":` + toJS(conn["id"]) + `,"enabled":true}]}`
	resp, v = e.do(http.MethodPut, "/admin/api/providers/"+toJS(pid), upd, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("update = %d %v", resp.StatusCode, v)
	}
	if snap, _ := e.reg.Snapshot(); len(snap) != 1 || snap[0].Secret != "sk-or-secret-123456" {
		t.Fatalf("secret lost on update: %+v", snap)
	}
}

// O8: logs are filterable and cursor-paginated through the console.
func TestO8Logs(t *testing.T) {
	e := newEnv(t)
	u := e.mkUser("a@example.com")
	key, err := e.access.IssueAPIKey(context.Background(), u.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour).UTC()
	for i := range 3 {
		if err := e.logs.Submit(usagelog.LogEvent{
			RequestID: "req_T" + string(rune('0'+i)), UserID: u.ID, APIKeyID: key.ID,
			Endpoint: "/v1/chat/completions", Model: "m", Status: 200, Attempts: 1,
			PromptTokens: -1, CompletionTokens: -1, StartedAt: base.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}
	e.logs.Flush()

	resp, v := e.do(http.MethodGet, "/admin/api/logs?limit=2", "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("logs = %d %v", resp.StatusCode, v)
	}
	rows, _ := v["rows"].([]any)
	if len(rows) != 2 || v["next_cursor"] == nil {
		t.Fatalf("page = %v", v)
	}
	cursor, _ := v["next_cursor"].(string)
	_, v2 := e.do(http.MethodGet, "/admin/api/logs?limit=2&cursor="+cursor, "", "ok")
	rows2, _ := v2["rows"].([]any)
	if len(rows2) != 1 {
		t.Fatalf("page2 = %v", v2)
	}
	for _, q := range []string{"limit=0", "limit=201", "status=abc", "from=yesterday", "cursor=junk"} {
		resp, v := e.do(http.MethodGet, "/admin/api/logs?"+q, "", "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("%s = %d %v", q, resp.StatusCode, v)
		}
	}
}

func TestUnknownAdminRoute(t *testing.T) {
	e := newEnv(t)
	resp, v := e.do(http.MethodGet, "/admin/api/nope", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("= %d %v", resp.StatusCode, v)
	}
}

// Dashboard metrics: 24h aggregate plus the newest requests for the table.
func TestDashboardMetrics(t *testing.T) {
	e := newEnv(t)
	u := e.mkUser("a@example.com")
	key, err := e.access.IssueAPIKey(context.Background(), u.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-10 * time.Minute).UTC()
	for i := range 3 {
		if err := e.logs.Submit(usagelog.LogEvent{
			RequestID: "req_D" + string(rune('0'+i)), UserID: u.ID, APIKeyID: key.ID,
			Endpoint: "/v1/chat/completions", Model: "m", Status: 200, Attempts: 1,
			PromptTokens: 10, CompletionTokens: 5, LatencyMS: 100,
			StartedAt: base.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.logs.Submit(usagelog.LogEvent{
		RequestID: "req_DERR", UserID: u.ID, APIKeyID: key.ID,
		Endpoint: "/v1/chat/completions", Model: "m", Status: 502, ErrorCode: "provider_unavailable",
		Attempts: 1, PromptTokens: -1, CompletionTokens: -1, LatencyMS: 300,
		StartedAt: base.Add(4 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	e.logs.Flush()

	resp, v := e.do(http.MethodGet, "/admin/api/dashboard", "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("dashboard = %d %v", resp.StatusCode, v)
	}
	if v["total_requests"] != float64(4) || v["success_requests"] != float64(3) {
		t.Fatalf("dashboard counts = %v, want total 4 success 3", v)
	}
	if v["total_tokens"] != float64(45) {
		t.Fatalf("total_tokens = %v, want 45", v["total_tokens"])
	}
	if v["avg_latency_ms"] != float64(150) {
		t.Fatalf("avg_latency_ms = %v, want 150", v["avg_latency_ms"])
	}
	rows, _ := v["recent"].([]any)
	if len(rows) != 4 {
		t.Fatalf("recent = %d rows, want 4", len(rows))
	}
	first, _ := rows[0].(map[string]any)
	if first["request_id"] != "req_DERR" {
		t.Fatalf("recent[0] = %v, want newest req_DERR", first)
	}
	// Unauthenticated is refused like every other admin route.
	resp, v = e.do(http.MethodGet, "/admin/api/dashboard", "", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("dashboard without session = %d %v", resp.StatusCode, v)
	}
}

func itoa(id int64) string { return json.Number(jsonInt(id)).String() }

func jsonInt(id int64) string {
	b, _ := json.Marshal(id)
	return string(b)
}

func toJS(v any) string {
	b, _ := json.Marshal(v)
	return strings.Trim(string(b), `"`)
}

// Provider create without keys, enabled toggle, and delete (console flow of
// specs/providers.md: create provider dialog has no key fields; keys are
// added from the detail afterwards).
func TestProviderLifecycle(t *testing.T) {
	e := newEnv(t)
	// Create without connections: allowed now, snapshot empty.
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"openai","base_url":"https://api.openai.com/v1","connections":[]}`, "ok")
	if resp.StatusCode != 200 || v["enabled"] != true {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	// Marshal to read the numeric id through the JSON map.
	rawID, _ := json.Marshal(v["id"])
	if snap, _ := e.reg.Snapshot(); len(snap) != 0 {
		t.Fatalf("snapshot = %d, want 0 without keys", len(snap))
	}
	// Add key + disable in one PUT.
	resp, v = e.do(http.MethodPut, "/admin/api/providers/"+string(rawID),
		`{"name":"openai","base_url":"https://api.openai.com/v1","enabled":false,"connections":[{"api_key":"sk-openai-123456789","enabled":true}]}`, "ok")
	if resp.StatusCode != 200 || v["enabled"] != false {
		t.Fatalf("add key + disable = %d %v", resp.StatusCode, v)
	}
	conns, _ := v["connections"].([]any)
	if len(conns) != 1 {
		t.Fatalf("connections = %v", conns)
	}
	conn, _ := conns[0].(map[string]any)
	connID := toJS(conn["id"])

	// Enabled omitted means true (O7 default); the key stays.
	resp, v = e.do(http.MethodPut, "/admin/api/providers/"+string(rawID),
		`{"name":"openai","base_url":"https://api.openai.com/v1","connections":[{"id":`+connID+`,"enabled":true}]}`, "ok")
	if resp.StatusCode != 200 || v["enabled"] != true {
		t.Fatalf("re-enable = %d %v", resp.StatusCode, v)
	}
	if snap, _ := e.reg.Snapshot(); len(snap) != 1 {
		t.Fatalf("snapshot = %d, want 1", len(snap))
	}

	// Delete: 204, then 404 on repeat, snapshot empty.
	resp, _ = e.do(http.MethodDelete, "/admin/api/providers/"+string(rawID), "", "ok")
	if resp.StatusCode != 204 {
		t.Fatalf("delete = %d, want 204", resp.StatusCode)
	}
	resp, v = e.do(http.MethodDelete, "/admin/api/providers/"+string(rawID), "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "provider_not_found" {
		t.Fatalf("delete again = %d %v, want 404 provider_not_found", resp.StatusCode, v)
	}
	if snap, _ := e.reg.Snapshot(); len(snap) != 0 {
		t.Fatalf("snapshot after delete = %d, want 0", len(snap))
	}
}

// O7 carries connection weight: omitted defaults to 10, explicit weight is
// echoed, and out-of-range weight is 422 validation_failed (ADR-8).
func TestO7ConnectionWeight(t *testing.T) {
	e := newEnv(t)
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"weighted","base_url":"https://api.example.com/v1","connections":[{"api_key":"sk-a-123456789","enabled":true},{"api_key":"sk-b-123456789","enabled":true,"weight":25}]}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create = %d %v", resp.StatusCode, v)
	}
	conns, _ := v["connections"].([]any)
	c0, _ := conns[0].(map[string]any)
	c1, _ := conns[1].(map[string]any)
	if c0["weight"] != float64(10) {
		t.Fatalf("default weight = %v, want 10", c0["weight"])
	}
	if c1["weight"] != float64(25) {
		t.Fatalf("explicit weight = %v, want 25", c1["weight"])
	}
	pid := toJS(v["id"])
	// Validation: 0 is rejected, not treated as "omitted".
	for _, bad := range []string{`0`, `101`, `-1`} {
		body := `{"name":"bad","base_url":"https://api.example.com/v1","connections":[{"api_key":"sk-bad-123456789","enabled":true,"weight":` + bad + `}]}`
		resp, v = e.do(http.MethodPut, "/admin/api/providers/0", body, "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("weight %s = %d %v, want 422 validation_failed", bad, resp.StatusCode, v)
		}
	}
	// Updating an existing connection without weight keeps the stored value;
	// sending a new weight updates it.
	cid := toJS(c1["id"])
	upd := `{"name":"weighted","base_url":"https://api.example.com/v1","connections":[{"id":` + cid + `,"enabled":true}]}`
	resp, v = e.do(http.MethodPut, "/admin/api/providers/"+pid, upd, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("update without weight = %d %v", resp.StatusCode, v)
	}
	conns, _ = v["connections"].([]any)
	c0, _ = conns[0].(map[string]any)
	if c0["weight"] != float64(25) {
		t.Fatalf("stored weight after update without weight = %v, want 25", c0["weight"])
	}
	upd = `{"name":"weighted","base_url":"https://api.example.com/v1","connections":[{"id":` + cid + `,"enabled":true,"weight":40}]}`
	resp, v = e.do(http.MethodPut, "/admin/api/providers/"+pid, upd, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("update with weight = %d %v", resp.StatusCode, v)
	}
	conns, _ = v["connections"].([]any)
	c0, _ = conns[0].(map[string]any)
	if c0["weight"] != float64(40) {
		t.Fatalf("updated weight = %v, want 40", c0["weight"])
	}
}

// K13: the dashboard reads both 24 h windows from one conditional aggregate
// plus the current window's p95 and the recent page, so its own reads stay at
// four statements before the enrich lookups.
func TestDashboardQueryCount(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	acc := access.New(db)
	reg, err := registry.New(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	ul := usagelog.New(db, usagelog.Config{FlushInterval: 10 * time.Millisecond})
	t.Cleanup(ul.Close)
	k, err := Mount(Deps{Access: acc, Registry: reg, UsageLog: ul, Session: &stubSession{}, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	app.All("/admin/api", k.Handler())
	e := &env{t: t, app: app, access: acc, reg: reg, logs: ul, db: db}

	ctx := context.Background()
	u, err := acc.CreateUser(ctx, "dash@example.com", "Dash")
	if err != nil {
		t.Fatal(err)
	}
	key, err := acc.IssueAPIKey(ctx, u.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	for i, at := range []time.Time{now.Add(-time.Hour), now.Add(-time.Hour - time.Minute), now.Add(-30 * time.Hour)} {
		if err := ul.Submit(usagelog.LogEvent{
			RequestID: "req_DQ" + toJS(int64(i)), UserID: u.ID, APIKeyID: key.ID,
			Endpoint: "/v1/chat/completions", Model: "gpt-4o",
			Status: 200, Attempts: 1, PromptTokens: 4, CompletionTokens: 1, LatencyMS: 100,
			StartedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	ul.Flush()

	before := db.QueryCount()
	resp, v := e.do(http.MethodGet, "/admin/api/dashboard", "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("dashboard = %d %v", resp.StatusCode, v)
	}
	used := db.QueryCount() - before
	if used > 4 {
		t.Fatalf("dashboard ran %d statements before enrich, want <= 4", used)
	}
	if v["total_requests"] != float64(2) || v["previous_total_requests"] != float64(1) {
		t.Fatalf("dashboard windows = %v", v)
	}
}

// O36 (plan v16 K6): one request returns every model of the listed providers,
// in one query, ordered by provider then model id.
func TestBatchModelsEndpoint(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	acc := access.New(db)
	reg, err := registry.New(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	ul := usagelog.New(db, usagelog.Config{FlushInterval: 10 * time.Millisecond})
	t.Cleanup(ul.Close)
	sess := &stubSession{}
	k, err := Mount(Deps{Access: acc, Registry: reg, UsageLog: ul, Session: sess, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	app.All("/admin/api", k.Handler())
	e := &env{t: t, app: app, access: acc, reg: reg, logs: ul, sess: sess, db: db}

	p1 := e.addModelProvider(t, "p1", "gpt-4o", "gpt-4o-mini")
	p2 := e.addModelProvider(t, "p2", "claude-3")

	before := db.QueryCount()
	resp, v := e.do(http.MethodGet, "/admin/api/models?provider_ids="+toJS(p1.ID)+","+toJS(p2.ID), "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("batch models = %d %v", resp.StatusCode, v)
	}
	if used := db.QueryCount() - before; used != 1 {
		t.Fatalf("batch models ran %d statements, want 1", used)
	}
	models, _ := v["models"].([]any)
	if len(models) != 3 {
		t.Fatalf("models = %d, want 3", len(models))
	}
	want := []string{"gpt-4o", "gpt-4o-mini", "claude-3"}
	for i, item := range models {
		m, _ := item.(map[string]any)
		if m["model"] != want[i] {
			t.Fatalf("models[%d] = %v, want %s", i, m["model"], want[i])
		}
	}

	// No provider ids: an empty list, not every model.
	resp, v = e.do(http.MethodGet, "/admin/api/models", "", "ok")
	if resp.StatusCode != 200 || len(v["models"].([]any)) != 0 {
		t.Fatalf("empty provider_ids = %d %v, want empty list", resp.StatusCode, v)
	}
	// Unknown provider ids are skipped, not an error.
	resp, v = e.do(http.MethodGet, "/admin/api/models?provider_ids=9999", "", "ok")
	if resp.StatusCode != 200 || len(v["models"].([]any)) != 0 {
		t.Fatalf("unknown provider = %d %v, want empty list", resp.StatusCode, v)
	}
	// Malformed ids are a validation failure.
	resp, v = e.do(http.MethodGet, "/admin/api/models?provider_ids=abc", "", "ok")
	if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
		t.Fatalf("bad provider_ids = %d %v, want 422 validation_failed", resp.StatusCode, v)
	}
}

// addModelProvider seeds a provider with the given model names.
func (e *env) addModelProvider(t *testing.T, name string, models ...string) registry.ProviderView {
	t.Helper()
	ctx := context.Background()
	p, err := e.reg.SaveProvider(ctx, 0, name, "https://"+name+".example.com/v1", nil)
	if err != nil {
		t.Fatalf("SaveProvider %s: %v", name, err)
	}
	for _, m := range models {
		if _, err := e.reg.AddModel(ctx, p.ID, registry.ModelInput{Model: m}); err != nil {
			t.Fatalf("AddModel %s: %v", m, err)
		}
	}
	return p
}

// O14-O17: provider models CRUD through the console API (ADR-8).
func TestProviderModelsAPI(t *testing.T) {
	e := newEnv(t)
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"models","base_url":"https://api.example.com/v1","connections":[]}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create provider = %d %v", resp.StatusCode, v)
	}
	pid := toJS(v["id"])
	base := "/admin/api/providers/" + pid + "/models"

	// Add a model: 201 with all fields; omitted fields are null, 0 is real.
	resp, v = e.do(http.MethodPost, base,
		`{"model":"gpt-4o","context_tokens":128000,"input_cost":2.5,"output_cost":10,"cache_read_cost":1.25}`, "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("add model = %d %v", resp.StatusCode, v)
	}
	if v["model"] != "gpt-4o" || v["provider_id"] != v["provider_id"] || v["context_tokens"] != float64(128000) {
		t.Fatalf("model view = %v", v)
	}
	if v["input_cost"] != float64(2.5) || v["output_cost"] != float64(10) || v["cache_read_cost"] != float64(1.25) || v["cache_write_cost"] != nil {
		t.Fatalf("model costs = %v", v)
	}
	mid := toJS(v["id"])

	// Duplicate (case-insensitive) -> 409 conflict.
	resp, v = e.do(http.MethodPost, base, `{"model":"GPT-4O"}`, "ok")
	if resp.StatusCode != 409 || errorCode(t, v) != "conflict" {
		t.Fatalf("duplicate model = %d %v", resp.StatusCode, v)
	}
	// Validation: empty model, bad context, negative cost, > 6 decimals.
	for _, bad := range []string{
		`{"model":""}`,
		`{"model":"x","context_tokens":0}`,
		`{"model":"x","input_cost":-1}`,
		`{"model":"x","input_cost":1.2345678}`,
		`{"model":"x","output_cost":"1.5"}`,
	} {
		resp, v = e.do(http.MethodPost, base, bad, "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("bad model body %s = %d %v, want 422 validation_failed", bad, resp.StatusCode, v)
		}
	}
	// Malformed body -> 400 invalid_request.
	resp, v = e.do(http.MethodPost, base, `not-json`, "ok")
	if resp.StatusCode != 400 || errorCode(t, v) != "invalid_request" {
		t.Fatalf("malformed model body = %d %v, want 400 invalid_request", resp.StatusCode, v)
	}
	// Unknown provider -> 404 provider_not_found.
	resp, v = e.do(http.MethodPost, "/admin/api/providers/9999/models", `{"model":"x"}`, "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "provider_not_found" {
		t.Fatalf("unknown provider add = %d %v", resp.StatusCode, v)
	}

	// More models for pagination.
	for _, name := range []string{"o3-mini", "m3"} {
		resp, v = e.do(http.MethodPost, base, `{"model":"`+name+`"}`, "ok")
		if resp.StatusCode != 201 {
			t.Fatalf("add %s = %d %v", name, resp.StatusCode, v)
		}
	}
	resp, v = e.do(http.MethodGet, base+"?page=1&page_size=2", "", "ok")
	if resp.StatusCode != 200 || v["total"] != float64(3) || v["page"] != float64(1) || v["page_size"] != float64(2) {
		t.Fatalf("list models = %d %v", resp.StatusCode, v)
	}
	models, _ := v["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("page size = %d models, want 2", len(models))
	}
	// Bad pagination -> 422 validation_failed.
	for _, q := range []string{"?page=0", "?page_size=0", "?page_size=101", "?page=abc"} {
		resp, v = e.do(http.MethodGet, base+q, "", "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("list %s = %d %v, want 422 validation_failed", q, resp.StatusCode, v)
		}
	}
	resp, v = e.do(http.MethodGet, "/admin/api/providers/9999/models", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "provider_not_found" {
		t.Fatalf("list unknown provider = %d %v", resp.StatusCode, v)
	}

	// Update replaces all values; 0 cost is a real value, omitted is null.
	resp, v = e.do(http.MethodPut, base+"/"+mid,
		`{"model":"gpt-4o-mini","context_tokens":200000,"cache_write_cost":0}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("update model = %d %v", resp.StatusCode, v)
	}
	if v["model"] != "gpt-4o-mini" || v["input_cost"] != nil || v["cache_write_cost"] != float64(0) {
		t.Fatalf("updated model = %v", v)
	}
	resp, v = e.do(http.MethodPut, base+"/"+mid, `{"model":"O3-MINI"}`, "ok")
	if resp.StatusCode != 409 || errorCode(t, v) != "conflict" {
		t.Fatalf("update to duplicate = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPut, base+"/99999", `{"model":"x"}`, "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("update unknown model = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPut, "/admin/api/providers/9999/models/"+mid, `{"model":"x"}`, "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "provider_not_found" {
		t.Fatalf("update under unknown provider = %d %v", resp.StatusCode, v)
	}

	// Non-numeric ids -> 422 validation_failed.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/admin/api/providers/abc/models", ""},
		{http.MethodPost, "/admin/api/providers/abc/models", `{"model":"x"}`},
		{http.MethodPut, base + "/abc", `{"model":"x"}`},
		{http.MethodDelete, base + "/abc", ""},
	} {
		resp, v = e.do(tc.method, tc.path, tc.body, "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("%s %s = %d %v, want 422 validation_failed", tc.method, tc.path, resp.StatusCode, v)
		}
	}

	// Delete: 204, second delete 404 not_found.
	resp, _ = e.do(http.MethodDelete, base+"/"+mid, "", "ok")
	if resp.StatusCode != 204 {
		t.Fatalf("delete model = %d, want 204", resp.StatusCode)
	}
	resp, v = e.do(http.MethodDelete, base+"/"+mid, "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("delete model again = %d %v", resp.StatusCode, v)
	}

	// Unauthenticated is 401 like every admin route.
	resp, v = e.do(http.MethodGet, base, "", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("models without session = %d %v", resp.StatusCode, v)
	}
}

// O18: POST /admin/api/providers/{id}/probe reuses the closed error codes inside
// a 200 body, writes no request_log row, and returns the envelope for invalid
// requests (ADR-8).
func TestProviderProbeAPI(t *testing.T) {
	status := 200
	body := `{"id":"c1","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer up.Close()
	base := strings.Replace(up.URL, "127.0.0.1", "localhost", 1) + "/v1"

	e := newEnv(t)
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"probe","base_url":"`+base+`","connections":[{"api_key":"sk-probe-secret-123456","enabled":true}]}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create provider = %d %v", resp.StatusCode, v)
	}
	pid := toJS(v["id"])
	probe := "/admin/api/providers/" + pid + "/probe"

	// Model does not exist yet -> 404 not_found, no probe sent.
	resp, v = e.do(http.MethodPost, probe, `{"model":"gpt-4o"}`, "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("probe unknown model = %d %v", resp.StatusCode, v)
	}
	// Unknown provider -> 404 provider_not_found.
	resp, v = e.do(http.MethodPost, "/admin/api/providers/9999/probe", `{"model":"gpt-4o"}`, "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "provider_not_found" {
		t.Fatalf("probe unknown provider = %d %v", resp.StatusCode, v)
	}
	// Empty/missing model -> 422 validation_failed; malformed body -> 400.
	for _, bad := range []string{`{"model":""}`, `{}`, `{"model":"   "}`} {
		resp, v = e.do(http.MethodPost, probe, bad, "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("probe bad model %s = %d %v", bad, resp.StatusCode, v)
		}
	}
	resp, v = e.do(http.MethodPost, probe, `{bad`, "ok")
	if resp.StatusCode != 400 || errorCode(t, v) != "invalid_request" {
		t.Fatalf("probe malformed body = %d %v", resp.StatusCode, v)
	}
	// Non-numeric provider id -> 422.
	resp, v = e.do(http.MethodPost, "/admin/api/providers/abc/probe", `{"model":"gpt-4o"}`, "ok")
	if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
		t.Fatalf("probe non-numeric provider = %d %v", resp.StatusCode, v)
	}
	// Unauthenticated -> 401.
	resp, v = e.do(http.MethodPost, probe, `{"model":"gpt-4o"}`, "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("probe without session = %d %v", resp.StatusCode, v)
	}

	// Add the model, then probe success.
	resp, v = e.do(http.MethodPost, "/admin/api/providers/"+pid+"/models", `{"model":"gpt-4o"}`, "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("add model = %d %v", resp.StatusCode, v)
	}
	before := e.logCount(t)
	resp, v = e.do(http.MethodPost, probe, `{"model":"gpt-4o"}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("probe success = %d %v", resp.StatusCode, v)
	}
	if v["ok"] != true || v["model"] != "gpt-4o" || v["http_status"] != float64(200) || v["error_code"] != "" || v["message"] != "OK" {
		t.Fatalf("probe success body = %v", v)
	}
	if _, ok := v["ttft_ms"].(float64); !ok {
		t.Fatalf("probe success missing ttft_ms: %v", v)
	}
	if _, ok := v["latency_ms"].(float64); !ok {
		t.Fatalf("probe success missing latency_ms: %v", v)
	}
	if e.logCount(t) != before {
		t.Fatalf("probe wrote a request_log row: %d -> %d", before, e.logCount(t))
	}

	// Upstream 401 -> 200 ok:false with invalid_api_key (not an envelope).
	status = 401
	resp, v = e.do(http.MethodPost, probe, `{"model":"gpt-4o"}`, "ok")
	if resp.StatusCode != 200 || v["ok"] != false || v["http_status"] != float64(401) || v["error_code"] != "invalid_api_key" {
		t.Fatalf("probe upstream 401 = %d %v", resp.StatusCode, v)
	}
	if strings.Contains(toJS(v["message"]), "sk-probe-secret") {
		t.Fatalf("probe message leaked secret: %v", v["message"])
	}
	if e.logCount(t) != before {
		t.Fatalf("failed probe wrote a request_log row")
	}
}

// O34 (ADR-12): POST /admin/api/providers/{id}/models/refresh returns the
// registry discovery result as HTTP 200, including ok:false upstream failures.
func TestProviderModelRefresh(t *testing.T) {
	status := 200
	models := `{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != http.MethodGet {
			t.Errorf("upstream = %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		if status == 200 {
			io.WriteString(w, models)
		}
	}))
	defer up.Close()
	base := strings.Replace(up.URL, "127.0.0.1", "localhost", 1) + "/v1"

	e := newEnv(t)
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"refresh","base_url":"`+base+`","connections":[{"api_key":"sk-refresh-secret-123456","enabled":true}]}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create provider = %d %v", resp.StatusCode, v)
	}
	pid := toJS(v["id"])
	path := "/admin/api/providers/" + pid + "/models/refresh"

	// Invalid requests use the common envelope.
	resp, v = e.do(http.MethodPost, "/admin/api/providers/abc/models/refresh", "", "ok")
	if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
		t.Fatalf("non-numeric provider = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPost, "/admin/api/providers/9999/models/refresh", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "provider_not_found" {
		t.Fatalf("unknown provider = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPost, path, "", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("no session = %d %v", resp.StatusCode, v)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		resp, v = e.do(method, path, "", "ok")
		if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
			t.Fatalf("%s refresh = %d %v", method, resp.StatusCode, v)
		}
	}

	// Seed a manual model, then refresh: new ids added, stale id removed.
	resp, v = e.do(http.MethodPost, "/admin/api/providers/"+pid+"/models",
		`{"model":"glm-5.3-flash","context_tokens":128000,"input_cost":2.5}`, "ok")
	if resp.StatusCode != 201 {
		t.Fatalf("seed model = %d %v", resp.StatusCode, v)
	}
	before := e.logCount(t)
	resp, v = e.do(http.MethodPost, path, "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("refresh = %d %v", resp.StatusCode, v)
	}
	if v["ok"] != true || v["added"] != float64(2) || v["removed"] != float64(1) || v["fetched"] != float64(2) || v["total"] != float64(2) || v["error_code"] != "" {
		t.Fatalf("refresh body = %v", v)
	}
	resp, v = e.do(http.MethodGet, "/admin/api/providers/"+pid+"/models?page=1&page_size=10", "", "ok")
	if v["total"] != float64(2) {
		t.Fatalf("models after refresh = %v", v)
	}
	if e.logCount(t) != before {
		t.Fatalf("refresh wrote a request_log row")
	}

	// Upstream 401 is 200 ok:false with the closed code, DB unchanged.
	status = 401
	resp, v = e.do(http.MethodPost, path, "", "ok")
	if resp.StatusCode != 200 || v["ok"] != false || v["error_code"] != "invalid_api_key" || v["removed"] != float64(0) {
		t.Fatalf("upstream 401 refresh = %d %v", resp.StatusCode, v)
	}
	if strings.Contains(toJS(v["message"]), "sk-refresh-secret") {
		t.Fatalf("refresh leaked secret: %v", v["message"])
	}
}

// O24: POST /admin/api/routing-rules/{id}/probe reports per-hop results in a
// 200 body, writes no request_log row, and uses the envelope for invalid
// requests (unknown rule, non-numeric id, missing session).
func TestRoutingRuleProbeAPI(t *testing.T) {
	var targetStatus atomic.Int64
	targetStatus.Store(200)
	newStub := func(status *atomic.Int64) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code := status.Load()
			w.WriteHeader(int(code))
			if code == 200 {
				io.WriteString(w, `{"id":"c1","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
				return
			}
			io.WriteString(w, `{"error":{"message":"upstream"}}`)
		}))
	}
	targetStub := newStub(&targetStatus)
	defer targetStub.Close()
	fbStatus := atomic.Int64{}
	fbStatus.Store(200)
	fallbackStub := newStub(&fbStatus)
	defer fallbackStub.Close()
	base := strings.Replace(targetStub.URL, "127.0.0.1", "localhost", 1) + "/v1"
	fbBase := strings.Replace(fallbackStub.URL, "127.0.0.1", "localhost", 1) + "/v1"

	e := newEnv(t)
	resp, v := e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"p1","base_url":"`+base+`","connections":[{"api_key":"sk-rule-probe-123456789","enabled":true}]}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create provider = %d %v", resp.StatusCode, v)
	}
	pid := toJS(v["id"])
	for _, m := range []string{"gpt-4o", "gpt-4o-mini"} {
		resp, v = e.do(http.MethodPost, "/admin/api/providers/"+pid+"/models", `{"model":"`+m+`"}`, "ok")
		if resp.StatusCode != 201 {
			t.Fatalf("add model %s = %d %v", m, resp.StatusCode, v)
		}
	}
	resp, v = e.do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"p2","base_url":"`+fbBase+`","connections":[{"api_key":"sk-rule-probe-2-123456789","enabled":true}]}`, "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("create fallback provider = %d %v", resp.StatusCode, v)
	}
	fbPid := toJS(v["id"])
	for _, m := range []string{"gpt-4o", "gpt-4o-mini"} {
		resp, v = e.do(http.MethodPost, "/admin/api/providers/"+fbPid+"/models", `{"model":"`+m+`"}`, "ok")
		if resp.StatusCode != 201 {
			t.Fatalf("add fallback model %s = %d %v", m, resp.StatusCode, v)
		}
	}
	// Create the rule directly via the registry for this unit (console CRUD is Y5).
	view, err := e.reg.CreateRule(context.Background(), registry.RoutingRuleInput{
		Identifier: "probe-rule",
		Target:     registry.RoutingHopInput{ProviderID: 1, Model: "gpt-4o"},
		Fallbacks:  []registry.RoutingHopInput{{ProviderID: 2, Model: "gpt-4o-mini"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	probe := "/admin/api/routing-rules/" + itoa(view.ID) + "/probe"

	// Unknown rule -> 404 not_found; non-numeric id -> 422; no session -> 401.
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules/9999/probe", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("probe unknown rule = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPost, "/admin/api/routing-rules/abc/probe", "", "ok")
	if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
		t.Fatalf("probe non-numeric id = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPost, probe, "", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("probe without session = %d %v", resp.StatusCode, v)
	}

	before := e.logCount(t)
	resp, v = e.do(http.MethodPost, probe, "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("probe = %d %v", resp.StatusCode, v)
	}
	if v["ok"] != true || v["rule_id"] != float64(view.ID) || v["identifier"] != "probe-rule" {
		t.Fatalf("probe result = %v", v)
	}
	ans, _ := v["answered"].(map[string]any)
	if ans == nil || ans["hop"] != float64(0) || ans["role"] != "target" || ans["model"] != "gpt-4o" || ans["provider_name"] != "p1" {
		t.Fatalf("answered = %v", v["answered"])
	}
	hops, _ := v["hops"].([]any)
	if len(hops) != 1 {
		t.Fatalf("hops = %v, want 1", hops)
	}
	if e.logCount(t) != before {
		t.Fatalf("rule probe wrote request_log: %d -> %d", before, e.logCount(t))
	}

	// Target 502 -> fallback 200: ok true with answered hop 1 and 2 hop results.
	targetStatus.Store(502)
	resp, v = e.do(http.MethodPost, probe, "", "ok")
	if resp.StatusCode != 200 || v["ok"] != true {
		t.Fatalf("probe failover = %d %v", resp.StatusCode, v)
	}
	ans, _ = v["answered"].(map[string]any)
	if ans == nil || ans["hop"] != float64(1) || ans["role"] != "fallback" || ans["model"] != "gpt-4o-mini" {
		t.Fatalf("answered = %v", v["answered"])
	}
	hops, _ = v["hops"].([]any)
	if len(hops) != 2 {
		t.Fatalf("hops = %d, want 2", len(hops))
	}
	h0, _ := hops[0].(map[string]any)
	if h0["error_code"] != "provider_unavailable" || h0["http_status"] != float64(502) {
		t.Fatalf("hop 0 = %v", h0)
	}
	h1, _ := hops[1].(map[string]any)
	if h1["ok"] != true || h1["http_status"] != float64(200) || h1["provider_name"] != "p2" {
		t.Fatalf("hop 1 = %v", h1)
	}
	if e.logCount(t) != before {
		t.Fatalf("failed rule probe wrote request_log")
	}
}

// logCount returns the number of request_log rows in the test DB.
func (e *env) logCount(t *testing.T) int {
	t.Helper()
	e.logs.Flush()
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM request_log`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// GET /admin/api/me returns the signed-in admin identity (id + email) so the
// UI can show the email without a client-side cache; without a session it is
// 401 unauthorized_admin.
func TestMeEndpoint(t *testing.T) {
	e := newEnv(t)
	resp, v := e.do(http.MethodGet, "/admin/api/me", "", "ok")
	if resp.StatusCode != 200 {
		t.Fatalf("GET /me = %d %v, want 200", resp.StatusCode, v)
	}
	if v["email"] != "admin@example.com" || v["id"] != float64(1) {
		t.Fatalf("GET /me body = %v, want id=1 email=admin@example.com", v)
	}

	resp, v = e.do(http.MethodGet, "/admin/api/me", "", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("GET /me without session = %d %v, want 401 unauthorized_admin", resp.StatusCode, v)
	}
}

// parsePageQuery is the one place paging query parameters are parsed:
// defaults page=1 page_size=10, rejects page < 1 and page_size outside 1..100.
func TestParsePageQuery(t *testing.T) {
	cases := []struct {
		query string
		page  int
		size  int
		msg   string
	}{
		{"", 1, 10, ""},
		{"page=2&page_size=50", 2, 50, ""},
		{"page=0", 0, 0, "page harus >= 1"},
		{"page=abc", 0, 0, "page harus >= 1"},
		{"page_size=0", 0, 0, "page_size harus 1-100"},
		{"page_size=101", 0, 0, "page_size harus 1-100"},
		{"page_size=abc", 0, 0, "page_size harus 1-100"},
	}
	app := fiber.New()
	var gotPage, gotSize int
	var gotMsg string
	app.Get("/", func(c fiber.Ctx) error {
		gotPage, gotSize, gotMsg = parsePageQuery(c)
		return nil
	})
	for _, tc := range cases {
		gotPage, gotSize, gotMsg = 0, 0, ""
		req := httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil)
		if _, err := app.Test(req); err != nil {
			t.Fatal(err)
		}
		if gotPage != tc.page || gotSize != tc.size || gotMsg != tc.msg {
			t.Errorf("parsePageQuery(%q) = (%d, %d, %q), want (%d, %d, %q)",
				tc.query, gotPage, gotSize, gotMsg, tc.page, tc.size, tc.msg)
		}
	}
}

// The notFound helper carries the single 404 message for every unknown admin
// resource (A28, audit 5.2).
func TestNotFoundHelper(t *testing.T) {
	e := newEnv(t)
	resp, v := e.do(http.MethodGet, "/admin/api/nope", "", "ok")
	if resp.StatusCode != 404 || errorCode(t, v) != "not_found" {
		t.Fatalf("= %d %v", resp.StatusCode, v)
	}
	if msg := errorMessage(t, v); msg != "resource admin tidak dikenal" {
		t.Fatalf("message = %q, want %q", msg, "resource admin tidak dikenal")
	}
}

// Every invalid JSON body is answered by the shared decode helper with the
// same 400 invalid_request message per resource (A29, audit 5.2).
func TestInvalidBodyMessages(t *testing.T) {
	e := newEnv(t)
	u := e.mkUser("a@example.com")
	uid := itoa(u.ID)

	_, pv := e.do(http.MethodPut, "/admin/api/providers/0", `{"name":"p1","base_url":"https://x.example.com/v1","connections":[{"api_key":"sk-body-123456789","enabled":true}]}`, "ok")
	pid := toJS(pv["id"])
	_, mv := e.do(http.MethodPost, "/admin/api/providers/"+pid+"/models", `{"model":"gpt-4o"}`, "ok")
	mid := toJS(mv["id"])
	_, rv := e.do(http.MethodPost, "/admin/api/routing-rules", `{"identifier":"fast-chat","target":{"provider_id":`+pid+`,"model":"gpt-4o"}}`, "ok")
	rid := toJS(rv["id"])

	cases := []struct {
		name, method, path, body, want string
	}{
		{"user", http.MethodPost, "/admin/api/users", `{`, "body bukan JSON user yang valid"},
		{"apikey", http.MethodPost, "/admin/api/users/" + uid + "/apikeys", `{`, "body bukan JSON yang valid"},
		{"probe", http.MethodPost, "/admin/api/providers/" + pid + "/probe", `{`, "body bukan JSON probe yang valid"},
		{"routing rule create", http.MethodPost, "/admin/api/routing-rules", `{`, "body bukan JSON routing rule yang valid"},
		{"routing rule update", http.MethodPut, "/admin/api/routing-rules/" + rid, `{`, "body bukan JSON routing rule yang valid"},
		{"provider", http.MethodPut, "/admin/api/providers/0", `{`, "body bukan JSON provider yang valid"},
		{"model create", http.MethodPost, "/admin/api/providers/" + pid + "/models", `{`, "body bukan JSON model yang valid"},
		{"model update", http.MethodPut, "/admin/api/providers/" + pid + "/models/" + mid, `{`, "body bukan JSON model yang valid"},
		{"virtual key create", http.MethodPost, "/admin/api/virtual-keys", `{`, "body bukan JSON virtual key yang valid"},
		{"virtual key update", http.MethodPut, "/admin/api/virtual-keys/1", `{`, "body bukan JSON virtual key yang valid"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, v := e.do(c.method, c.path, c.body, "ok")
			if resp.StatusCode != 400 || errorCode(t, v) != "invalid_request" {
				t.Fatalf("= %d %v, want 400 invalid_request", resp.StatusCode, v)
			}
			if msg := errorMessage(t, v); msg != c.want {
				t.Fatalf("message = %q, want %q", msg, c.want)
			}
		})
	}
}

// parseID / parseIDMsg carry the exact per-resource 422 messages (A30, audit
// 5.2 part 3): non-numeric and negative inputs are rejected with the message
// the handler has always used; id 0 is allowed only where the route means
// "create" (PUT /providers/0).
func TestParseIDHelpers(t *testing.T) {
	cases := []struct {
		raw, msg  string
		allowZero bool
		want      int64
		wantErr   bool
	}{
		{"12", "user_id tidak valid", false, 12, false},
		{"0", "user_id tidak valid", false, 0, true},
		{"-1", "user_id tidak valid", false, 0, true},
		{"abc", "user_id tidak valid", false, 0, true},
		{"12", "id tidak valid", false, 12, false},
		{"0", "id tidak valid", false, 0, true},
		{"abc", "id tidak valid", false, 0, true},
		{"12", "id provider tidak valid", false, 12, false},
		{"0", "id provider tidak valid", true, 0, false},
		{"-1", "id provider tidak valid", true, 0, true},
		{"abc", "id provider tidak valid", true, 0, true},
		{"12", "model_id tidak valid", false, 12, false},
		{"0", "model_id tidak valid", false, 0, true},
		{"abc", "model_id tidak valid", false, 0, true},
		{"12", "id routing rule tidak valid", false, 12, false},
		{"0", "id routing rule tidak valid", false, 0, true},
		{"12", "id virtual key tidak valid", false, 12, false},
		{"abc", "id virtual key tidak valid", false, 0, true},
	}
	for _, c := range cases {
		got, err := parseID(c.raw, c.msg, c.allowZero)
		if c.wantErr {
			if err == nil || err.Error() != c.msg {
				t.Fatalf("parseID(%q,%q,%v) err = %v, want %q", c.raw, c.msg, c.allowZero, err, c.msg)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Fatalf("parseID(%q,%q,%v) = %d, %v, want %d", c.raw, c.msg, c.allowZero, got, err, c.want)
		}
	}
}

// parseIDOrFail answers 422 validation_failed with the exact message on a bad
// id, and returns ok=false so the caller stops (A38, audit 5.2).
func TestParseIDOrFail(t *testing.T) {
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Session: e.sess, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	// The real handler path: GET /admin/api/providers/abc/models returns 422
	// with the provider id message; /routing-rules/abc the routing rule one.
	for _, tc := range []struct{ path, msg string }{
		{"/admin/api/providers/abc/models", "id provider tidak valid"},
		{"/admin/api/routing-rules/abc", "id routing rule tidak valid"},
		{"/admin/api/virtual-keys/abc", "id virtual key tidak valid"},
	} {
		resp, v := e.do(http.MethodGet, tc.path, "", "ok")
		if resp.StatusCode != 422 || errorCode(t, v) != "validation_failed" {
			t.Fatalf("%s = %d %v, want 422 validation_failed", tc.path, resp.StatusCode, v)
		}
		if msg := errorMessage(t, v); msg != tc.msg {
			t.Fatalf("%s message = %q, want %q", tc.path, msg, tc.msg)
		}
	}

	// And the helper itself returns the id when parsing succeeds.
	called := false
	e.app.Get("/test/:raw", func(c fiber.Ctx) error {
		called = true
		id, ok, ferr := k.parseIDOrFail(c, c.Params("raw"), "user_id tidak valid", false)
		if !ok {
			return ferr
		}
		return c.JSON(fiber.Map{"id": id})
	})
	resp, v := e.do(http.MethodGet, "/test/12", "", "")
	if !called || resp.StatusCode != 200 || v["id"] != float64(12) {
		t.Fatalf("valid id = %d %v (called=%v), want 200 id 12", resp.StatusCode, v, called)
	}
	resp, v = e.do(http.MethodGet, "/test/0", "", "")
	if resp.StatusCode != 422 || errorMessage(t, v) != "user_id tidak valid" {
		t.Fatalf("zero id = %d %v, want 422 user_id tidak valid", resp.StatusCode, v)
	}
}
