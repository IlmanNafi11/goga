package console

import (
	"strings"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
)

// bootstrapSession is the pre-Auth0 admin session (U7): it accepts a valid
// Goga API key as Bearer and treats its owner as admin. U9 replaces it with
// the Auth0 session; the Session interface and the handlers do not change.
type bootstrapSession struct {
	adminEmail string
	access     *access.Store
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
