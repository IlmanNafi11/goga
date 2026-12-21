package console

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
)

// bootstrapSession accepts a valid Goga API key as Bearer and treats its
// owner as admin. It is the local fallback (bootstrap, e2e) and the pre-Auth0
// session; Auth0Session is tried first when configured.
type bootstrapSession struct {
	access *access.Store
}

func (s *bootstrapSession) Authenticate(c fiber.Ctx) (Admin, error) {
	raw, ok := strings.CutPrefix(c.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		return Admin{}, ErrUnauthorizedAdmin
	}
	p, err := s.access.ValidateAPIKey(c.Context(), raw)
	if err != nil {
		return Admin{}, ErrUnauthorizedAdmin
	}
	u, err := s.access.GetUser(c.Context(), p.UserID)
	if err != nil {
		return Admin{}, ErrUnauthorizedAdmin
	}
	return Admin{Subject: "local|" + u.Email, Email: u.Email}, nil
}

// chain tries sessions in order. The first that authenticates wins; a
// non-unauthorized error (forbidden) stops the chain, since the token was
// understood but the caller is not allowed.
type chain struct {
	sessions []Session
}

func (ch *chain) Authenticate(c fiber.Ctx) (Admin, error) {
	var last error = ErrUnauthorizedAdmin
	for _, s := range ch.sessions {
		a, err := s.Authenticate(c)
		if err == nil {
			return a, nil
		}
		if errors.Is(err, ErrForbiddenAdmin) {
			return Admin{}, err
		}
		last = err
	}
	return Admin{}, last
}
