// Package console is the Admin Console boundary: the /admin/api sub-router
// over Access, Provider Registry and Usage Log, protected by an admin session.
// Source of truth: docs/architecture/contracts.md O5-O8. It may import the
// three core boundaries, openaiapi, fiber and the Auth0 adapter; never platform.
package console

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/internal/usagelog"
)

// Session authenticates an admin request and returns the admin identity, or
// writes the error response itself. U8 tests stub it; U9 implements it with
// Auth0. Keeping it an interface is what lets the console API be verified
// without credentials.
type Session interface {
	// Authenticate returns the admin subject for the request, or an error
	// (ErrUnauthorizedAdmin / ErrForbiddenAdmin) which the caller renders.
	Authenticate(c fiber.Ctx) (Admin, error)
}

// Admin is the authenticated console operator.
type Admin struct {
	Subject string // Auth0 sub
	Email   string
}

var (
	ErrUnauthorizedAdmin = errors.New("console: no admin session")
	ErrForbiddenAdmin    = errors.New("console: admin not allowed")
)

// Deps are what the console needs from its owners.
type Deps struct {
	Access         *access.Store
	Registry       *registry.Store
	UsageLog       *usagelog.Store
	Session        Session
	Auth0          Auth0Config // zero Domain = Auth0 disabled; local key session remains
	BootstrapAdmin string      // email of the first admin; enables the one-shot bootstrap route
}

// Console is the mounted admin API.
type Console struct {
	deps Deps
}

// Mount builds the console sub-router for /admin/api.
func Mount(d Deps) (*Console, error) {
	if d.Access == nil || d.Registry == nil || d.UsageLog == nil {
		return nil, errors.New("console: access, registry and usagelog are required")
	}
	if d.Session == nil {
		// Auth0 first (when configured), then the local Goga-key session:
		// bootstrap and e2e keep working without Auth0 credentials.
		local := &bootstrapSession{access: d.Access}
		if d.Auth0.Domain != "" {
			a := NewAuth0Session(d.Auth0)
			d.Session = &chain{sessions: []Session{a, local}}
		} else {
			d.Session = local
		}
	}
	return &Console{deps: d}, nil
}

// Handler serves /admin/api/*; use c.Path() to route within it.
func (k *Console) Handler() fiber.Handler {
	return func(c fiber.Ctx) error {
		path := strings.TrimPrefix(c.Path(), "/admin/api")

		// The bootstrap route is the only unauthenticated one: it exists so a
		// fresh deployment can mint the first admin key, once.
		if path == "/bootstrap" && c.Method() == fiber.MethodPost {
			return k.handleBootstrap(c)
		}
		if _, err := k.deps.Session.Authenticate(c); err != nil {
			return k.renderSessionError(c, err)
		}

		switch {
		case strings.HasPrefix(path, "/users"):
			return k.handleUsers(c, strings.TrimPrefix(path, "/users"))
		case strings.HasPrefix(path, "/apikeys"):
			return k.handleAPIKeys(c, strings.TrimPrefix(path, "/apikeys"))
		case strings.HasPrefix(path, "/providers"):
			return k.handleProviders(c, strings.TrimPrefix(path, "/providers"))
		case path == "/logs":
			return k.handleLogs(c)
		default:
			return k.fail(c, 404, "not_found", "resource admin tidak dikenal")
		}
	}
}

func (k *Console) renderSessionError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrForbiddenAdmin):
		return k.fail(c, 403, "forbidden_admin", "admin tidak berwenang")
	default:
		return k.fail(c, 401, "unauthorized_admin", "sesi admin tidak ada atau kedaluwarsa; login ulang")
	}
}
