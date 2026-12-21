package console

import (
	"errors"

	"github.com/gofiber/fiber/v3"
)

// chain tries sessions in order. The first that authenticates wins; a
// non-unauthorized error (forbidden) stops the chain, since the token was
// understood but the caller is not allowed. v2 (ADR-6): cookie session
// primary, Auth0 bearer optional secondary — API keys are never console
// credentials.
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
