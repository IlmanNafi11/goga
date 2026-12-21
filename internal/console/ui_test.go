package console

// UI tests (U10): the pages are served by the same console and must never
// pre-fill or re-render a full secret.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// mounted returns a Console over a fresh env, for page/asset handlers.
func mounted(t *testing.T) *Console {
	t.Helper()
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Session: e.sess})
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
	// The page must have the publish-once warning and the provider form
	// without any secret field pre-filled.
	for _, want := range []string{
		"sekali",     // publish-once warning
		"api_key",    // provider form field
		"expires_at", // issue form field
		"log-table",  // log viewer
		"app.js",     // client script
	} {
		if !strings.Contains(strings.ToLower(body), strings.ToLower(want)) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "sk-or-") || strings.Contains(body, "sk-goga-") {
		t.Error("page contains what looks like a full key")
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
