package console

// Shared helpers for console handlers: paging query parsing, positive id
// parsing and small response conveniences used by the routing rules,
// provider models and virtual keys endpoints.

import (
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/registry"
	"goga/pkg/openaiapi"
	"goga/pkg/paging"
)

// parsePageQuery reads page and page_size with defaults 1 and 10, validated
// by pkg/paging (R12-10). An invalid page yields page=0 and an error message;
// an invalid page_size yields size=0 and an error message. The handler maps a
// non-empty message to 422 validation_failed. Messages are kept in Indonesian
// for the console UI; paging.Normalize's English errors are translated here.
func parsePageQuery(c fiber.Ctx) (page, pageSize int, msg string) {
	page, pageSize = 1, 10
	if raw := c.Query("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, "page harus >= 1"
		}
		page = n
	}
	if raw := c.Query("page_size"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, "page_size harus 1-100"
		}
		pageSize = n
	}
	if _, _, err := paging.Normalize(page, pageSize, 100); err != nil {
		if page < 1 {
			return 0, 0, "page harus >= 1"
		}
		return 0, 0, "page_size harus 1-100"
	}
	return page, pageSize, ""
}

// parseID parses a path/query id with the handler's own message. Zero is
// rejected unless allowZero is set (PUT /providers/0 means "create").
func parseID(raw, msg string, allowZero bool) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 || (n == 0 && !allowZero) {
		return 0, errors.New(msg)
	}
	return n, nil
}

// parseIDOrFail parses a path/query id and, on failure, writes the shared 422
// validation_failed answer. ok=false means the caller must return err.
func (k *Console) parseIDOrFail(c fiber.Ctx, raw, msg string, allowZero bool) (int64, bool, error) {
	id, err := parseID(raw, msg, allowZero)
	if err != nil {
		return 0, false, failCode(c, 422, openaiapi.CodeValidationFailed, msg)
	}
	return id, true, nil
}

// parseTimeRange reads the optional RFC3339 "from" and "to" query bounds into
// from and to; an absent bound leaves the caller's default in place. ok=false
// means the 422 answer is already written and the caller must return err.
// O8 and O32 share it, so both word the validation error the same (plan v15
// H7).
func parseTimeRange(c fiber.Ctx, from, to *time.Time) (bool, error) {
	for _, b := range []struct {
		name string
		dst  *time.Time
	}{{"from", from}, {"to", to}} {
		v := c.Query(b.name)
		if v == "" {
			continue
		}
		ts, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return false, failCode(c, 422, openaiapi.CodeValidationFailed, b.name+" harus RFC3339")
		}
		*b.dst = ts
	}
	return true, nil
}

// notFound answers 404 not_found for an unknown admin resource.
func (k *Console) notFound(c fiber.Ctx) error {
	return failCode(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
}

// bindBodyOrFail decodes the JSON body into dst. A bind failure is answered
// here with the shared 400 invalid_request for this resource label; ok=false
// means the response is already written and the caller must stop.
func bindBodyOrFail[T any](k *Console, c fiber.Ctx, dst *T, label string) (ok bool, err error) {
	if err := c.Bind().Body(dst); err != nil {
		return false, k.invalidBody(c, label)
	}
	return true, nil
}

// decodeBodyOrFail runs a decoder over the raw body. A body-shape failure
// (registry.ErrInvalidBody / errInvalidBody) is answered here with the shared
// 400; any other error is mapped by fail. ok=false means the caller must stop.
func decodeBodyOrFail[T any](
	k *Console, c fiber.Ctx, label string,
	decode func([]byte) (T, error), fail func(fiber.Ctx, error) error,
) (v T, ok bool, err error) {
	v, err = decode(c.Body())
	if err == nil {
		return v, true, nil
	}
	if errors.Is(err, registry.ErrInvalidBody) || errors.Is(err, errInvalidBody) {
		return v, false, k.invalidBody(c, label)
	}
	return v, false, fail(c, err)
}

// invalidBody is the single 400 invalid_request answer for an unparsable body,
// with the resource label when given.
func (k *Console) invalidBody(c fiber.Ctx, label string) error {
	msg := "body bukan JSON"
	if label != "" {
		msg += " " + label
	}
	msg += " yang valid"
	return failCode(c, 400, openaiapi.CodeInvalidRequest, msg)
}
