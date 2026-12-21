package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/platform"
	"goga/internal/registry"
	"goga/internal/usagelog"
)

// stubSession is the U8 session: no cookies, no Auth0. It reads a header so
// tests can switch between authorized, unauthorized and forbidden. The "ok"
// case may also carry a first-login marker via "first".
type stubSession struct {
	calls atomic.Int64
}

func (s *stubSession) Authenticate(c fiber.Ctx) (Admin, error) {
	s.calls.Add(1)
	switch c.Get("X-Test-Admin") {
	case "ok", "first":
		return Admin{Subject: "local", Email: "admin@example.com", ID: 1, MustChangePassword: c.Get("X-Test-Admin") == "first"}, nil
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
	db, err := platform.Open(platform.Config{Path: filepath.Join(t.TempDir(), "goga.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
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

// First-login sessions (password not yet set) may only call auth/password:
// everything else is 403 password_required (ADR-6).
func TestFirstLoginGate(t *testing.T) {
	e := newEnv(t)
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/admin/api/users"},
		{http.MethodGet, "/admin/api/providers"},
		{http.MethodGet, "/admin/api/logs"},
	} {
		resp, v := e.do(r.method, r.path, "{}", "first")
		if resp.StatusCode != 403 || errorCode(t, v) != "password_required" {
			t.Fatalf("%s %s = %d %v, want 403 password_required", r.method, r.path, resp.StatusCode, v)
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

// Login with a seeded admin: 200 + first-login marker (no password yet).
func TestLoginFirstLoginMarker(t *testing.T) {
	e := newEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	resp, v := e.do(http.MethodPost, "/admin/api/auth/login", `{"email":"admin@example.com","password":"whatever"}`, "")
	if resp.StatusCode != 200 || v["must_change_password"] != true {
		t.Fatalf("login = %d %v, want 200 must_change_password", resp.StatusCode, v)
	}
}

// Wrong password / unknown email are the same 401 invalid_credentials.
func TestLoginBadCredentials(t *testing.T) {
	e := newEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := e.access.SetPassword(context.Background(), 1, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	resp, v := e.do(http.MethodPost, "/admin/api/auth/login", `{"email":"admin@example.com","password":"wrong horse"}`, "")
	if resp.StatusCode != 401 || errorCode(t, v) != "invalid_credentials" {
		t.Fatalf("wrong pw = %d %v", resp.StatusCode, v)
	}
	resp, v = e.do(http.MethodPost, "/admin/api/auth/login", `{"email":"nobody@example.com","password":"whatever123"}`, "")
	if resp.StatusCode != 401 || errorCode(t, v) != "invalid_credentials" {
		t.Fatalf("unknown email = %d %v", resp.StatusCode, v)
	}
}

// Weak passwords are rejected with 422 weak_password (O10).
func TestSetPasswordWeak(t *testing.T) {
	e := newEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	resp, v := e.do(http.MethodPost, "/admin/api/auth/password", `{"password":"short"}`, "first")
	if resp.StatusCode != 422 || errorCode(t, v) != "weak_password" {
		t.Fatalf("weak pw = %d %v", resp.StatusCode, v)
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
