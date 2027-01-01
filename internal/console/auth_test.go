package console

// Google sign-in tests (W5, ADR-7): a local fake Google server stands in for
// accounts.google.com / oauth2.googleapis.com / Google JWKS, so the full flow
// (start redirect, token exchange, RS256 ID token verification, allowlist,
// google_sub binding, session cookie) is exercised for real without network
// or credentials.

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
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/platform/platformtest"
	"goga/internal/registry"
	"goga/internal/usagelog"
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

// token signs claims as a Google RS256 ID token.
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

// fakeGoogle is a local stand-in for Google's OAuth endpoints plus JWKS.
type fakeGoogle struct {
	signer *signer
	server *httptest.Server

	mu       sync.Mutex
	lastForm url.Values
	nextID   func(nonce string) (idToken string, status int)
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	fg := &fakeGoogle{signer: newSigner(t)}
	fg.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jwks":
			n := b64(fg.signer.key.PublicKey.N.Bytes())
			e := b64(big.NewInt(int64(fg.signer.key.PublicKey.E)).Bytes())
			json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{
				{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": fg.signer.kid, "n": n, "e": e},
			}})
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			fg.mu.Lock()
			fg.lastForm = r.PostForm
			fn := fg.nextID
			fg.mu.Unlock()
			if fn == nil {
				http.Error(w, "no token configured", http.StatusBadRequest)
				return
			}
			idToken, status := fn(r.PostForm.Get("code"))
			if status != 0 && status != http.StatusOK {
				http.Error(w, "denied", status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"access_token": "fake-access-token",
				"id_token":     idToken,
				"expires_in":   3600,
				"token_type":   "Bearer",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fg.server.Close)
	return fg
}

func (fg *fakeGoogle) authorizeURL() string { return "https://accounts.google.com/o/oauth2/v2/auth" }
func (fg *fakeGoogle) tokenURL() string     { return fg.server.URL + "/token" }
func (fg *fakeGoogle) jwksURL() string      { return fg.server.URL + "/jwks" }

func (fg *fakeGoogle) setIDToken(fn func(string) (string, int)) {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	fg.nextID = fn
}

func (fg *fakeGoogle) lastPostForm() url.Values {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	return fg.lastForm
}

// googleEnv mounts a console with the real Google auth flow against a fake
// Google server. No stub Session is injected.
func googleEnv(t *testing.T) (*env, *fakeGoogle) {
	t.Helper()
	e := newEnv(t)
	fg := newFakeGoogle(t)
	k, err := Mount(Deps{
		Access: e.access, Registry: e.reg, UsageLog: e.logs, Secret: make([]byte, 32),
		Google: GoogleConfig{
			ClientID:     "test-client-id",
			ClientSecret: "test-client-secret",
			RedirectURI:  "http://localhost:8080/admin/api/auth/callback",
			AuthorizeURL: fg.authorizeURL(),
			TokenURL:     fg.tokenURL(),
			JWKSURL:      fg.jwksURL(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	app.All("/admin/api", k.Handler())
	e.app = app
	return e, fg
}

// startOAuth calls GET /admin/api/auth/google and returns the redirect query
// and the state cookie value.
func startOAuth(t *testing.T, e *env) (url.Values, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/admin/api/auth/google", nil)
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("auth/google = %d %s, want 302", resp.StatusCode, body)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	var stateCookie string
	for _, c := range resp.Cookies() {
		if c.Name == oauthStateCookieName {
			stateCookie = c.Value
		}
	}
	if stateCookie == "" {
		t.Fatal("no oauth state cookie issued")
	}
	return loc.Query(), stateCookie
}

func (e *env) doGoogleCallback(query url.Values, stateCookie string) (*http.Response, map[string]any, string) {
	e.t.Helper()
	path := "/admin/api/auth/callback"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if stateCookie != "" {
		req.Header.Set("Cookie", oauthStateCookieName+"="+stateCookie)
	}
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		e.t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var v map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &v)
	}
	var sessionCookie string
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookieName && c.Value != "" {
			sessionCookie = c.Name + "=" + c.Value
		}
	}
	return resp, v, sessionCookie
}

func (e *env) doWithCookie(method, path, cookie string) (*http.Response, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		e.t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var v map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &v)
	}
	return resp, v
}

// K10: the console session caches the admin row for a short TTL, so a second
// request with the same cookie costs no admin lookup; an admin row write drops
// the entry so the next request reads it again.
func TestAdminSessionCache(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	acc := access.New(db)
	reg, err := registry.New(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	ul := usagelog.New(db, usagelog.Config{FlushInterval: 10 * time.Millisecond})
	t.Cleanup(ul.Close)
	secret := make([]byte, 32)
	sess := NewCookieSession(acc, secret)
	k, err := Mount(Deps{Access: acc, Registry: reg, UsageLog: ul, Session: sess, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	app.All("/admin/api", k.Handler())
	e := &env{t: t, app: app, access: acc, reg: reg, logs: ul, db: db}

	ctx := context.Background()
	if err := db.SeedAdmin(ctx, "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	a, err := acc.GetAdminByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	cookie := SessionCookieName + "=" + encodeSession(secret, sessionClaims{
		ID: a.ID, Exp: time.Now().Add(time.Hour).Unix(),
	})

	before := db.QueryCount()
	resp, v := e.doWithCookie(http.MethodGet, "/admin/api/me", cookie)
	if resp.StatusCode != 200 || v["email"] != "admin@example.com" {
		t.Fatalf("first /me = %d %v", resp.StatusCode, v)
	}
	if used := db.QueryCount() - before; used != 1 {
		t.Fatalf("first request ran %d statements, want 1 (the admin lookup)", used)
	}

	before = db.QueryCount()
	resp, v = e.doWithCookie(http.MethodGet, "/admin/api/me", cookie)
	if resp.StatusCode != 200 || v["email"] != "admin@example.com" {
		t.Fatalf("second /me = %d %v", resp.StatusCode, v)
	}
	if used := db.QueryCount() - before; used != 0 {
		t.Fatalf("second request ran %d statements, want 0 (served from the cache)", used)
	}

	// A write to the admin row drops the cached entry, so the next request
	// pays for the lookup again and reads the new value.
	if err := acc.BindGoogleSub(ctx, a.ID, "google-sub-k10"); err != nil {
		t.Fatalf("BindGoogleSub: %v", err)
	}
	// The write path in Mount wires this callback; calling it is what
	// BindGoogleSub's caller does after the row changes.
	if k.google.cfg.OnAdminWrite == nil {
		t.Fatal("Mount did not wire the admin-write invalidation callback")
	}
	k.google.cfg.OnAdminWrite(a.ID)
	before = db.QueryCount()
	resp, v = e.doWithCookie(http.MethodGet, "/admin/api/me", cookie)
	if resp.StatusCode != 200 {
		t.Fatalf("/me after write = %d %v", resp.StatusCode, v)
	}
	if used := db.QueryCount() - before; used != 1 {
		t.Fatalf("request after an admin write ran %d statements, want 1", used)
	}
	// The freshly cached row carries the bound subject.
	got, ok := sess.cachedAdmin(a.ID)
	if !ok || got.Subject != "google-sub-k10" {
		t.Fatalf("cached admin after write = %+v (ok=%v), want the bound subject", got, ok)
	}
}

// The start route redirects to Google's authorize URL with PKCE/state/nonce.
func TestOAuthGoogleStartRedirect(t *testing.T) {
	e, _ := googleEnv(t)
	q, stateCookie := startOAuth(t, e)
	want := map[string]string{
		"client_id":             "test-client-id",
		"redirect_uri":          "http://localhost:8080/admin/api/auth/callback",
		"response_type":         "code",
		"scope":                 "openid email profile",
		"code_challenge_method": "S256",
		"prompt":                "select_account",
	}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("authorize query %s = %q, want %q", k, q.Get(k), v)
		}
	}
	if q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		t.Fatalf("authorize query missing state/nonce/code_challenge: %v", q)
	}
	if stateCookie == "" {
		t.Fatal("state cookie missing")
	}
}

// Full flow: start -> callback valid -> session cookie -> /admin/api/users 200;
// google_sub is bound; a second login with the same sub works.
func TestOAuthGoogleCallbackCreatesSession(t *testing.T) {
	e, fg := googleEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	q, stateCookie := startOAuth(t, e)
	fg.setIDToken(func(code string) (string, int) {
		if code != "auth-code-1" {
			return "", http.StatusBadRequest
		}
		return fg.signer.token(t, map[string]any{
			"iss": "https://accounts.google.com", "aud": "test-client-id",
			"sub": "google-sub-alice", "email": "admin@example.com", "email_verified": true,
			"nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		}), 0
	})
	resp, _, sessionCookie := e.doGoogleCallback(url.Values{"code": {"auth-code-1"}, "state": {q.Get("state")}}, stateCookie)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("callback = %d", resp.StatusCode)
	}
	if sessionCookie == "" {
		t.Fatal("no goga_session cookie issued")
	}
	// The token exchange sent the PKCE verifier and client credentials.
	form := fg.lastPostForm()
	if form.Get("code") != "auth-code-1" || form.Get("client_id") != "test-client-id" ||
		form.Get("client_secret") != "test-client-secret" || form.Get("grant_type") != "authorization_code" ||
		form.Get("code_verifier") == "" {
		t.Fatalf("token exchange form = %v", form)
	}
	// The PKCE challenge in the authorize URL matches SHA256(verifier).
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	if b64(sum[:]) != q.Get("code_challenge") {
		t.Fatalf("code_verifier does not match code_challenge in start URL")
	}
	// google_sub is bound to the allowlisted admin.
	a, err := e.access.GetAdminByEmail(context.Background(), "admin@example.com")
	if err != nil || a.GoogleSub == nil || *a.GoogleSub != "google-sub-alice" {
		t.Fatalf("admin after callback = %+v, %v", a, err)
	}
	// The session cookie opens the console.
	resp, v := e.doWithCookie(http.MethodGet, "/admin/api/users", sessionCookie)
	if resp.StatusCode != 200 {
		t.Fatalf("/admin/api/users with session = %d %v", resp.StatusCode, v)
	}
	// A second login with the same Google account works and keeps the binding.
	q2, stateCookie2 := startOAuth(t, e)
	fg.setIDToken(func(code string) (string, int) {
		return fg.signer.token(t, map[string]any{
			"iss": "accounts.google.com", "aud": "test-client-id",
			"sub": "google-sub-alice", "email": "admin@example.com", "email_verified": true,
			"nonce": q2.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		}), 0
	})
	resp, _, cookie2 := e.doGoogleCallback(url.Values{"code": {"auth-code-2"}, "state": {q2.Get("state")}}, stateCookie2)
	if resp.StatusCode != http.StatusFound || cookie2 == "" {
		t.Fatalf("second login = %d cookie=%q", resp.StatusCode, cookie2)
	}
}

// A Google email not in the admins allowlist is 403 forbidden_admin and no
// session cookie is issued.
func TestOAuthGoogleEmailNotAllowlisted(t *testing.T) {
	e, fg := googleEnv(t)
	q, stateCookie := startOAuth(t, e)
	fg.setIDToken(func(string) (string, int) {
		return fg.signer.token(t, map[string]any{
			"iss": "https://accounts.google.com", "aud": "test-client-id",
			"sub": "google-sub-stranger", "email": "stranger@example.com", "email_verified": true,
			"nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
		}), 0
	})
	resp, v, cookie := e.doGoogleCallback(url.Values{"code": {"c"}, "state": {q.Get("state")}}, stateCookie)
	if resp.StatusCode != 403 || errorCode(t, v) != "forbidden_admin" {
		t.Fatalf("= %d %v, want 403 forbidden_admin", resp.StatusCode, v)
	}
	if cookie != "" {
		t.Fatal("session cookie issued for non-allowlisted email")
	}
}

// An admin row already bound to a different Google sub is forbidden.
func TestOAuthGoogleSubMismatch(t *testing.T) {
	e, fg := googleEnv(t)
	ctx := context.Background()
	if err := e.db.SeedAdmin(ctx, "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	a, err := e.access.GetAdminByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.access.BindGoogleSub(ctx, a.ID, "google-sub-original"); err != nil {
		t.Fatal(err)
	}
	q, stateCookie := startOAuth(t, e)
	fg.setIDToken(func(string) (string, int) {
		return fg.signer.token(t, map[string]any{
			"iss": "https://accounts.google.com", "aud": "test-client-id",
			"sub": "google-sub-other", "email": "admin@example.com", "email_verified": true,
			"nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
		}), 0
	})
	resp, v, _ := e.doGoogleCallback(url.Values{"code": {"c"}, "state": {q.Get("state")}}, stateCookie)
	if resp.StatusCode != 403 || errorCode(t, v) != "forbidden_admin" {
		t.Fatalf("= %d %v, want 403 forbidden_admin", resp.StatusCode, v)
	}
}

// Bad/missing state is 401 oauth_state_invalid.
func TestOAuthGoogleBadState(t *testing.T) {
	e, fg := googleEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	q, stateCookie := startOAuth(t, e)
	fg.setIDToken(func(string) (string, int) {
		return fg.signer.token(t, map[string]any{
			"iss": "https://accounts.google.com", "aud": "test-client-id",
			"sub": "google-sub-alice", "email": "admin@example.com", "email_verified": true,
			"nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
		}), 0
	})
	cases := []struct {
		name   string
		query  url.Values
		cookie string
	}{
		{"no state cookie", url.Values{"code": {"c"}, "state": {q.Get("state")}}, ""},
		{"tampered state cookie", url.Values{"code": {"c"}, "state": {q.Get("state")}}, stateCookie + "x"},
		{"mismatched state param", url.Values{"code": {"c"}, "state": {"wrong"}}, stateCookie},
		{"missing state param", url.Values{"code": {"c"}}, stateCookie},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, v, cookie := e.doGoogleCallback(tc.query, tc.cookie)
			if resp.StatusCode != 401 || errorCode(t, v) != "oauth_state_invalid" {
				t.Fatalf("= %d %v, want 401 oauth_state_invalid", resp.StatusCode, v)
			}
			if cookie != "" {
				t.Fatal("session cookie issued on bad state")
			}
		})
	}
}

// Google returning error=access_denied is 401 oauth_denied.
func TestOAuthGoogleDenied(t *testing.T) {
	e, _ := googleEnv(t)
	_, stateCookie := startOAuth(t, e)
	resp, v, cookie := e.doGoogleCallback(url.Values{"error": {"access_denied"}}, stateCookie)
	if resp.StatusCode != 401 || errorCode(t, v) != "oauth_denied" {
		t.Fatalf("= %d %v, want 401 oauth_denied", resp.StatusCode, v)
	}
	if cookie != "" {
		t.Fatal("session cookie issued on denied")
	}
}

// Bad ID tokens (expired, wrong issuer, wrong audience, wrong nonce,
// unverified email, bad signature, alg none) are all 401 unauthorized_admin.
func TestOAuthGoogleRejectsBadIDTokens(t *testing.T) {
	other := newSigner(t)
	cases := map[string]func(q url.Values, fg *fakeGoogle) string{
		"expired": func(q url.Values, fg *fakeGoogle) string {
			return fg.signer.token(t, map[string]any{
				"iss": "https://accounts.google.com", "aud": "test-client-id", "sub": "s", "email": "admin@example.com",
				"email_verified": true, "nonce": q.Get("nonce"), "exp": time.Now().Add(-time.Minute).Unix(),
			})
		},
		"wrong issuer": func(q url.Values, fg *fakeGoogle) string {
			return fg.signer.token(t, map[string]any{
				"iss": "https://evil.example.com", "aud": "test-client-id", "sub": "s", "email": "admin@example.com",
				"email_verified": true, "nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
			})
		},
		"wrong audience": func(q url.Values, fg *fakeGoogle) string {
			return fg.signer.token(t, map[string]any{
				"iss": "https://accounts.google.com", "aud": "someone-else", "sub": "s", "email": "admin@example.com",
				"email_verified": true, "nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
			})
		},
		"wrong nonce": func(q url.Values, fg *fakeGoogle) string {
			return fg.signer.token(t, map[string]any{
				"iss": "https://accounts.google.com", "aud": "test-client-id", "sub": "s", "email": "admin@example.com",
				"email_verified": true, "nonce": "not-the-nonce", "exp": time.Now().Add(time.Hour).Unix(),
			})
		},
		"unverified email": func(q url.Values, fg *fakeGoogle) string {
			return fg.signer.token(t, map[string]any{
				"iss": "https://accounts.google.com", "aud": "test-client-id", "sub": "s", "email": "admin@example.com",
				"email_verified": false, "nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
			})
		},
		"bad signature": func(q url.Values, fg *fakeGoogle) string {
			return other.token(t, map[string]any{
				"iss": "https://accounts.google.com", "aud": "test-client-id", "sub": "s", "email": "admin@example.com",
				"email_verified": true, "nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
			})
		},
		"alg none": func(q url.Values, fg *fakeGoogle) string {
			return b64([]byte(`{"alg":"none"}`)) + "." + b64([]byte(`{"sub":"s","email":"admin@example.com"}`)) + "."
		},
	}
	for name, makeTok := range cases {
		t.Run(name, func(t *testing.T) {
			e, fg := googleEnv(t)
			if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
				t.Fatal(err)
			}
			q, stateCookie := startOAuth(t, e)
			fg.setIDToken(func(string) (string, int) { return makeTok(q, fg), 0 })
			resp, v, cookie := e.doGoogleCallback(url.Values{"code": {"c"}, "state": {q.Get("state")}}, stateCookie)
			if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
				t.Fatalf("= %d %v, want 401 unauthorized_admin", resp.StatusCode, v)
			}
			if cookie != "" {
				t.Fatal("session cookie issued for bad id token")
			}
		})
	}
}

// A token exchange failure is 401 unauthorized_admin.
func TestOAuthGoogleTokenExchangeFailure(t *testing.T) {
	e, fg := googleEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	q, stateCookie := startOAuth(t, e)
	fg.setIDToken(func(string) (string, int) { return "", http.StatusBadRequest })
	resp, v, cookie := e.doGoogleCallback(url.Values{"code": {"bad-code"}, "state": {q.Get("state")}}, stateCookie)
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("= %d %v, want 401 unauthorized_admin", resp.StatusCode, v)
	}
	if cookie != "" {
		t.Fatal("session cookie issued when token exchange failed")
	}
}

// No session at all is 401 unauthorized_admin; a tampered session cookie too.
func TestCookieNoSession(t *testing.T) {
	e, _ := googleEnv(t)
	resp, v := e.doWithCookie(http.MethodGet, "/admin/api/users", "")
	if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
		t.Fatalf("no session = %d %v", resp.StatusCode, v)
	}
	for _, val := range []string{"junk", "1.9999999999.badsig", "1.1."} {
		resp, v := e.doWithCookie(http.MethodGet, "/admin/api/users", SessionCookieName+"="+val)
		if resp.StatusCode != 401 || errorCode(t, v) != "unauthorized_admin" {
			t.Fatalf("cookie %q = %d %v, want 401 unauthorized_admin", val, resp.StatusCode, v)
		}
	}
}

// A Goga API key is NOT a console credential (ADR-6/ADR-7).
func TestAPIKeyIsNotConsoleSession(t *testing.T) {
	e, _ := googleEnv(t)
	u := e.mkUser("local@example.com")
	issued, err := e.access.IssueAPIKey(context.Background(), u.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/api/users", nil)
	req.Header.Set("Authorization", "Bearer "+issued.APIKey)
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("local key = %d, want 401 (API keys are not console credentials)", resp.StatusCode)
	}
}

// Password login routes are gone (ADR-7): 401 without a session, never 200.
func TestPasswordRoutesRemoved(t *testing.T) {
	e, _ := googleEnv(t)
	for _, path := range []string{"/admin/api/auth/login", "/admin/api/auth/password"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"email":"admin@example.com","password":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("POST %s = %d, want 401 (route removed)", path, resp.StatusCode)
		}
	}
}

// Logout clears the session cookie and the console refuses afterwards.
func TestLogout(t *testing.T) {
	e, fg := googleEnv(t)
	if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	q, stateCookie := startOAuth(t, e)
	fg.setIDToken(func(string) (string, int) {
		return fg.signer.token(t, map[string]any{
			"iss": "https://accounts.google.com", "aud": "test-client-id",
			"sub": "google-sub-alice", "email": "admin@example.com", "email_verified": true,
			"nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
		}), 0
	})
	_, _, cookie := e.doGoogleCallback(url.Values{"code": {"c"}, "state": {q.Get("state")}}, stateCookie)
	if cookie == "" {
		t.Fatal("no session cookie")
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/api/auth/logout", nil)
	req.Header.Set("Cookie", cookie)
	resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("logout = %d, want 204", resp.StatusCode)
	}
	var cleared bool
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("logout did not clear goga_session")
	}
}

// When Google is not configured, start answers 503 with an error envelope.
func TestOAuthGoogleUnavailable(t *testing.T) {
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.All("/admin/api/*", k.Handler())
	req := httptest.NewRequest(http.MethodGet, "/admin/api/auth/google", nil)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("unconfigured google start = %d, want 503", resp.StatusCode)
	}
}

// The state cookie cannot be replayed after expiry.
func TestOAuthStateExpired(t *testing.T) {
	k := &GoogleAuth{cfg: GoogleConfig{Secret: make([]byte, 32)}}
	old := k.encodeState(oauthState{Exp: time.Now().Add(-time.Minute).Unix(), State: "s", Nonce: "n", Verifier: "v"})
	if _, err := k.decodeState(old); err == nil {
		t.Fatal("expired state decoded; want error")
	}
	// Return path is sanitized: only local "/..." paths survive.
	if got := safeReturnPath("https://evil.example.com/x"); got != "/admin/" {
		t.Fatalf("safeReturnPath(abs) = %q, want /admin/", got)
	}
	if got := safeReturnPath("//evil.example.com"); got != "/admin/" {
		t.Fatalf("safeReturnPath(//) = %q, want /admin/", got)
	}
	if got := safeReturnPath("/admin/#/logs"); got != "/admin/#/logs" {
		t.Fatalf("safeReturnPath(local) = %q", got)
	}
}

// E9: when the configured redirect URI is HTTPS, the OAuth state and session
// cookies must be Secure; a local http:// setup must stay non-Secure.
func TestCookiesSecureFromHTTPSConfig(t *testing.T) {
	run := func(t *testing.T, redirect string) (state, session *http.Cookie) {
		t.Helper()
		e := newEnv(t)
		fg := newFakeGoogle(t)
		if err := e.db.SeedAdmin(context.Background(), "admin@example.com"); err != nil {
			t.Fatal(err)
		}
		k, err := Mount(Deps{
			Access: e.access, Registry: e.reg, UsageLog: e.logs, Secret: make([]byte, 32),
			Google: GoogleConfig{
				ClientID: "test-client-id", ClientSecret: "test-client-secret",
				RedirectURI:  redirect,
				AuthorizeURL: fg.authorizeURL(), TokenURL: fg.tokenURL(), JWKSURL: fg.jwksURL(),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		app := fiber.New()
		app.All("/admin/api/*", k.Handler())
		e.app = app

		q, stateRaw := startOAuth(t, e)
		// startOAuth closes its response; read the state cookie flags from a
		// second start request.
		req := httptest.NewRequest(http.MethodGet, "/admin/api/auth/google", nil)
		resp, err := e.app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		for _, c := range resp.Cookies() {
			if c.Name == oauthStateCookieName {
				state = c
			}
		}
		fg.setIDToken(func(string) (string, int) {
			return fg.signer.token(t, map[string]any{
				"iss": "https://accounts.google.com", "aud": "test-client-id",
				"sub": "google-sub-alice", "email": "admin@example.com", "email_verified": true,
				"nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
			}), 0
		})
		cbResp, _, _ := e.doGoogleCallback(url.Values{"code": {"c"}, "state": {q.Get("state")}}, stateRaw)
		for _, c := range cbResp.Cookies() {
			if c.Name == SessionCookieName && c.Value != "" {
				session = c
			}
		}
		return state, session
	}

	t.Run("https", func(t *testing.T) {
		state, session := run(t, "https://goga.example.com/admin/api/auth/callback")
		if state == nil || !state.Secure {
			t.Fatalf("state cookie Secure = %v, want true", state != nil && state.Secure)
		}
		if session == nil || !session.Secure {
			t.Fatalf("session cookie Secure = %v, want true", session != nil && session.Secure)
		}
	})
	t.Run("http", func(t *testing.T) {
		state, session := run(t, "http://localhost:8080/admin/api/auth/callback")
		if state == nil || state.Secure {
			t.Fatalf("state cookie Secure = %v, want false", state != nil && state.Secure)
		}
		if session == nil || session.Secure {
			t.Fatalf("session cookie Secure = %v, want false", session != nil && session.Secure)
		}
	})
}

// E10: a backslash in the return path is normalized to "/" by browsers, so
// "/\evil.com" would become a protocol-relative redirect; reject it.
func TestSafeReturnPathRejectsBackslash(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`/ok`, `/ok`},
		{`/admin/#/logs`, `/admin/#/logs`},
		{`//evil.com`, `/admin/`},
		{`/\evil.com`, `/admin/`},
		{`\\evil.com`, `/admin/`},
		{`/a\b`, `/admin/`},
		{`https://evil.com/x`, `/admin/`},
		{``, `/admin/`},
	}
	for _, tc := range cases {
		if got := safeReturnPath(tc.in); got != tc.want {
			t.Errorf("safeReturnPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
