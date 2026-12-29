package console

// UI tests (W7): the console is a React + Vite + Tailwind v4 + shadcn/ui build
// embedded in the binary. The page must carry the design tokens and the five
// fixed destinations, the sign-in screen is Google-only, and assets must never
// expose secrets or allow path traversal.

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

// assetPaths returns the /admin/static/... URLs the built index.html references.
func assetPaths(t *testing.T, html string) []string {
	t.Helper()
	re := regexp.MustCompile(`/admin/static/[^"']+`)
	found := re.FindAllString(html, -1)
	if len(found) == 0 {
		t.Fatal("built index.html references no /admin/static/ assets")
	}
	return found
}

func TestUIPageServed(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.UIPage())
	app.Get("/admin/static/*", k.UIStatic())
	code, body, ct := get(t, app, "/admin/")
	if code != 200 || !strings.Contains(ct.Get("Content-Type"), "text/html") {
		t.Fatalf("= %d %s", code, ct.Get("Content-Type"))
	}
	// The built page loads a JS module and a stylesheet from /admin/static/.
	if !strings.Contains(body, `id="root"`) {
		t.Error("page missing #root mount point")
	}
	assets := assetPaths(t, body)
	var hasJS, hasCSS bool
	var js, css string
	for _, a := range assets {
		c, b, h := get(t, app, a)
		if c != 200 {
			t.Errorf("asset %s = %d", a, c)
			continue
		}
		if strings.Contains(h.Get("Content-Type"), "javascript") {
			hasJS = true
			js = b
		}
		if strings.Contains(h.Get("Content-Type"), "text/css") {
			hasCSS = true
			css = b
		}
	}
	if !hasJS || !hasCSS {
		t.Fatalf("built page must reference js and css assets (js=%v css=%v, assets=%v)", hasJS, hasCSS, assets)
	}

	// Design tokens are emitted as CSS custom properties (light + dark).
	for _, tok := range []string{"--color-primary", "--color-background", "--color-foreground", "--color-muted-foreground", "--color-sidebar"} {
		if !strings.Contains(css, tok) {
			t.Errorf("built CSS missing token %s", tok)
		}
	}
	if !strings.Contains(css, ".dark") {
		t.Error("built CSS missing dark theme block")
	}

	// Five fixed destinations, the Google-only sign-in shell and the Dashboard
	// stat cards are in the bundle.
	for _, want := range []string{
		"Dashboard", "Providers", "Routing rules", "Virtual keys", "Logs",
		"AI GATEWAY", "WORKSPACE", "Rules", "Keys",
		"Sign in to Goga", "Continue with Google", "/admin/api/auth/google",
		"Total requests", "Success rate", "Avg latency", "Total tokens", "Recent requests",
		"Add new provider", "Refresh models", "Add model", "Probe",
		"Fetching…", "Fetched ", "Removed ", "Models already up to date.",
		"Could not fetch models from the provider.", "/models/refresh",
		"Weight must be a whole number from 1 to 100.",
		"Probe passed — ", "Probe failed — ", "Waiting for the first token (max 30 s)",
		"Delete key ", "Delete model ",
		"Status", "Time range", "Reset filters", "Request details",
		"No routing rules yet.", "Create rule", "Create virtual key",
		"Store this key now. It will not be shown again.", "Allowed IPs",
		// Virtual keys list/cards (Z6, ADR-10 / O26-O30)
		"No virtual keys yet.", "Create a key to let a client call your providers and rules.",
		"Could not load virtual keys.",
		"each key sees only the models and rules in its scope",
		"Delete virtual key ", "Clients using this key stop working immediately. This cannot be undone.",
		"Virtual key deleted", "Virtual key saved", "Virtual key created",
		// Virtual key create/edit dialog (Z7, ADR-10 / O27/O29)
		"Edit virtual key", "The key only sees the providers, models and rules you choose",
		"A label you will recognise, e.g. Claude Code — laptop.",
		"Expired keys are rejected by the gateway but stay listed.",
		"Unselected items are hidden from /models",
		"No providers yet. Add a provider before creating a key.",
		"Select all models", "Routing rules", " selected",
		"RATE LIMITS", "0 or empty means unlimited",
		"Maximum tokens", "Maximum requests", "Maximum IPs", "Reset period",
		"Every minute", "Every 5 minutes", "Every 15 minutes", "Every 30 minutes",
		"Hourly", "Every 6 hours", "Daily", "Weekly", "Monthly",
		"One IP address or CIDR range per line. Empty allows every IP.",
		"is not a valid IP or CIDR range.",
		"Name is required.", "Choose at least one model or routing rule.",
		"Expiry date must be today or later.",
		"must be a whole number.",
		"Virtual key created",
		"Allowed: ", "Rate limits apply as configured.",
		"Revoked keys cannot be changed.", "Done", "Create key",
		// Routing rules list (Y6, ADR-9 / O19-O24)
		"Rule identifier", "Target", "Fallbacks", "Created at", "Update",
		"Probe rule ", "Open actions for ", "Could not load routing rules.",
		"clients call the rule identifier instead of a model id",
		"Delete rule ", "will get a \"model not found\" error until they",
		"Probing rule ", "Probe passed via fallback — ",
		// Dashboard & Logs Straye parity (DA6/DA7, ADR-11)
		"Last 24 hours · updated", "View all logs", "Newest first · 10 per page",
		"No data for yesterday", "vs yesterday", "View logs",
		"Could not refresh. Check the connection and retry.",
		"All statuses", "No requests in this time range.", "No requests yet.",
		"Could not load logs.", "Choose a start date on or before the end date.",
		"Copy request id", "Copied", "TTFT ", "Close request detail", "Apply",
		// Routing rule create/edit dialog (Y7, ADR-9 / O20/O22/O18)
		"Routing target", "Add fallback",
		"No fallbacks. The target is the only model tried.",
		"Rule identifier must be unique.",
		"Use lowercase letters, digits, hyphens and dots (max 48).",
		"Remove fallback ", "Reorder fallback ",
		"This fallback repeats an earlier target.",
		"Tried top to bottom · drag to reorder",
		"moved to position ",
		" of ",
		"Select a provider for the target.",
		"Select a model for the target.",
		"Select a model for fallback ",
		"Clear target",
		"This provider has no models. Add models to the provider first.",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("built JS missing %q", want)
		}
	}
	// ADR-7: no password login or password gate left in the bundle.
	for _, bad := range []string{"auth/login", "auth/password", "password_required", "must_change_password"} {
		if strings.Contains(js, bad) {
			t.Errorf("built JS still contains %q (ADR-7: Google sign-in only)", bad)
		}
	}
	// No secret material is baked into the bundle.
	if strings.Contains(js, "sk-goga-") || strings.Contains(js, "sk-or-") {
		t.Error("built JS contains what looks like a full key")
	}
	if strings.Contains(strings.ToLower(body+js), "auth0_sub") {
		t.Error("page/bundle contains auth0_sub (ADR-6: users carry no IdP identity)")
	}
}

// Static assets are embedded and served under /admin/static/.
func TestUIStaticServed(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.UIPage())
	app.Get("/admin/static/*", k.UIStatic())
	_, body, _ := get(t, app, "/admin/")
	for _, a := range assetPaths(t, body) {
		code, b, _ := get(t, app, a)
		if code != 200 || len(b) == 0 {
			t.Fatalf("%s = %d (%d bytes)", a, code, len(b))
		}
	}
}

// Unknown asset is 404, never a directory listing or traversal.
func TestUIStaticNotFound(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/static/*", k.UIStatic())
	for _, p := range []string{"/admin/static/../console.go", "/admin/static/", "/admin/static/nope.js"} {
		code, _, _ := get(t, app, p)
		if code != 404 {
			t.Fatalf("%s = %d, want 404", p, code)
		}
	}
}

// The built page must never reference a removed password form or secret
// prompt; Google sign-in is the only auth entry.
func TestUINoTokenPrompt(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.UIPage())
	app.Get("/admin/static/*", k.UIStatic())
	_, body, _ := get(t, app, "/admin/")
	all := body
	for _, a := range assetPaths(t, body) {
		_, b, _ := get(t, app, a)
		all += b
	}
	for _, bad := range []string{"Bearer token", "apikey Goga", "goga_admin_token", "name=\"password\"", "dlg-password"} {
		if strings.Contains(all, bad) {
			t.Errorf("page/bundle still references %q (ADR-6/ADR-7: no key/token/password console login)", bad)
		}
	}
}

// The stylesheet must neutralize the [hidden] attribute so author display
// rules never keep a hidden view rendered (regression guard kept from v2).
func TestUIHiddenAttributeNeutralized(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.UIPage())
	app.Get("/admin/static/*", k.UIStatic())
	_, body, _ := get(t, app, "/admin/")
	var allCSS string
	for _, a := range assetPaths(t, body) {
		_, b, h := get(t, app, a)
		if strings.Contains(h.Get("Content-Type"), "text/css") {
			allCSS += b
		}
	}
	if !regexp.MustCompile(`\[\s*hidden\s*\][^{]*\{[^}]*display\s*:\s*none`).MatchString(allCSS) {
		t.Fatal("built CSS does not neutralize the hidden attribute")
	}
}

// The Providers screen (X5/X6) ships the key weight, model dialogs and probe
// affordances in the built bundle: no mock "coming from backend" model rows
// remain for models or weights.
func TestUIProvidersCapabilities(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.UIPage())
	app.Get("/admin/static/*", k.UIStatic())
	_, body, _ := get(t, app, "/admin/")
	var js string
	for _, a := range assetPaths(t, body) {
		_, b, h := get(t, app, a)
		if strings.Contains(h.Get("Content-Type"), "javascript") {
			js = b
		}
	}
	for _, want := range []string{
		"Add provider", "Edit provider", "Add key", "Edit key", "Save key",
		"Update model", "Add model", "Delete provider", "Delete key", "Delete model",
		"Weight", "Probe", "Context", "Cache read", "Cache write",
		"/probe", "/models",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("built JS missing Providers capability %q", want)
		}
	}
	for _, gone := range []string{
		"Editing a key's secret is not supported by the API yet.",
		"Adding models is not available yet.",
		"Probe is available once the model table exists.",
		"The backend has no model table yet",
		// Routing rules placeholder shell is gone now that O19-O24 are live.
		"Routing rules are coming from the backend.",
		"The backend has no routing-rule endpoint yet.",
		// Virtual keys placeholder shell is gone now that O26-O30 are live.
		"Scope, rate limits and allowed IPs are coming from the backend",
		"Scope and rate limits · coming from backend",
	} {
		if strings.Contains(js, gone) {
			t.Errorf("built JS still contains old mock text %q", gone)
		}
	}
}
