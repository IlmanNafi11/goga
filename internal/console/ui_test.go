package console

// UI tests (U10): the pages are served by the same console and must never
// pre-fill or re-render a full secret.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// mounted returns a Console over a fresh env, for page/asset handlers.
func mounted(t *testing.T) *Console {
	t.Helper()
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Session: e.sess, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func get(t *testing.T, app *fiber.App, path string) (int, string, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestUIPageServed(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.ui().Page("index"))
	code, body, ct := get(t, app, "/admin/")
	if code != 200 || !strings.Contains(ct.Get("Content-Type"), "text/html") {
		t.Fatalf("= %d %s", code, ct.Get("Content-Type"))
	}
	// The page must be the shell: Google sign-in, sidebar menus, data tables,
	// dialogs, the publish-once warning, and no secret pre-filled anywhere.
	for _, want := range []string{
		"sidebar",    // responsive sidebar
		"user-table", // data table per menu
		"provider-table",
		"log-table",
		"dlg-user", // create dialogs
		"dlg-provider",
		"user-detail",          // per-user key issuing page
		"sekali",               // publish-once warning
		"expires_at",           // issue form field
		"Continue with Google", // Google sign-in entry
		"app.js",               // client script
	} {
		if !strings.Contains(strings.ToLower(body), strings.ToLower(want)) {
			t.Errorf("page missing %q", want)
		}
	}
	// ADR-6: the removed user field must not come back in any form.
	if strings.Contains(strings.ToLower(body), "auth0_sub") {
		t.Error("page still contains auth0_sub (ADR-6: users carry no IdP identity)")
	}
	if strings.Contains(body, "sk-or-") || strings.Contains(body, "sk-goga-") {
		t.Error("page contains what looks like a full key")
	}
	// ADR-7: Google is the only sign-in; no password form or login route.
	for _, bad := range []string{"dlg-password", "password-form", "name=\"password\"", "auth/login", "auth/password"} {
		if strings.Contains(body, bad) {
			t.Errorf("page still contains %q (ADR-7: Google sign-in only)", bad)
		}
	}
}

// The UI references no apikey/token prompt: console access is login-based.
func TestUINoTokenPrompt(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.ui().Page("index"))
	_, body, _ := get(t, app, "/admin/")
	for _, bad := range []string{"Bearer token", "apikey Goga", "goga_admin_token"} {
		if strings.Contains(body, bad) {
			t.Errorf("page still references %q (ADR-6: no key/token console login)", bad)
		}
	}
}

// ADR-7: the client script has no password login or password gate left.
func TestUIScriptGoogleOnly(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/static/*", k.ui().Static())
	_, js, _ := get(t, app, "/admin/static/app.js")
	for _, bad := range []string{"auth/login", "auth/password", "password_required", "must_change_password"} {
		if strings.Contains(js, bad) {
			t.Errorf("app.js still contains %q (ADR-7: Google sign-in only)", bad)
		}
	}
}

// The UI toggles views with the hidden attribute. Author display rules
// (#login-view grid, #app-view grid, form/label flex) otherwise override the
// UA [hidden] { display: none } rule, so the stylesheet must neutralize it
// explicitly or both the login form and console shell stay rendered.
func TestUIHiddenAttributeNeutralized(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/static/*", k.ui().Static())
	code, body, _ := get(t, app, "/admin/static/style.css")
	if code != 200 {
		t.Fatalf("style.css = %d", code)
	}
	if !regexp.MustCompile(`\[\s*hidden\s*\][^{]*\{[^}]*display\s*:\s*none`).MatchString(body) {
		t.Fatal("style.css does not neutralize the hidden attribute; author display rules keep hidden views rendered")
	}
}

// Static assets are embedded and served under /admin/static/.
func TestUIStaticServed(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/static/*", k.ui().Static())
	for _, name := range []string{"app.js", "style.css"} {
		code, body, _ := get(t, app, "/admin/static/"+name)
		if code != 200 || len(body) == 0 {
			t.Fatalf("%s = %d (%d bytes)", name, code, len(body))
		}
	}
}

// Unknown asset is 404, never a directory listing.
func TestUIStaticNotFound(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/static/*", k.ui().Static())
	code, _, _ := get(t, app, "/admin/static/../console.go")
	if code != 404 {
		t.Fatalf("path traversal = %d, want 404", code)
	}
}
