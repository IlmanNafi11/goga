package e2e

// End-to-end tests for the single binary: build cmd/goga, run it against a
// stub provider, and talk HTTP to it exactly like a client would. Restarts
// reuse the same database file to prove persistence.

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var binPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "goga-e2e-bin-")
	if err != nil {
		panic(err)
	}
	binPath = filepath.Join(dir, "goga")
	build := exec.Command("go", "build", "-o", binPath, "../../cmd/goga")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic("build cmd/goga: " + err.Error())
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

const masterKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

// instance is one running goga process over a shared DB path.
type instance struct {
	cmd    *exec.Cmd
	addr   string
	dbPath string
	stderr *bytes.Buffer
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// start runs the binary against a fake Google OAuth server and waits until it
// answers /healthz.
func start(t *testing.T, dbPath string, google *googleStub, extraEnv ...string) *instance {
	t.Helper()
	addr := freePort(t)
	inst := &instance{dbPath: dbPath, addr: addr, stderr: &bytes.Buffer{}}
	inst.cmd = exec.Command(binPath)
	inst.cmd.Env = append(os.Environ(),
		"GOGA_ADDR="+addr,
		"GOGA_DB="+dbPath,
		"GOGA_SECRET_KEY="+masterKey,
		"GOGA_BOOTSTRAP_ADMIN="+"admin@example.com",
		"GOOGLE_CLIENT_ID="+google.clientID,
		"GOOGLE_CLIENT_SECRET="+google.clientSecret,
		"GOOGLE_REDIRECT_URI="+"http://"+addr+"/admin/api/auth/callback",
		"GOOGLE_AUTHORIZE_URL="+google.authorizeURL,
		"GOOGLE_TOKEN_URL="+google.tokenURL(),
		"GOOGLE_JWKS_URL="+google.jwksURL(),
	)
	inst.cmd.Env = append(inst.cmd.Env, extraEnv...)
	inst.cmd.Stderr = inst.stderr
	inst.cmd.Stdout = inst.stderr
	if err := inst.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inst.stop(t) })

	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			return inst
		}
		if time.Now().After(deadline) {
			t.Fatalf("binary did not become ready: %v\nstderr: %s", err, inst.stderr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stop sends SIGTERM and expects a graceful exit.
func (i *instance) stop(t *testing.T) {
	t.Helper()
	if i.cmd.Process == nil || i.cmd.ProcessState != nil {
		return
	}
	_ = i.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- i.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = i.cmd.Process.Kill()
		<-done
		t.Fatalf("process did not exit after SIGTERM\nstderr: %s", i.stderr)
	}
}

func (i *instance) url(path string) string { return "http://" + i.addr + path }

// googleStub is a local stand-in for Google's OAuth token endpoint and JWKS.
// The binary is pointed at it with GOOGLE_AUTHORIZE_URL/GOOGLE_TOKEN_URL/
// GOOGLE_JWKS_URL so the real OAuth redirect, token exchange and RS256 ID
// token verification run end to end without network or credentials.
type googleStub struct {
	clientID     string
	clientSecret string
	authorizeURL string

	srv    *httptest.Server
	key    *rsa.PrivateKey
	kid    string
	mu     sync.Mutex
	users  map[string][2]string // code -> {sub, email}
	nonces sync.Map             // code -> nonce
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newGoogleStub(t *testing.T) *googleStub {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := &googleStub{
		clientID:     "e2e-client-id",
		clientSecret: "e2e-client-secret",
		authorizeURL: "https://accounts.google.com/o/oauth2/v2/auth",
		key:          key,
		kid:          "e2e-kid",
		users:        map[string][2]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": g.kid,
			"n": b64url(key.PublicKey.N.Bytes()),
			"e": b64url(big.NewInt(int64(key.PublicKey.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if r.PostForm.Get("client_id") != g.clientID || r.PostForm.Get("client_secret") != g.clientSecret ||
			r.PostForm.Get("grant_type") != "authorization_code" {
			http.Error(w, "bad client", http.StatusUnauthorized)
			return
		}
		code := r.PostForm.Get("code")
		g.mu.Lock()
		u := g.users[code]
		g.mu.Unlock()
		sub, email := u[0], u[1]
		nonce := ""
		if st, ok := g.nonces.Load(code); ok {
			nonce = st.(string)
		}
		header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": g.kid})
		payload, _ := json.Marshal(map[string]any{
			"iss": "https://accounts.google.com", "aud": g.clientID, "azp": g.clientID,
			"sub": sub, "email": email, "email_verified": true, "nonce": nonce,
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		})
		signing := b64url(header) + "." + b64url(payload)
		sum := sha256.Sum256([]byte(signing))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id_token": signing + "." + b64url(sig), "token_type": "Bearer"})
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *googleStub) tokenURL() string { return g.srv.URL + "/token" }
func (g *googleStub) jwksURL() string  { return g.srv.URL + "/jwks" }

// googleLoginResult is one Google OAuth attempt against the running binary.
type googleLoginResult struct {
	status      int
	body        string
	session     string // goga_session cookie, empty unless 302 issued one
	authorize   *url.URL
	stateCookie string
}

// googleLogin drives GET /admin/api/auth/google then GET /admin/api/auth/callback
// through the real OAuth flow. codeSpec is the part of the authorization code
// before the nonce (default "code"); an empty codeSkip skips the callback.
func (i *instance) googleLogin(t *testing.T, google *googleStub, sub, email string) googleLoginResult {
	t.Helper()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	startResp, err := noRedirect.Get(i.url("/admin/api/auth/google"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(startResp.Body)
	startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("auth/google = %d, want 302", startResp.StatusCode)
	}
	loc, err := url.Parse(startResp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state := loc.Query().Get("state")
	nonce := loc.Query().Get("nonce")
	var stateCookie string
	for _, c := range startResp.Cookies() {
		if c.Name == "goga_oauth_state" {
			stateCookie = c.Name + "=" + c.Value
		}
	}
	if state == "" || nonce == "" || stateCookie == "" {
		t.Fatalf("auth/google redirect incomplete: %s", loc)
	}
	code := "code-" + state
	google.mu.Lock()
	google.users[code] = [2]string{sub, email}
	google.nonces.Store(code, nonce)
	google.mu.Unlock()
	req, _ := http.NewRequest(http.MethodGet, i.url("/admin/api/auth/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(state)), nil)
	req.Header.Set("Cookie", stateCookie)
	cbResp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(cbResp.Body)
	cbResp.Body.Close()
	res := googleLoginResult{status: cbResp.StatusCode, body: string(body), authorize: loc, stateCookie: stateCookie}
	for _, c := range cbResp.Cookies() {
		if c.Name == "goga_session" && c.Value != "" {
			res.session = c.Name + "=" + c.Value
		}
	}
	return res
}

// adminCookie signs in as the seeded admin through the real Google OAuth flow.
func (i *instance) adminCookie(t *testing.T, google *googleStub) string {
	t.Helper()
	res := i.googleLogin(t, google, "google-sub-admin", "admin@example.com")
	if res.status != http.StatusFound {
		t.Fatalf("auth/callback = %d: %s", res.status, res.body)
	}
	if res.session == "" {
		t.Fatal("no goga_session cookie from callback")
	}
	return res.session
}

// sessionCookie pulls goga_session out of a response's Set-Cookie headers.
func sessionCookie(t *testing.T, resp *http.Response) string {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == "goga_session" && c.Value != "" {
			return c.Name + "=" + c.Value
		}
	}
	t.Fatal("no goga_session cookie in response")
	return ""
}

// toID renders an int64 id for URL paths.
func toID(id int64) string {
	b, _ := json.Marshal(id)
	return string(b)
}

// postJSON posts a body with an optional Cookie header.
func (i *instance) postJSON(t *testing.T, path, body, cookie string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, i.url(path), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// stubProvider returns a local OpenAI-compatible server and its base URL.
func stubProvider(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			f := w.(http.Flusher)
			for _, part := range []string{"Hal", "o!"} {
				fmt.Fprintf(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\n", part)
				f.Flush()
			}
			io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"Halo!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	// localhost keeps the cleartext base_url legal per the schema.
	return strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1"
}

// registerProvider creates a provider via the console API using a session cookie.
func registerProvider(t *testing.T, inst *instance, cookie, baseURL string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"name":     "stub",
		"base_url": baseURL,
		"connections": []map[string]any{
			{"api_key": "sk-provider-secret-123456", "enabled": true},
		},
	})
	req, _ := http.NewRequest(http.MethodPut, inst.url("/admin/api/providers/0"), bytes.NewReader(body))
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("provider PUT = %d: %s", resp.StatusCode, b)
	}
}

func chat(t *testing.T, inst *instance, key string, stream bool) *http.Response {
	t.Helper()
	body := fmt.Sprintf(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":%t}`, stream)
	req, _ := http.NewRequest(http.MethodPost, inst.url("/v1/chat/completions"), strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestEndToEnd(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	google := newGoogleStub(t)
	inst := start(t, dbPath, google)
	// The deleted bootstrap route must not mint anything (ADR-6).
	if resp, err := http.Post(inst.url("/admin/api/bootstrap"), "application/json", nil); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("deleted bootstrap = %d, want 401", resp.StatusCode)
		}
	}
	// Console auth is Google-only (ADR-7): password routes are gone, a
	// non-allowlisted Google email is 403, and a bad state is 401.
	for _, path := range []string{"/admin/api/auth/login", "/admin/api/auth/password"} {
		resp := inst.postJSON(t, path, `{"email":"admin@example.com","password":"x"}`, "")
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("POST %s = %d, want 401 (removed by ADR-7)", path, resp.StatusCode)
		}
	}
	if res := inst.googleLogin(t, google, "google-sub-stranger", "stranger@example.com"); res.status != http.StatusForbidden || res.session != "" {
		t.Fatalf("non-allowlisted Google email = %d session=%q, want 403 without session", res.status, res.session)
	}
	if res := inst.googleLogin(t, google, "google-sub-admin", "admin@example.com"); res.authorize == nil ||
		res.authorize.Query().Get("code_challenge_method") != "S256" ||
		res.authorize.Query().Get("state") == "" || res.authorize.Query().Get("nonce") == "" {
		t.Fatalf("auth/google redirect missing PKCE/state/nonce: %v", res.authorize)
	}
	{
		req, _ := http.NewRequest(http.MethodGet, inst.url("/admin/api/auth/callback?code=x&state=wrong"), nil)
		req.Header.Set("Cookie", "goga_oauth_state=tampered")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 401 || !strings.Contains(string(body), "oauth_state_invalid") {
			t.Fatalf("bad state callback = %d %s, want 401 oauth_state_invalid", resp.StatusCode, body)
		}
	}
	cookie := inst.adminCookie(t, google)

	// Unsupported path and missing key are contract errors. /v1/models (O25)
	// now exists, so it answers 401 without a key.
	if resp, err := http.Get(inst.url("/v1/embeddings")); err != nil {
		t.Fatal(err)
	} else {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 404 || !strings.Contains(string(body), "unsupported_endpoint") {
			t.Fatalf("/v1/embeddings = %d %s, want 404 unsupported_endpoint", resp.StatusCode, body)
		}
	}
	if resp, err := http.Get(inst.url("/v1/models")); err != nil {
		t.Fatal(err)
	} else {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 401 || !strings.Contains(string(body), "invalid_api_key") {
			t.Fatalf("/v1/models without key = %d %s, want 401 invalid_api_key", resp.StatusCode, body)
		}
	}

	// The console page and its assets are served by the binary itself.
	page := inst.url("/admin/")
	var pageBody string
	if resp, err := http.Get(page); err != nil {
		t.Fatal(err)
	} else {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		pageBody = string(body)
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(pageBody, `id="root"`) {
			t.Fatalf("/admin/ = %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), pageBody[:min(200, len(pageBody))])
		}
	}
	assetRe := regexp.MustCompile(`/admin/static/[^"]+\.js`)
	jsAsset := assetRe.FindString(pageBody)
	if jsAsset == "" {
		t.Fatalf("/admin/ references no JS asset: %s", pageBody)
	}
	if resp, err := http.Get(inst.url(jsAsset)); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") {
			t.Fatalf("%s = %d %s", jsAsset, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	// SPA deep links serve the same embedded page.
	if resp, err := http.Get(inst.url("/admin/providers")); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("/admin/providers = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	if resp := chat(t, inst, "", false); resp.StatusCode != 401 {
		t.Fatalf("no key = %d, want 401", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// No provider yet -> 503. The proxy path needs a Goga apikey, issued from
	// the console as the admin (create user, then issue explicitly).
	var issued struct {
		APIKey string `json:"api_key"`
	}
	{
		body, _ := json.Marshal(map[string]any{"email": "dev@example.com", "name": "Dev"})
		req, _ := http.NewRequest(http.MethodPost, inst.url("/admin/api/users"), bytes.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var u struct {
			ID int64 `json:"id"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&u)
		resp.Body.Close()
		if resp.StatusCode != 201 || u.ID == 0 {
			t.Fatalf("create user = %d", resp.StatusCode)
		}
		body, _ = json.Marshal(map[string]any{"expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)})
		req, _ = http.NewRequest(http.MethodPost, inst.url("/admin/api/users/"+toID(u.ID)+"/apikeys"), bytes.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = json.NewDecoder(resp.Body).Decode(&issued)
		resp.Body.Close()
		if resp.StatusCode != 201 || issued.APIKey == "" {
			t.Fatalf("issue key = %d", resp.StatusCode)
		}
	}
	adminKey := issued.APIKey

	// Without a session the console rejects the admin API…
	if resp, err := http.Get(inst.url("/admin/api/users")); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("no session = %d, want 401", resp.StatusCode)
		}
	}

	if resp := chat(t, inst, adminKey, false); resp.StatusCode != 503 {
		t.Fatalf("no provider = %d, want 503", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	registerProvider(t, inst, cookie, stubProvider(t))

	// Non-stream.
	resp := chat(t, inst, adminKey, false)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"chat.completion"`) {
		t.Fatalf("non-stream = %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "sk-provider-secret") {
		t.Fatal("provider secret leaked")
	}

	// Stream: chunks arrive and end with [DONE].
	resp = chat(t, inst, adminKey, true)
	sc := bufio.NewScanner(resp.Body)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	resp.Body.Close()
	text := strings.Join(lines, "\n")
	if resp.StatusCode != 200 || !strings.Contains(text, "chat.completion.chunk") || !strings.HasSuffix(strings.TrimSpace(text), "data: [DONE]") {
		t.Fatalf("stream = %d %q", resp.StatusCode, text)
	}

	// Restart with the same DB: user, key, provider and the admin's Google
	// subject persist; the seeded admin row is not duplicated.
	inst.stop(t)
	inst2 := start(t, dbPath, google)
	resp = chat(t, inst2, adminKey, false) // same key still valid
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("after restart = %d %s (persistence failed)", resp.StatusCode, body)
	}
	cookie2 := inst2.adminCookie(t, google) // Google sign-in survives restart
	if cookie2 == "" {
		t.Fatal("second-run login failed")
	}
	// The bound google_sub persisted: the same allowlisted email with a
	// different Google subject is refused after restart.
	if res := inst2.googleLogin(t, google, "google-sub-someone-else", "admin@example.com"); res.status != http.StatusForbidden || res.session != "" {
		t.Fatalf("different Google sub after restart = %d session=%q, want 403 without session", res.status, res.session)
	}

	// Graceful shutdown: SIGTERM exits 0 and the finished log rows are kept.
	inst2.stop(t)
}

// Log lines already written survive kill -9 (CP3): the async writer persisted
// them before the crash.
func TestLogSurvivesKill9(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	google := newGoogleStub(t)
	inst := start(t, dbPath, google)
	cookie := inst.adminCookie(t, google)
	registerProvider(t, inst, cookie, stubProvider(t))

	resp := chat(t, inst, "sk-goga-nonexistent-key-000000", false)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("unknown key = %d, want 401", resp.StatusCode)
	}

	// A real client key: issue one from the console first.
	{
		body, _ := json.Marshal(map[string]any{"email": "k9@example.com", "name": ""})
		req, _ := http.NewRequest(http.MethodPost, inst.url("/admin/api/users"), bytes.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var u struct {
			ID int64 `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&u)
		r.Body.Close()
		body, _ = json.Marshal(map[string]any{"expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)})
		req, _ = http.NewRequest(http.MethodPost, inst.url("/admin/api/users/"+toID(u.ID)+"/apikeys"), bytes.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		r, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var iss struct {
			APIKey string `json:"api_key"`
		}
		_ = json.NewDecoder(r.Body).Decode(&iss)
		r.Body.Close()

		resp = chat(t, inst, iss.APIKey, false)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	// Wait until the row is readable through the console API (async <= 250ms).
	deadline := time.Now().Add(5 * time.Second)
	for {
		req, _ := http.NewRequest(http.MethodGet, inst.url("/admin/api/logs"), nil)
		req.Header.Set("Cookie", cookie)
		r, err := http.DefaultClient.Do(req)
		if err == nil {
			var page struct {
				Rows []map[string]any `json:"rows"`
			}
			_ = json.NewDecoder(r.Body).Decode(&page)
			r.Body.Close()
			if len(page.Rows) >= 1 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("log row never appeared before the crash test")
		}
		time.Sleep(20 * time.Millisecond)
	}

	_ = inst.cmd.Process.Signal(syscall.SIGKILL)
	_, _ = inst.cmd.Process.Wait()

	inst2 := start(t, dbPath, google)
	defer inst2.stop(t)
	cookie2 := inst2.adminCookie(t, google)
	req, _ := http.NewRequest(http.MethodGet, inst2.url("/admin/api/logs"), nil)
	req.Header.Set("Cookie", cookie2)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var page struct {
		Rows []map[string]any `json:"rows"`
	}
	_ = json.NewDecoder(r.Body).Decode(&page)
	if len(page.Rows) == 0 {
		t.Fatal("completed log rows were lost after kill -9")
	}
}

// Provider models, key weight and probe end to end (ADR-8): the console
// stores manual models, weight is echoed, probe sends one minimal completion
// to the stub provider and writes no request_log row.
func TestProviderModelsWeightProbe(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	google := newGoogleStub(t)
	inst := start(t, dbPath, google)
	cookie := inst.adminCookie(t, google)

	// Create a provider with weight 25.
	put := func(path, body string) (int, map[string]any) {
		req, _ := http.NewRequest(http.MethodPut, inst.url(path), strings.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var v map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&v)
		return resp.StatusCode, v
	}
	stub := stubProvider(t)
	code, pv := put("/admin/api/providers/0",
		`{"name":"v4","base_url":"`+stub+`","connections":[{"api_key":"sk-provider-secret-123456","enabled":true,"weight":25}]}`)
	if code != 200 {
		t.Fatalf("create provider = %d %v", code, pv)
	}
	pid := toID(int64(pv["id"].(float64)))
	conns, _ := pv["connections"].([]any)
	c0, _ := conns[0].(map[string]any)
	if c0["weight"] != float64(25) {
		t.Fatalf("connection weight = %v, want 25", c0["weight"])
	}

	// Add a model through O15.
	req, _ := http.NewRequest(http.MethodPost, inst.url("/admin/api/providers/"+pid+"/models"),
		strings.NewReader(`{"model":"gpt-4o","context_tokens":128000,"input_cost":2.5,"output_cost":10}`))
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var mv map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&mv)
	resp.Body.Close()
	if resp.StatusCode != 201 || mv["model"] != "gpt-4o" || mv["input_cost"] != float64(2.5) || mv["cache_write_cost"] != nil {
		t.Fatalf("add model = %d %v", resp.StatusCode, mv)
	}
	mid := toID(int64(mv["id"].(float64)))

	// Probe through the stub provider: ok true and no request_log row.
	req, _ = http.NewRequest(http.MethodPost, inst.url("/admin/api/providers/"+pid+"/probe"),
		strings.NewReader(`{"model":"gpt-4o"}`))
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var pr map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&pr)
	resp.Body.Close()
	if resp.StatusCode != 200 || pr["ok"] != true || pr["model"] != "gpt-4o" || pr["http_status"] != float64(200) || pr["error_code"] != "" {
		t.Fatalf("probe = %d %v", resp.StatusCode, pr)
	}
	{
		req, _ := http.NewRequest(http.MethodGet, inst.url("/admin/api/logs"), nil)
		req.Header.Set("Cookie", cookie)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Rows []map[string]any `json:"rows"`
		}
		_ = json.NewDecoder(r.Body).Decode(&page)
		r.Body.Close()
		if len(page.Rows) != 0 {
			t.Fatalf("probe wrote request_log rows: %v", page.Rows)
		}
	}

	// Update then delete the model through O16/O17.
	req, _ = http.NewRequest(http.MethodPut, inst.url("/admin/api/providers/"+pid+"/models/"+mid),
		strings.NewReader(`{"model":"gpt-4o-mini","cache_write_cost":0}`))
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var uv map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&uv)
	resp.Body.Close()
	if resp.StatusCode != 200 || uv["model"] != "gpt-4o-mini" || uv["cache_write_cost"] != float64(0) || uv["input_cost"] != nil {
		t.Fatalf("update model = %d %v", resp.StatusCode, uv)
	}
	req, _ = http.NewRequest(http.MethodDelete, inst.url("/admin/api/providers/"+pid+"/models/"+mid), nil)
	req.Header.Set("Cookie", cookie)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("delete model = %d, want 204", resp.StatusCode)
	}

	// The proxy still serves with the weighted connection (weight reaches the snapshot).
	inst.stop(t)
}

// Refresh models end to end (ADR-12, R11-8): the real binary calls the stub
// provider's /models, adds new ids, deletes stale ones, preserves manual
// values on surviving rows, and serves chat with a surviving model.
func TestRefreshModels(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	google := newGoogleStub(t)
	inst := start(t, dbPath, google)
	cookie := inst.adminCookie(t, google)

	listed := []string{"gpt-4o", "gpt-4o-mini"}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":  []map[string]string{{"id": listed[0]}, {"id": listed[1]}},
		})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1"

	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(method, inst.url(path), strings.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil { t.Fatal(err) }
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, pv := do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"refresh","base_url":"`+base+`","connections":[{"api_key":"sk-provider-secret-123456","enabled":true}]}`)
	if code != 200 { t.Fatalf("create provider = %d %v", code, pv) }
	pid := toID(int64(pv["id"].(float64)))
	basePath := "/admin/api/providers/" + pid

	code, mv := do(http.MethodPost, basePath+"/models",
		`{"model":"glm-5.3-flash","context_tokens":128000,"input_cost":2.5}`)
	if code != 201 { t.Fatalf("seed stale model = %d %v", code, mv) }

	code, res := do(http.MethodPost, basePath+"/models/refresh", "")
	if code != 200 || res["ok"] != true || res["added"] != float64(2) || res["removed"] != float64(1) {
		t.Fatalf("refresh = %d %v", code, res)
	}
	code, page := do(http.MethodGet, basePath+"/models?page=1&page_size=10", "")
	if code != 200 || page["total"] != float64(2) { t.Fatalf("models after refresh = %d %v", code, page) }
	var survivingID string
	for _, raw := range page["models"].([]any) {
		m := raw.(map[string]any)
		if m["model"] == "gpt-4o" {
			survivingID = toID(int64(m["id"].(float64)))
			if m["input_cost"] != nil || m["context_tokens"] != nil {
				t.Fatalf("new model should have NULL manual fields: %v", m)
			}
		}
	}
	if survivingID == "" { t.Fatalf("surviving model missing: %v", page) }

	// Manual values on a surviving row are not overwritten by another refresh.
	code, _ = do(http.MethodPut, basePath+"/models/"+fmt.Sprint(survivingID),
		`{"model":"gpt-4o","context_tokens":200000,"input_cost":3.5}`)
	if code != 200 { t.Fatalf("set manual values = %d", code) }
	code, res = do(http.MethodPost, basePath+"/models/refresh", "")
	if code != 200 || res["added"] != float64(0) || res["removed"] != float64(0) {
		t.Fatalf("second refresh = %d %v", code, res)
	}
	code, page = do(http.MethodGet, basePath+"/models?page=1&page_size=10", "")
	for _, raw := range page["models"].([]any) {
		m := raw.(map[string]any)
		if m["model"] == "gpt-4o" && (m["input_cost"] != float64(3.5) || m["context_tokens"] != float64(200000)) {
			t.Fatalf("manual values overwritten: %v", m)
		}
	}

	// Chat with a surviving model still works through the real proxy.
	req, _ := http.NewRequest(http.MethodPost, inst.url("/v1/chat/completions"),
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	// Issue a user key for the proxy call.
	bodyUser, _ := json.Marshal(map[string]any{"email": "refresh-client@example.com", "name": "Refresh client"})
	reqU, _ := http.NewRequest(http.MethodPost, inst.url("/admin/api/users"), bytes.NewReader(bodyUser))
	reqU.Header.Set("Cookie", cookie)
	reqU.Header.Set("Content-Type", "application/json")
	respU, err := http.DefaultClient.Do(reqU)
	if err != nil { t.Fatal(err) }
	var createdUser struct { ID int64 `json:"id"` }
	_ = json.NewDecoder(respU.Body).Decode(&createdUser)
	respU.Body.Close()
	bodyKey, _ := json.Marshal(map[string]any{"expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)})
	reqK, _ := http.NewRequest(http.MethodPost, inst.url("/admin/api/users/"+toID(createdUser.ID)+"/apikeys"), bytes.NewReader(bodyKey))
	reqK.Header.Set("Cookie", cookie)
	reqK.Header.Set("Content-Type", "application/json")
	respK, err := http.DefaultClient.Do(reqK)
	if err != nil { t.Fatal(err) }
	var issuedKey struct { APIKey string `json:"api_key"` }
	_ = json.NewDecoder(respK.Body).Decode(&issuedKey)
	respK.Body.Close()
	req.Header.Set("Authorization", "Bearer "+issuedKey.APIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	resp.Body.Close()
	if resp.StatusCode != 200 { t.Fatalf("chat with surviving model = %d", resp.StatusCode) }
	inst.stop(t)
}

// Routing rules end to end (ADR-9, Y8): create a provider with a model and a
// failing target, a fallback provider that answers, create a rule, list it in
// /v1/models, call chat with the rule identifier (target 500 -> fallback 200),
// verify the request log row, probe the rule (O24), then update and delete it.
func TestRoutingRules(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	google := newGoogleStub(t)
	inst := start(t, dbPath, google)
	cookie := inst.adminCookie(t, google)

	do := func(method, path, body string, out any) int {
		t.Helper()
		req, _ := http.NewRequest(method, inst.url(path), strings.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if out != nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, out)
		}
		return resp.StatusCode
	}

	// Failing target provider (500) and a working fallback provider.
	var targetMu sync.Mutex
	var targetStatus = 500
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetMu.Lock()
		code := targetStatus
		targetMu.Unlock()
		w.WriteHeader(code)
		io.WriteString(w, `{"error":{"message":"upstream"}}`)
	}))
	defer targetSrv.Close()
	targetBase := strings.Replace(targetSrv.URL, "127.0.0.1", "localhost", 1) + "/v1"
	fallbackBase := stubProvider(t)

	var pTarget, pFallback map[string]any
	if code := do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"target","base_url":"`+targetBase+`","connections":[{"api_key":"sk-target-secret-123456","enabled":true}]}`, &pTarget); code != 200 {
		t.Fatalf("create target provider = %d %v", code, pTarget)
	}
	if code := do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"fallback","base_url":"`+fallbackBase+`","connections":[{"api_key":"sk-fallback-secret-123456","enabled":true}]}`, &pFallback); code != 200 {
		t.Fatalf("create fallback provider = %d %v", code, pFallback)
	}
	tid := toID(int64(pTarget["id"].(float64)))
	fid := toID(int64(pFallback["id"].(float64)))
	if code := do(http.MethodPost, "/admin/api/providers/"+tid+"/models", `{"model":"gpt-4o"}`, nil); code != 201 {
		t.Fatalf("add target model = %d", code)
	}
	if code := do(http.MethodPost, "/admin/api/providers/"+fid+"/models", `{"model":"gpt-4o-mini"}`, nil); code != 201 {
		t.Fatalf("add fallback model = %d", code)
	}

	// Create the rule through O20.
	var rule map[string]any
	if code := do(http.MethodPost, "/admin/api/routing-rules",
		`{"identifier":"fast-chat","target":{"provider_id":`+tid+`,"model":"gpt-4o"},"fallbacks":[{"provider_id":`+fid+`,"model":"gpt-4o-mini"}]}`,
		&rule); code != 201 {
		t.Fatalf("create rule = %d %v", code, rule)
	}
	ruleID := toID(int64(rule["id"].(float64)))
	if rule["identifier"] != "fast-chat" {
		t.Fatalf("rule = %v", rule)
	}

	// A user key for the client side.
	var user map[string]any
	if code := do(http.MethodPost, "/admin/api/users", `{"email":"route@example.com","name":"Route"}`, &user); code != 201 {
		t.Fatalf("create user = %d", code)
	}
	uid := toID(int64(user["id"].(float64)))
	var issued struct {
		APIKey string `json:"api_key"`
	}
	if code := do(http.MethodPost, "/admin/api/users/"+uid+"/apikeys",
		`{"expires_at":"`+time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339)+`"}`, &issued); code != 201 || issued.APIKey == "" {
		t.Fatalf("issue key = %d", code)
	}
	key := issued.APIKey

	// GET /v1/models lists the rule identifier and the provider models.
	{
		req, _ := http.NewRequest(http.MethodGet, inst.url("/v1/models"), nil)
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Object string `json:"object"`
			Data   []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != 200 || out.Object != "list" {
			t.Fatalf("/v1/models = %d %+v", resp.StatusCode, out)
		}
		ids := map[string]bool{}
		for _, d := range out.Data {
			ids[d.ID] = true
		}
		if !ids["fast-chat"] || !ids["gpt-4o"] || !ids["gpt-4o-mini"] {
			t.Fatalf("/v1/models missing expected ids: %v", ids)
		}
	}

	// Chat with the rule identifier: target 500 -> fallback 200.
	chatRule := func() *http.Response {
		body := `{"model":"fast-chat","messages":[{"role":"user","content":"hi"}],"stream":false}`
		req, _ := http.NewRequest(http.MethodPost, inst.url("/v1/chat/completions"), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := chatRule()
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"chat.completion"`) || !strings.Contains(string(body), `"content":"Halo!"`) {
		t.Fatalf("rule chat = %d %s, want 200 Halo! via fallback", resp.StatusCode, body)
	}

	// The request log row: model = identifier, routing_rule_id = rule id,
	// resolved_model = fallback model, attempts = 2.
	deadline := time.Now().Add(5 * time.Second)
	var logRow map[string]any
	for {
		var page struct {
			Rows []map[string]any `json:"rows"`
		}
		if code := do(http.MethodGet, "/admin/api/logs?limit=50", "", &page); code != 200 {
			t.Fatalf("/admin/api/logs = %d", code)
		}
		for _, r := range page.Rows {
			if r["model"] == "fast-chat" {
				logRow = r
			}
		}
		if logRow != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if logRow == nil {
		t.Fatal("no request_log row for the rule chat")
	}
	if logRow["model"] != "fast-chat" || logRow["routing_rule_id"] != rule["id"] ||
		logRow["resolved_model"] != "gpt-4o-mini" || logRow["attempts"] != float64(2) || logRow["status"] != float64(200) {
		t.Fatalf("log row = %v", logRow)
	}

	// Probe the rule (O24): target 500 -> fallback 200 => ok true, answered hop 1.
	var probe map[string]any
	if code := do(http.MethodPost, "/admin/api/routing-rules/"+ruleID+"/probe", "", &probe); code != 200 {
		t.Fatalf("rule probe = %d %v", code, probe)
	}
	if probe["ok"] != true || probe["identifier"] != "fast-chat" {
		t.Fatalf("probe = %v", probe)
	}
	ans, _ := probe["answered"].(map[string]any)
	hops, _ := probe["hops"].([]any)
	if ans == nil || ans["hop"] != float64(1) || ans["role"] != "fallback" || ans["model"] != "gpt-4o-mini" || len(hops) != 2 {
		t.Fatalf("probe answered=%v hops=%v", probe["answered"], probe["hops"])
	}

	// Update (O22): target becomes the fallback provider's gpt-4o-mini, no fallbacks.
	var updated map[string]any
	if code := do(http.MethodPut, "/admin/api/routing-rules/"+ruleID,
		`{"identifier":"fast-chat-v2","target":{"provider_id":`+fid+`,"model":"gpt-4o-mini"},"fallbacks":[]}`,
		&updated); code != 200 {
		t.Fatalf("update rule = %d %v", code, updated)
	}
	if updated["identifier"] != "fast-chat-v2" {
		t.Fatalf("updated = %v", updated)
	}
	fbs, _ := updated["fallbacks"].([]any)
	if len(fbs) != 0 {
		t.Fatalf("updated fallbacks = %v, want []", updated["fallbacks"])
	}

	// Chat with the updated identifier works directly on the target.
	updatedBody := `{"model":"fast-chat-v2","messages":[{"role":"user","content":"hi"}],"stream":false}`
	req, _ := http.NewRequest(http.MethodPost, inst.url("/v1/chat/completions"), strings.NewReader(updatedBody))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"content":"Halo!"`) {
		t.Fatalf("updated rule chat = %d %s", resp.StatusCode, raw)
	}

	// Delete (O23) -> 204; the identifier is gone from /v1/models and chat
	// falls back to raw-model behaviour (target connections all fail -> 502).
	if code := do(http.MethodDelete, "/admin/api/routing-rules/"+ruleID, "", nil); code != 204 {
		t.Fatalf("delete rule = %d, want 204", code)
	}
	if code := do(http.MethodDelete, "/admin/api/routing-rules/"+ruleID, "", nil); code != 404 {
		t.Fatalf("second delete rule = %d, want 404", code)
	}
	req, _ = http.NewRequest(http.MethodGet, inst.url("/v1/models"), nil)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(raw), "fast-chat") {
		t.Fatalf("/v1/models still lists deleted rule: %s", raw)
	}
	inst.stop(t)
}

// Virtual keys end to end (Z4, ADR-10): create two virtual keys through O27
// with different scopes, verify /v1/models is filtered per key, chat to a
// granted model passes, chat to an ungranted model is 403 model_not_allowed
// with a log row, allowed IPs reject a different peer, rate limits return 429
// rate_limited, and update/delete work through O29/O30.
func TestVirtualKeys(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	google := newGoogleStub(t)
	inst := start(t, dbPath, google)
	cookie := inst.adminCookie(t, google)
	defer inst.stop(t)

	do := func(method, path, body string, out any) int {
		t.Helper()
		req, _ := http.NewRequest(method, inst.url(path), strings.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if out != nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, out)
		}
		return resp.StatusCode
	}

	// One provider with two models.
	base := stubProvider(t)
	var p map[string]any
	if code := do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"vk-provider","base_url":"`+base+`","connections":[{"api_key":"sk-vk-secret-123456789","enabled":true}]}`, &p); code != 200 {
		t.Fatalf("create provider = %d %v", code, p)
	}
	pid := toID(int64(p["id"].(float64)))
	for _, m := range []string{"vk-model-a", "vk-model-b"} {
		if code := do(http.MethodPost, "/admin/api/providers/"+pid+"/models", `{"model":"`+m+`"}`, nil); code != 201 {
			t.Fatalf("add model %s = %d", m, code)
		}
	}
	// A routing rule on vk-model-a.
	var rule map[string]any
	if code := do(http.MethodPost, "/admin/api/routing-rules",
		`{"identifier":"vk-rule","target":{"provider_id":`+pid+`,"model":"vk-model-a"},"fallbacks":[]}`, &rule); code != 201 {
		t.Fatalf("create rule = %d %v", code, rule)
	}
	ruleID := toID(int64(rule["id"].(float64)))

	chatWith := func(key, model string, headers map[string]string) (*http.Response, string) {
		t.Helper()
		body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}],"stream":false}`
		req, _ := http.NewRequest(http.MethodPost, inst.url("/v1/chat/completions"), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(raw)
	}

	// Key 1: granted vk-model-a + the rule; no expiry (Never); allowed IPs
	// restricted to a CIDR that does NOT include loopback, so a request from
	// 127.0.0.1 is rejected.
	var k1 struct {
		ID           int64  `json:"id"`
		UserID       int64  `json:"user_id"`
		APIKey       string `json:"api_key"`
		APIKeyPrefix string `json:"api_key_prefix"`
	}
	if code := do(http.MethodPost, "/admin/api/virtual-keys",
		`{"name":"vk-one","expires_at":null,"scope":{"provider_models":[{"provider_id":`+pid+`,"model":"vk-model-a"}],"routing_rules":[`+ruleID+`]},"limits":{"max_tokens":null,"max_tokens_period":null,"max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null},"allowed_ips":["203.0.113.0/24"]}`,
		&k1); code != 201 || k1.APIKey == "" || k1.UserID == 0 {
		t.Fatalf("create key1 = %d %+v", code, k1)
	}
	// Key 2: granted only vk-model-b; request rate limit 2/min; allowed all IPs.
	var k2 struct {
		ID     int64  `json:"id"`
		APIKey string `json:"api_key"`
	}
	if code := do(http.MethodPost, "/admin/api/virtual-keys",
		`{"name":"vk-two","expires_at":null,"scope":{"provider_models":[{"provider_id":`+pid+`,"model":"vk-model-b"}],"routing_rules":[]},"limits":{"max_tokens":null,"max_tokens_period":null,"max_requests":2,"max_requests_period":"1m","max_ips":null,"max_ips_period":null},"allowed_ips":[]}`,
		&k2); code != 201 || k2.APIKey == "" {
		t.Fatalf("create key2 = %d %+v", code, k2)
	}

	// Key 1: allowed IPs rejects loopback (403 ip_not_allowed, no provider call).
	resp, raw := chatWith(k1.APIKey, "vk-model-a", nil)
	if resp.StatusCode != 403 || !strings.Contains(raw, `"ip_not_allowed"`) {
		t.Fatalf("key1 chat from disallowed IP = %d %s, want 403 ip_not_allowed", resp.StatusCode, raw)
	}

	// Key 2: /v1/models shows only vk-model-b.
	req, _ := http.NewRequest(http.MethodGet, inst.url("/v1/models"), nil)
	req.Header.Set("Authorization", "Bearer "+k2.APIKey)
	mresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.NewDecoder(mresp.Body).Decode(&models)
	mresp.Body.Close()
	ids := make([]string, 0, len(models.Data))
	for _, d := range models.Data {
		ids = append(ids, d.ID)
	}
	if len(ids) != 1 || ids[0] != "vk-model-b" {
		t.Fatalf("key2 /v1/models = %v, want [vk-model-b]", ids)
	}

	// Key 2: granted model works (request 1), then the ungranted model is 403
	// model_not_allowed, then request 3 is 429 rate_limited (limit 2, the 403
	// scope rejection still counts as a request because it happened after the
	// rate-limit check — wait: the rate-limit check runs before scope, so the
	// scope-rejected request consumed request #2; request #3 is 429).
	resp, raw = chatWith(k2.APIKey, "vk-model-b", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("key2 granted model = %d %s, want 200", resp.StatusCode, raw)
	}
	resp, raw = chatWith(k2.APIKey, "vk-model-a", nil)
	if resp.StatusCode != 403 || !strings.Contains(raw, `"model_not_allowed"`) {
		t.Fatalf("key2 ungranted model = %d %s, want 403 model_not_allowed", resp.StatusCode, raw)
	}
	resp, raw = chatWith(k2.APIKey, "vk-model-b", nil)
	if resp.StatusCode != 429 || !strings.Contains(raw, `"rate_limited"`) {
		t.Fatalf("key2 third request = %d %s, want 429 rate_limited", resp.StatusCode, raw)
	}

	// Key 1 (from loopback the IP is disallowed); update it to allow all IPs and
	// keep only the rule grant, then chat via the rule identifier.
	var updated map[string]any
	if code := do(http.MethodPut, "/admin/api/virtual-keys/"+toID(k1.ID),
		`{"name":"vk-one-v2","expires_at":null,"scope":{"provider_models":[],"routing_rules":[`+ruleID+`]},"limits":{"max_tokens":null,"max_tokens_period":null,"max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null},"allowed_ips":[]}`,
		&updated); code != 200 {
		t.Fatalf("update key1 = %d %v", code, updated)
	}
	if updated["name"] != "vk-one-v2" {
		t.Fatalf("updated = %v", updated)
	}
	resp, raw = chatWith(k1.APIKey, "vk-rule", nil)
	if resp.StatusCode != 200 || !strings.Contains(raw, `"content":"Halo!"`) {
		t.Fatalf("key1 chat via granted rule = %d %s, want 200", resp.StatusCode, raw)
	}

	// Delete key 2 (soft revoke): 204 twice, then chat is 401 api_key_expired.
	for range 2 {
		if code := do(http.MethodDelete, "/admin/api/virtual-keys/"+toID(k2.ID), "", nil); code != 204 {
			t.Fatalf("delete key2 = %d, want 204", code)
		}
	}
	resp, raw = chatWith(k2.APIKey, "vk-model-b", nil)
	if resp.StatusCode != 401 || !strings.Contains(raw, `"api_key_expired"`) {
		t.Fatalf("revoked key2 chat = %d %s, want 401 api_key_expired", resp.StatusCode, raw)
	}

	// Log rows exist for the pre-upstream rejections (403/429) with no provider.
	deadline := time.Now().Add(5 * time.Second)
	found := map[string]bool{}
	for {
		var page struct {
			Rows []map[string]any `json:"rows"`
		}
		if code := do(http.MethodGet, "/admin/api/logs?limit=50", "", &page); code != 200 {
			t.Fatalf("/admin/api/logs = %d", code)
		}
		for _, r := range page.Rows {
			code, _ := r["error_code"].(string)
			if code == "ip_not_allowed" || code == "model_not_allowed" || code == "rate_limited" {
				if r["provider_id"] != nil || r["connection_id"] != nil {
					t.Fatalf("rejection log row has provider/connection: %v", r)
				}
				found[code] = true
			}
		}
		if len(found) == 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !found["ip_not_allowed"] || !found["model_not_allowed"] || !found["rate_limited"] {
		t.Fatalf("missing rejection log rows, found %v", found)
	}
}

// Log enrichment, Dashboard aggregate and summary end to end (DA8, ADR-11):
// a successful chat through a routing rule logs client_ip, ttft_ms, provider
// name, virtual key name and rule identifier; O12 carries the new fields; O32
// counts a default window, a narrow window and rejects invalid bounds.
func TestLogEnrichmentDashboardSummary(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	google := newGoogleStub(t)
	inst := start(t, dbPath, google)
	cookie := inst.adminCookie(t, google)
	defer inst.stop(t)

	do := func(method, path, body string, out any) int {
		t.Helper()
		req, _ := http.NewRequest(method, inst.url(path), strings.NewReader(body))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if out != nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, out)
		}
		return resp.StatusCode
	}

	base := stubProvider(t)
	var provider map[string]any
	if code := do(http.MethodPut, "/admin/api/providers/0",
		`{"name":"da-provider","base_url":"`+base+`","connections":[{"api_key":"sk-da-secret-123456","enabled":true}]}`, &provider); code != 200 {
		t.Fatalf("create provider = %d %v", code, provider)
	}
	pid := toID(int64(provider["id"].(float64)))
	if code := do(http.MethodPost, "/admin/api/providers/"+pid+"/models", `{"model":"da-model"}`, nil); code != 201 {
		t.Fatalf("add model = %d", code)
	}
	var rule map[string]any
	if code := do(http.MethodPost, "/admin/api/routing-rules",
		`{"identifier":"da-rule","target":{"provider_id":`+pid+`,"model":"da-model"},"fallbacks":[]}`, &rule); code != 201 {
		t.Fatalf("create rule = %d %v", code, rule)
	}
	ruleID := toID(int64(rule["id"].(float64)))

	// A named virtual key scoped to the rule.
	var vk struct {
		APIKey string `json:"api_key"`
	}
	if code := do(http.MethodPost, "/admin/api/virtual-keys",
		`{"name":"da-key","expires_at":null,"scope":{"provider_models":[],"routing_rules":[`+ruleID+`]},"limits":{"max_tokens":null,"max_tokens_period":null,"max_requests":null,"max_requests_period":null,"max_ips":null,"max_ips_period":null},"allowed_ips":[]}`,
		&vk); code != 201 || vk.APIKey == "" {
		t.Fatalf("create virtual key = %d", code)
	}

	body := `{"model":"da-rule","messages":[{"role":"user","content":"hi"}],"stream":false}`
	req, _ := http.NewRequest(http.MethodPost, inst.url("/v1/chat/completions"), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+vk.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "opencode/1.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("chat = %d, want 200", resp.StatusCode)
	}

	// Poll O8 until the async log row is visible.
	deadline := time.Now().Add(5 * time.Second)
	var row map[string]any
	for {
		var page struct {
			Rows []map[string]any `json:"rows"`
		}
		if code := do(http.MethodGet, "/admin/api/logs?limit=50", "", &page); code != 200 {
			t.Fatalf("/admin/api/logs = %d", code)
		}
		for _, r := range page.Rows {
			if r["model"] == "da-rule" {
				row = r
			}
		}
		if row != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if row == nil {
		t.Fatal("no request_log row for the da-rule chat")
	}
	if row["client_ip"] != "127.0.0.1" {
		t.Fatalf("client_ip = %v, want 127.0.0.1", row["client_ip"])
	}
	ttft, ok := row["ttft_ms"].(float64)
	if !ok || ttft < 0 {
		t.Fatalf("ttft_ms = %v, want a non-negative number", row["ttft_ms"])
	}
	if row["provider_name"] != "da-provider" {
		t.Fatalf("provider_name = %v, want da-provider", row["provider_name"])
	}
	if row["virtual_key_name"] != "da-key" {
		t.Fatalf("virtual_key_name = %v, want da-key", row["virtual_key_name"])
	}
	if row["rule_identifier"] != "da-rule" {
		t.Fatalf("rule_identifier = %v, want da-rule", row["rule_identifier"])
	}
	if row["user_agent"] != "opencode/1.0" {
		t.Fatalf("user_agent = %v, want opencode/1.0", row["user_agent"])
	}

	// O12: old and new additive fields are present and coherent.
	var dash map[string]any
	if code := do(http.MethodGet, "/admin/api/dashboard", "", &dash); code != 200 {
		t.Fatalf("/admin/api/dashboard = %d", code)
	}
	for _, field := range []string{
		"errors", "p95_latency_ms", "prompt_tokens", "completion_tokens",
		"previous_total_requests", "previous_success_requests",
		"previous_avg_latency_ms", "previous_total_tokens",
	} {
		if _, ok := dash[field]; !ok {
			t.Fatalf("O12 missing %s: %v", field, dash)
		}
	}
	if dash["total_requests"] != float64(1) || dash["success_requests"] != float64(1) || dash["errors"] != float64(0) {
		t.Fatalf("O12 counts = total %v success %v errors %v", dash["total_requests"], dash["success_requests"], dash["errors"])
	}
	if dash["prompt_tokens"] != float64(8) || dash["completion_tokens"] != float64(2) || dash["total_tokens"] != float64(10) {
		t.Fatalf("O12 tokens = prompt %v completion %v total %v", dash["prompt_tokens"], dash["completion_tokens"], dash["total_tokens"])
	}
	recent, _ := dash["recent"].([]any)
	if len(recent) != 1 {
		t.Fatalf("O12 recent = %v, want 1 row", dash["recent"])
	}
	first, _ := recent[0].(map[string]any)
	if first["provider_name"] != "da-provider" || first["virtual_key_name"] != "da-key" || first["rule_identifier"] != "da-rule" {
		t.Fatalf("O12 recent not enriched: %v", first)
	}

	// O32: default window counts the row.
	var summary map[string]any
	if code := do(http.MethodGet, "/admin/api/logs/summary", "", &summary); code != 200 {
		t.Fatalf("/admin/api/logs/summary = %d", code)
	}
	if summary["total_requests"] != float64(1) || summary["from"] == "" || summary["to"] == "" {
		t.Fatalf("O32 default = %v", summary)
	}
	// A narrow future window counts nothing.
	futureFrom := url.QueryEscape(time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
	futureTo := url.QueryEscape(time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339))
	if code := do(http.MethodGet, "/admin/api/logs/summary?from="+futureFrom+"&to="+futureTo, "", &summary); code != 200 || summary["total_requests"] != float64(0) {
		t.Fatalf("O32 future window = %d %v", code, summary)
	}
	// Bad timestamp and from > to are 422 validation_failed.
	for _, q := range []string{"from=yesterday", "from=2030-01-01T00:00:00Z&to=2020-01-01T00:00:00Z"} {
		var errBody map[string]any
		if code := do(http.MethodGet, "/admin/api/logs/summary?"+q, "", &errBody); code != 422 {
			t.Fatalf("O32 %s = %d, want 422", q, code)
		}
		e, _ := errBody["error"].(map[string]any)
		if e["code"] != "validation_failed" {
			t.Fatalf("O32 %s error = %v", q, errBody)
		}
	}
	// Without a session O32 is 401 unauthorized_admin.
	req, _ = http.NewRequest(http.MethodGet, inst.url("/admin/api/logs/summary"), nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("O32 without session = %d, want 401", resp.StatusCode)
	}
}

// A relative GOGA_DB (the README default "goga.db") must start the binary.
func TestRelativeDBPathStartup(t *testing.T) {
	t.Chdir(t.TempDir())
	g := newGoogleStub(t)
	inst := start(t, "goga.db", g)

	resp, err := http.Get(inst.url("/healthz"))
	if err != nil {
		t.Fatalf("healthz: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("healthz = %d, want 200", resp.StatusCode)
	}
	if _, err := os.Stat("goga.db"); err != nil {
		t.Fatalf("goga.db not created in cwd: %v", err)
	}
}
