package console

// Shared helpers for console handlers: paging query parsing, positive id
// parsing and small response conveniences used by the routing rules,
// provider models and virtual keys endpoints.

import (
	"fmt"
	"strconv"

	"github.com/gofiber/fiber/v3"

	"goga/pkg/openaiapi"
)

// parsePageQuery reads page and page_size with defaults 1 and 10. An invalid
// page yields page=0 and an error message; an invalid page_size yields
// size=0 and an error message. The handler maps a non-empty message to 422
// validation_failed.
func parsePageQuery(c fiber.Ctx) (page, pageSize int, msg string) {
	page, pageSize = 1, 10
	if raw := c.Query("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return 0, 0, "page harus >= 1"
		}
		page = n
	}
	if raw := c.Query("page_size"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			return 0, 0, "page_size harus 1-100"
		}
		pageSize = n
	}
	return page, pageSize, ""
}

// parseIDParam parses a URL path id segment as a positive integer.
func parseIDParam(raw, label string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("id %s tidak valid", label)
	}
	return n, nil
}

// notFound answers 404 not_found for an unknown admin resource.
func (k *Console) notFound(c fiber.Ctx) error {
	return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
}
