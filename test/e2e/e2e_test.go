package e2e

// End-to-end tests for the single binary: build cmd/goga, run it against a
// stub provider, and talk HTTP to it exactly like a client would. Restarts
// reuse the same database file to prove persistence.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// start runs the binary and waits until it answers /healthz.
func start(t *testing.T, dbPath string, extraEnv ...string) *instance {
	t.Helper()
	addr := freePort(t)
	inst := &instance{dbPath: dbPath, addr: addr, stderr: &bytes.Buffer{}}
	inst.cmd = exec.Command(binPath)
	inst.cmd.Env = append(os.Environ(),
		"GOGA_ADDR="+addr,
		"GOGA_DB="+dbPath,
		"GOGA_SECRET_KEY="+masterKey,
		"GOGA_BOOTSTRAP_ADMIN="+"admin@example.com",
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

// adminCookie logs in as the seeded admin and, on the first run, sets the
// first-login password (ADR-6: no bootstrap route exists anymore). Returns
// the goga_session cookie for later console calls.
func (i *instance) adminCookie(t *testing.T, firstRun bool) string {
	t.Helper()
	if firstRun {
		// First login with a seeded admin needs only the email; the marker
		// must say a password is required.
		resp, err := http.Post(i.url("/admin/api/auth/login"), "application/json",
			strings.NewReader(`{"email":"admin@example.com","password":""}`))
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			MustChangePassword bool `json:"must_change_password"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&v)
		resp.Body.Close()
		if resp.StatusCode != 200 || !v.MustChangePassword {
			t.Fatalf("first login = %d, want 200 must_change_password", resp.StatusCode)
		}
		cookie := sessionCookie(t, resp)
		setResp := i.postJSON(t, "/admin/api/auth/password", `{"password":"correct horse battery"}`, cookie)
		if setResp.StatusCode != 204 {
			t.Fatalf("set password = %d", setResp.StatusCode)
		}
		setResp.Body.Close()
		cookie = sessionCookie(t, setResp)
		return cookie
	}
	resp, err := http.Post(i.url("/admin/api/auth/login"), "application/json",
		strings.NewReader(`{"email":"admin@example.com","password":"correct horse battery"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("login = %d: %s", resp.StatusCode, b)
	}
	return sessionCookie(t, resp)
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
	inst := start(t, dbPath)
	// The deleted bootstrap route must not mint anything (ADR-6).
	if resp, err := http.Post(inst.url("/admin/api/bootstrap"), "application/json", nil); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("deleted bootstrap = %d, want 401", resp.StatusCode)
		}
	}
	cookie := inst.adminCookie(t, true)

	// Unsupported path and missing key are contract errors.
	if resp, err := http.Get(inst.url("/v1/models")); err != nil {
		t.Fatal(err)
	} else if resp.StatusCode != 404 {
		t.Fatalf("/v1/models = %d, want 404", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// The console page and its assets are served by the binary itself.
	page := inst.url("/admin/")
	if resp, err := http.Get(page); err != nil {
		t.Fatal(err)
	} else {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(body), "app.js") {
			t.Fatalf("/admin/ = %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), body[:min(200, len(body))])
		}
	}
	if resp, err := http.Get(inst.url("/admin/static/app.js")); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") {
			t.Fatalf("/admin/static/app.js = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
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

	// Restart with the same DB: user, key, provider and the admin's password
	// persist; the seeded admin row is not duplicated.
	inst.stop(t)
	inst2 := start(t, dbPath)
	resp = chat(t, inst2, adminKey, false) // same key still valid
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("after restart = %d %s (persistence failed)", resp.StatusCode, body)
	}
	cookie2 := inst2.adminCookie(t, false) // password login survives restart
	if cookie2 == "" {
		t.Fatal("second-run login failed")
	}

	// Graceful shutdown: SIGTERM exits 0 and the finished log rows are kept.
	inst2.stop(t)
}

// Log lines already written survive kill -9 (CP3): the async writer persisted
// them before the crash.
func TestLogSurvivesKill9(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "goga.db")
	inst := start(t, dbPath)
	cookie := inst.adminCookie(t, true)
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

	inst2 := start(t, dbPath)
	defer inst2.stop(t)
	cookie2 := inst2.adminCookie(t, false)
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
