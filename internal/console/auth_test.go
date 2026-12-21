package console

// Auth0 session tests (U9): a locally generated RSA key stands in for Auth0,
// so token verification is exercised for real (signature, iss, aud, exp, kid)
// without network or credentials.

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

type signer struct {
	key *rsa.PrivateKey
	kid string
}

func newSigner(t *testing.T) *signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &signer{key: key, kid: "test-kid"}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// token signs claims as an Auth0 RS256 id/access token.
func (s *signer) token(t *testing.T, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": s.kid})
	payload, _ := json.Marshal(claims)
	signing := b64(header) + "." + b64(payload)
	h := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, h[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + b64(sig)
}

// jwks serves the public half like Auth0's /.well-known/jwks.json.
func (s *signer) jwks(t *testing.T) *httptest.Server {
	t.Helper()
	n := b64(s.key.PublicKey.N.Bytes())
	e := b64(big.NewInt(int64(s.key.PublicKey.E)).Bytes())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{
			{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": s.kid, "n": n, "e": e},
		}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func authEnv(t *testing.T) (*env, *signer, string) {
	t.Helper()
	e := newEnv(t)
	sg := newSigner(t)
	jwks := sg.jwks(t)
	// Replace the stub session with the real Auth0 session.
	sess := NewAuth0Session(Auth0Config{
		Domain:   "tenant.example.com",
		Audience: "goga-api",
		JWKSURL:  jwks.URL,
		Access:   e.access,
	})
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Session: sess, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	e.app = app
	return e, sg, jwks.URL
}

func claims(sub string, extra map[string]any) map[string]any {
	c := map[string]any{
		"sub": sub, "iss": "https://tenant.example.com/", "aud": "goga-api",
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
	}
	for k, v := range extra {
		c[k] = v
	}
	return c
}

func (e *env) doAuth(method, path, bearer string) (*http.Response, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		e.t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var body map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	return resp, body
}

func TestAuth0NoSession(t *testing.T) {
	e, _, _ := authEnv(t)
	resp, v := e.do(http.MethodGet, "/admin/api/users", "", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("= %d %v", resp.StatusCode, v)
	}
	resp, v = e.doAuth(http.MethodGet, "/admin/api/users", "garbage")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("garbage = %d %v", resp.StatusCode, v)
	}
}

func TestAuth0ValidTokenMapsToAdmin(t *testing.T) {
	e, sg, _ := authEnv(t)
	// The admin row must exist (seeded at deployment) and the sub links to it.
	if err := e.db.SeedAdmin(context.Background(), "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := e.access.LinkAuth0(context.Background(), 1, "auth0|alice"); err != nil {
		t.Fatal(err)
	}
	// First login state would gate the route; give the admin a password.
	if err := e.access.SetPassword(context.Background(), 1, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	resp, v := e.doAuth(http.MethodGet, "/admin/api/users", sg.token(t, claims("auth0|alice", map[string]any{"email": "alice@example.com"})))
	if resp.StatusCode != 200 {
		t.Fatalf("valid admin = %d %v", resp.StatusCode, v)
	}
}

// A cookie session logs in with email+password and can call admin routes.
func TestCookieLoginFlow(t *testing.T) {
	e := newEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := e.access.SetPassword(context.Background(), 1, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	// Mount builds the cookie session itself (no injected Session).
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())

	login := httptest.NewRequest(http.MethodPost, "/admin/api/auth/login", strings.NewReader(`{"email":"admin@example.com","password":"correct horse battery"}`))
	login.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(login, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 204 {
		t.Fatalf("login = %d", resp.StatusCode)
	}
	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookieName {
			cookie = c.Name + "=" + c.Value
		}
	}
	if cookie == "" {
		t.Fatal("no session cookie issued")
	}
	resp.Body.Close()

	req := httptest.NewRequest(http.MethodGet, "/admin/api/users", nil)
	req.Header.Set("Cookie", cookie)
	resp2, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("cookie session = %d, want 200", resp2.StatusCode)
	}
}

// A tampered session cookie is rejected (bad signature / expired).
func TestCookieSessionRejectsGarbage(t *testing.T) {
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	for _, val := range []string{"junk", "1.9999999999.0.badsig", "1.1.1."} {
		req := httptest.NewRequest(http.MethodGet, "/admin/api/users", nil)
		req.Header.Set("Cookie", SessionCookieName+"="+val)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("cookie %q = %d, want 401", val, resp.StatusCode)
		}
	}
}

// A valid token whose sub is not an admin is forbidden, not unauthorized.
func TestAuth0UnknownAdminForbidden(t *testing.T) {
	e, sg, _ := authEnv(t)
	resp, v := e.doAuth(http.MethodGet, "/admin/api/users", sg.token(t, claims("auth0|stranger", nil)))
	if resp.StatusCode != 403 || errorCode(t, v) != "forbidden_admin" {
		t.Fatalf("= %d %v", resp.StatusCode, v)
	}
}

// Expired, wrong issuer, wrong audience, bad signature: all unauthorized.
func TestAuth0RejectsBadTokens(t *testing.T) {
	e, sg, _ := authEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	other := newSigner(t) // signs with a key the JWKS does not know
	cases := map[string]string{
		"expired":        sg.token(t, claims("auth0|alice", map[string]any{"exp": time.Now().Add(-time.Minute).Unix()})),
		"wrong issuer":   sg.token(t, claims("auth0|alice", map[string]any{"iss": "https://evil.example.com/"})),
		"wrong audience": sg.token(t, claims("auth0|alice", map[string]any{"aud": "someone-else"})),
		"bad signature":  other.token(t, claims("auth0|alice", nil)),
		"alg none":       b64([]byte(`{"alg":"none"}`)) + "." + b64([]byte(`{"sub":"auth0|alice"}`)) + ".",
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			resp, v := e.doAuth(http.MethodGet, "/admin/api/users", tok)
			if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
				t.Fatalf("= %d %v, want 401 unauthorized_admin", resp.StatusCode, v)
			}
		})
	}
}

// A Goga API key is NOT a console credential anymore (ADR-6): it must be
// rejected with unauthorized_admin.
func TestChainRejectsLocalKey(t *testing.T) {
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	u := e.mkUser("local@example.com")
	issued, err := e.access.IssueAPIKey(context.Background(), u.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/api/users", nil)
	req.Header.Set("Authorization", "Bearer "+issued.APIKey)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("local key = %d, want 401 (API keys are not console credentials)", resp.StatusCode)
	}
}
