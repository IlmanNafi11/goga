package console

// Console UI: the React + Vite + Tailwind v4 + shadcn/ui build output in
// internal/console/ui/static, embedded in the binary (single-binary
// constraint). Source lives in internal/console/ui/src; build with
// `cd internal/console/ui && bun run build`. Secrets are shown only in the
// one-time issue response.

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
)

//go:embed static
var staticFS embed.FS

// UIPage serves the embedded console page at /admin and /admin/ (and, via
// the catch-all route in cmd, deep links like /admin/providers).
func (k *Console) UIPage() fiber.Handler { return uiPage() }

// UIStatic serves the page's assets at /admin/static/<file>.
func (k *Console) UIStatic() fiber.Handler { return uiStatic() }

// staticAsset is one embedded file, read once and gzip-compressed once at
// first use (the FS is read-only). Body holds the raw bytes; gz holds the
// gzip encoding when the type is compressible.
type staticAsset struct {
	body []byte
	gz   []byte
	etag string
}

var (
	assetMu    sync.RWMutex
	assetCache = map[string]*staticAsset{}
)

// compressibleTypes are served gzip-encoded when the client accepts it. Fonts
// (woff2) are already compressed; HTML is small and must stay revalidated.
func compressibleType(contentType string) bool {
	return strings.HasPrefix(contentType, "text/javascript") ||
		strings.HasPrefix(contentType, "text/css") ||
		strings.HasPrefix(contentType, "image/svg+xml")
}

func loadAsset(name string) (*staticAsset, bool) {
	assetMu.RLock()
	a, ok := assetCache[name]
	assetMu.RUnlock()
	if ok {
		return a, true
	}
	raw, err := staticFS.ReadFile(name)
	if err != nil {
		return nil, false
	}
	a = &staticAsset{body: raw, etag: `"` + hashHex(raw)[:16] + `"`}
	if compressibleType(contentTypeFor(name)) {
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err == nil {
			if _, err = zw.Write(raw); err == nil {
				err = zw.Close()
			}
		}
		if err == nil {
			a.gz = buf.Bytes()
		}
	}
	assetMu.Lock()
	assetCache[name] = a
	assetMu.Unlock()
	return a, true
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	const hexdigits = "0123456789abcdef"
	out := make([]byte, len(sum)*2)
	for i, v := range sum {
		out[i*2] = hexdigits[v>>4]
		out[i*2+1] = hexdigits[v&0x0f]
	}
	return string(out)
}

// uiPage serves the embedded index page. The catch-all route also serves SPA
// deep links (/admin/providers); a path whose last segment looks like a file
// (e.g. a normalized traversal to /admin/console.go) is 404, never the page.
func uiPage() fiber.Handler {
	return func(c fiber.Ctx) error {
		p := c.Path()
		if !strings.HasPrefix(p, "/admin/static/") {
			if last := path.Base(p); strings.Contains(last, ".") {
				return c.SendStatus(fiber.StatusNotFound)
			}
		}
		a, ok := loadAsset("static/index.html")
		if !ok {
			return c.SendStatus(fiber.StatusInternalServerError)
		}
		c.Set("Content-Type", "text/html; charset=utf-8")
		// The page is not hashed, so it must revalidate: a deploy changes it.
		c.Set("Cache-Control", "no-cache")
		c.Set("ETag", a.etag)
		if matchEtag(c.Get(fiber.HeaderIfNoneMatch), a.etag) {
			return c.SendStatus(fiber.StatusNotModified)
		}
		return c.Send(a.body)
	}
}

// uiStatic serves /admin/static/<file> from the embedded FS, refusing any path
// that escapes static/ (no directory listing, no traversal). Hash-named build
// assets (assets/index-<hash>.js) are immutable: cached for a year. Other
// files revalidate with their ETag. Responses carry ETag, HEAD (headers only),
// Range (206/416) and gzip for text types when the client accepts it.
func uiStatic() fiber.Handler {
	return func(c fiber.Ctx) error {
		rel := strings.TrimPrefix(c.Path(), "/admin/static/")
		clean := path.Clean("/" + rel)
		if clean == "/" || strings.Contains(clean, "..") || !fs.ValidPath(strings.TrimPrefix(clean, "/")) {
			return c.SendStatus(fiber.StatusNotFound)
		}
		a, ok := loadAsset("static" + clean)
		if !ok {
			return c.SendStatus(fiber.StatusNotFound)
		}
		ct := contentTypeFor(clean)
		c.Set("Content-Type", ct)
		c.Set("ETag", a.etag)
		c.Set("Vary", "Accept-Encoding")
		if isHashedAsset(clean) {
			c.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			c.Set("Cache-Control", "no-cache")
		}
		if matchEtag(c.Get(fiber.HeaderIfNoneMatch), a.etag) {
			return c.SendStatus(fiber.StatusNotModified)
		}

		// Range applies to the identity encoding, so a range request is served
		// uncompressed (Vary: Accept-Encoding keeps caches correct).
		rng := c.Get(fiber.HeaderRange)
		useGzip := a.gz != nil && rng == "" && acceptsGzip(c.Get(fiber.HeaderAcceptEncoding))
		body := a.body
		if useGzip {
			c.Set("Content-Encoding", "gzip")
			body = a.gz
		}
		c.Set("Accept-Ranges", "bytes")

		if c.Method() == fiber.MethodHead {
			c.Set("Content-Length", strconv.Itoa(len(body)))
			c.Status(fiber.StatusOK)
			return nil // headers only; fasthttp writes no body for HEAD
		}
		if rng != "" {
			start, end, ok := parseByteRange(rng, len(body))
			if !ok {
				c.Set("Content-Range", "bytes */"+strconv.Itoa(len(body)))
				return c.SendStatus(fiber.StatusRequestedRangeNotSatisfiable)
			}
			c.Status(fiber.StatusPartialContent)
			c.Set("Content-Range", "bytes "+strconv.Itoa(start)+"-"+strconv.Itoa(end)+"/"+strconv.Itoa(len(body)))
			return c.Send(body[start : end+1])
		}
		return c.Send(body)
	}
}

// isHashedAsset reports whether a path is a Vite build asset. Everything the
// build emits under assets/ carries a content hash in its name (index-DQ7FM-OZ.js,
// geist-latin-wght-normal-BQdwXu15.woff2), so its bytes never change for a given
// URL and it can be cached for a year. Other paths (index.html, favicons) are
// not hashed and must revalidate.
func isHashedAsset(clean string) bool {
	return strings.HasPrefix(clean, "/assets/")
}

func matchEtag(header, etag string) bool {
	if header == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		tag := strings.TrimSpace(part)
		tag = strings.TrimPrefix(tag, "W/")
		if tag == "*" || tag == etag {
			return true
		}
	}
	return false
}

func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		name := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if strings.EqualFold(name, "gzip") {
			return true
		}
	}
	return false
}

// parseByteRange parses one "bytes=start-end" range (no multi-range) against
// a body of n bytes. ok=false means unsatisfiable (416).
func parseByteRange(header string, n int) (start, end int, ok bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	if !found || n == 0 {
		return 0, 0, false
	}
	lo, hi, hasHi := strings.Cut(spec, "-")
	start, err := strconv.Atoi(lo)
	if err != nil || start < 0 || start >= n {
		return 0, 0, false
	}
	end = n - 1
	if hasHi && hi != "" {
		end, err = strconv.Atoi(hi)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= n {
			end = n - 1
		}
	}
	return start, end, true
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
