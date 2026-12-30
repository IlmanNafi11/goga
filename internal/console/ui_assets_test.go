package console

// Console UI asset serving (#18, #31): hash-named build assets are immutable
// and gzip-encoded, non-hashed files revalidate, HEAD and Range work, and an
// unchanged ETag answers 304.

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// request sends one request to the static handler and returns the response.
func staticRequest(t *testing.T, app *fiber.App, method, path string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, b
}

func uiStaticApp(t *testing.T) *fiber.App {
	t.Helper()
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.UIPage())
	app.Get("/admin/static/*", k.UIStatic())
	return app
}

// firstHashedAsset returns a /admin/static/assets/... URL with its raw body.
func firstHashedAsset(t *testing.T, app *fiber.App) (string, []byte) {
	t.Helper()
	_, body, _ := get(t, app, "/admin/")
	for _, a := range assetPaths(t, body) {
		if strings.Contains(a, "/assets/") && (strings.HasSuffix(a, ".js") || strings.HasSuffix(a, ".css")) {
			code, raw, _ := get(t, app, a)
			if code == 200 {
				return a, []byte(raw)
			}
		}
	}
	t.Fatal("no hashed JS/CSS asset referenced by index.html")
	return "", nil
}

func TestUIStaticHashedAssetsImmutableAndGzip(t *testing.T) {
	app := uiStaticApp(t)
	asset, raw := firstHashedAsset(t, app)

	resp, body := staticRequest(t, app, http.MethodGet, asset, map[string]string{"Accept-Encoding": "gzip"})
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q, want immutable year cache", got)
	}
	if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if got := resp.Header.Get("Vary"); got != "Accept-Encoding" {
		t.Errorf("Vary = %q, want Accept-Encoding", got)
	}
	if resp.Header.Get("ETag") == "" {
		t.Error("missing ETag")
	}
	zr, err := gzip.NewReader(strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("body is not gzip: %v", err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != string(raw) {
		t.Fatal("gunzipped body differs from the raw asset")
	}
	if len(body) >= len(raw) {
		t.Fatalf("gzip body %d bytes is not smaller than raw %d", len(body), len(raw))
	}
}

func TestUIStaticNoGzipWithoutAcceptEncoding(t *testing.T) {
	app := uiStaticApp(t)
	asset, raw := firstHashedAsset(t, app)
	resp, body := staticRequest(t, app, http.MethodGet, asset, nil)
	if resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding = %q without Accept-Encoding", resp.Header.Get("Content-Encoding"))
	}
	if string(body) != string(raw) {
		t.Fatal("identity body differs from the raw asset")
	}
}

func TestUIStaticETagRevalidation(t *testing.T) {
	app := uiStaticApp(t)
	asset, _ := firstHashedAsset(t, app)
	resp, _ := staticRequest(t, app, http.MethodGet, asset, nil)
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("no ETag on asset")
	}
	resp, body := staticRequest(t, app, http.MethodGet, asset, map[string]string{"If-None-Match": etag})
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("status = %d with matching If-None-Match, want 304", resp.StatusCode)
	}
	if len(body) != 0 {
		t.Fatalf("304 carried a body of %d bytes", len(body))
	}
}

func TestUIStaticHead(t *testing.T) {
	app := uiStaticApp(t)
	asset, raw := firstHashedAsset(t, app)
	resp, body := staticRequest(t, app, http.MethodHead, asset, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("HEAD status = %d, want 200", resp.StatusCode)
	}
	if len(body) != 0 {
		t.Fatalf("HEAD returned a body of %d bytes", len(body))
	}
	if got := resp.Header.Get("Content-Length"); got != strconvItoa(len(raw)) {
		t.Errorf("Content-Length = %q, want %d", got, len(raw))
	}
	if resp.Header.Get("ETag") == "" || resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Error("HEAD missing ETag/Accept-Ranges")
	}
}

func TestUIStaticRange(t *testing.T) {
	app := uiStaticApp(t)
	asset, raw := firstHashedAsset(t, app)
	resp, body := staticRequest(t, app, http.MethodGet, asset, map[string]string{"Range": "bytes=0-99"})
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", resp.StatusCode)
	}
	if len(body) != 100 || string(body) != string(raw[:100]) {
		t.Fatalf("range body = %d bytes, want first 100 of the asset", len(body))
	}
	if got, want := resp.Header.Get("Content-Range"), "bytes 0-99/"+strconvItoa(len(raw)); got != want {
		t.Errorf("Content-Range = %q, want %q", got, want)
	}
	// A range past the end is unsatisfiable.
	resp, _ = staticRequest(t, app, http.MethodGet, asset, map[string]string{"Range": "bytes=999999999-"})
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("out-of-range status = %d, want 416", resp.StatusCode)
	}
}

// The page itself is not hashed: it revalidates instead of caching for a year.
func TestUIPageNoCache(t *testing.T) {
	k := mounted(t)
	app := fiber.New()
	app.Get("/admin/", k.UIPage())
	resp, _ := staticRequest(t, app, http.MethodGet, "/admin/", nil)
	if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("page Cache-Control = %q, want no-cache", got)
	}
	if resp.Header.Get("ETag") == "" {
		t.Error("page missing ETag")
	}
}
