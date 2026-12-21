package console

// Minimal console UI: one HTML page plus a small JS fetch client. Everything
// is embedded in the binary (single-binary constraint). No framework, no
// build step. Secrets are shown only in the one-time issue response.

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

// UIPage serves the embedded console page at /admin and /admin/.
func (k *Console) UIPage() fiber.Handler { return k.ui().Page("index") }

// UIStatic serves the page's assets at /admin/static/<file>.
func (k *Console) UIStatic() fiber.Handler { return k.ui().Static() }

// Page serves the embedded index page for any of its known names.
func (u *UI) Page(name string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if name != "index" {
			return c.SendStatus(fiber.StatusNotFound)
		}
		b, err := staticFS.ReadFile("static/index.html")
		if err != nil {
			return c.SendStatus(fiber.StatusInternalServerError)
		}
		c.Set("Content-Type", "text/html; charset=utf-8")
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
	default:
		return http.DetectContentType([]byte(name))
	}
}
