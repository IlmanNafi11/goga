package console

// Console UI: the React + Vite + Tailwind v4 + shadcn/ui build output in
// internal/console/ui/static, embedded in the binary (single-binary
// constraint). Source lives in internal/console/ui/src; build with
// `cd internal/console/ui && bun run build`. Secrets are shown only in the
// one-time issue response.

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gofiber/fiber/v3"
)

//go:embed static
var staticFS embed.FS

// UI serves the console page and its assets.
type UI struct{}

func (k *Console) ui() *UI { return &UI{} }

// UIPage serves the embedded console page at /admin and /admin/ (and, via
// the catch-all route in cmd, deep links like /admin/providers).
func (k *Console) UIPage() fiber.Handler { return k.ui().Page() }

// UIStatic serves the page's assets at /admin/static/<file>.
func (k *Console) UIStatic() fiber.Handler { return k.ui().Static() }

// Page serves the embedded index page. The catch-all route also serves SPA
// deep links (/admin/providers); a path whose last segment looks like a file
// (e.g. a normalized traversal to /admin/console.go) is 404, never the page.
func (u *UI) Page() fiber.Handler {
	return func(c fiber.Ctx) error {
		p := c.Path()
		if !strings.HasPrefix(p, "/admin/static/") {
			if last := path.Base(p); strings.Contains(last, ".") {
				return c.SendStatus(fiber.StatusNotFound)
			}
		}
		b, err := staticFS.ReadFile("static/index.html")
		if err != nil {
			return c.SendStatus(fiber.StatusInternalServerError)
		}
		c.Set("Content-Type", "text/html; charset=utf-8")
		c.Set("Cache-Control", "no-cache")
		return c.Send(b)
	}
}

// Static serves /admin/static/<file> from the embedded FS, refusing any path
// that escapes static/ (no directory listing, no traversal).
func (u *UI) Static() fiber.Handler {
	return func(c fiber.Ctx) error {
		rel := strings.TrimPrefix(c.Path(), "/admin/static/")
		clean := path.Clean("/" + rel)
		if clean == "/" || strings.Contains(clean, "..") || !fs.ValidPath(strings.TrimPrefix(clean, "/")) {
			return c.SendStatus(fiber.StatusNotFound)
		}
		b, err := staticFS.ReadFile("static" + clean)
		if err != nil {
			return c.SendStatus(fiber.StatusNotFound)
		}
		c.Set("Content-Type", contentTypeFor(clean))
		c.Set("Cache-Control", "no-cache")
		return c.Send(b)
	}
}

func contentTypeFor(name string) string {
	switch {
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".woff2"):
		return "font/woff2"
	default:
		return http.DetectContentType([]byte(name))
	}
}
