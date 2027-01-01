// Package console is the Admin Console boundary: the /admin/api sub-router
// over Access, Provider Registry and Usage Log, protected by an admin session.
// Source of truth: docs/architecture/contracts.md O5-O8, O9-O10 (ADR-7).
// It may import the three core boundaries, openaiapi and fiber; never platform.
package console

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/internal/usagelog"
	"goga/pkg/openaiapi"
)

// Session authenticates an admin request and returns the admin identity, or
// an error (ErrUnauthorizedAdmin / ErrForbiddenAdmin) which the caller
// renders.
type Session interface {
	// Authenticate returns the admin subject for the request, or an error
	// which the caller renders.
	Authenticate(c fiber.Ctx) (Admin, error)
}

// Admin is the authenticated console operator (ADR-7: Google sign-in only).
type Admin struct {
	Subject string // Google sub once bound, "local" for stubs
	Email   string
	ID      int64
}

var (
	ErrUnauthorizedAdmin = errors.New("console: no admin session")
	ErrForbiddenAdmin    = errors.New("console: admin not allowed")
)

// Deps are what the console needs from its owners.
type Deps struct {
	Access   *access.Store
	Registry *registry.Store
	UsageLog *usagelog.Store
	Session  Session
	Google   GoogleConfig // direct Google OAuth (ADR-7)
	Secret   []byte       // HMAC key for the session cookie (GOGA_SECRET_KEY)
}

// Console is the mounted admin API.
type Console struct {
	deps   Deps
	google *GoogleAuth
}

// Mount builds the console sub-router for /admin/api.
func Mount(d Deps) (*Console, error) {
	if d.Access == nil || d.Registry == nil || d.UsageLog == nil {
		return nil, errors.New("console: access, registry and usagelog are required")
	}
	if len(d.Secret) == 0 {
		return nil, errors.New("console: secret is required for session cookies")
	}
	if d.Session == nil {
		d.Session = NewCookieSession(d.Access, d.Secret)
	}
	d.Google.Access = d.Access
	if len(d.Google.Secret) == 0 {
		d.Google.Secret = d.Secret
	}
	// An admin row write (BindGoogleSub) drops the session's cached row, so
	// the next request sees the bound Google sub (plan v16 K10).
	if d.Google.OnAdminWrite == nil {
		if cs, ok := d.Session.(*CookieSession); ok {
			d.Google.OnAdminWrite = cs.invalidateAdmin
		}
	}
	return &Console{deps: d, google: NewGoogleAuth(d.Google)}, nil
}

// Handler serves /admin/api/*; use c.Path() to route within it.
func (k *Console) Handler() fiber.Handler {
	return func(c fiber.Ctx) error {
		path := strings.TrimPrefix(c.Path(), "/admin/api")

		// auth routes are public; everything else requires a session.
		if path == "/auth/google" && c.Method() == fiber.MethodGet {
			return k.google.Start(c)
		}
		if path == "/auth/callback" && c.Method() == fiber.MethodGet {
			return k.google.Callback(c)
		}
		if path == "/auth/logout" && c.Method() == fiber.MethodPost {
			k.google.Clear(c)
			return c.SendStatus(204)
		}
		admin, err := k.deps.Session.Authenticate(c)
		if err != nil {
			return k.renderSessionError(c, err)
		}

		switch {
		case path == "/me" && c.Method() == fiber.MethodGet:
			return c.JSON(fiber.Map{"id": admin.ID, "email": admin.Email})
		case strings.HasPrefix(path, "/users"):
			return k.handleUsers(c, strings.TrimPrefix(path, "/users"))
		case strings.HasPrefix(path, "/apikeys"):
			return k.handleAPIKeys(c, strings.TrimPrefix(path, "/apikeys"))
		case strings.HasPrefix(path, "/providers"):
			return k.handleProviders(c, strings.TrimPrefix(path, "/providers"))
		case path == "/models" && c.Method() == fiber.MethodGet:
			return k.handleModelsBatch(c)
		case strings.HasPrefix(path, "/routing-rules"):
			return k.handleRoutingRules(c, strings.TrimPrefix(path, "/routing-rules"))
		case strings.HasPrefix(path, "/virtual-keys"):
			return k.handleVirtualKeys(c, strings.TrimPrefix(path, "/virtual-keys"))
		case path == "/logs/summary" && c.Method() == fiber.MethodGet:
			return k.handleLogsSummary(c)
		case path == "/logs":
			return k.handleLogs(c)
		case path == "/dashboard" && c.Method() == fiber.MethodGet:
			return k.handleDashboard(c)
		default:
			return k.notFound(c)
		}
	}
}

func (k *Console) renderSessionError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrForbiddenAdmin):
		return failCode(c, 403, openaiapi.CodeForbiddenAdmin, "admin tidak berwenang")
	default:
		return failCode(c, 401, openaiapi.CodeUnauthorizedAdmin, "sesi admin tidak ada atau kedaluwarsa; login ulang")
	}
}
