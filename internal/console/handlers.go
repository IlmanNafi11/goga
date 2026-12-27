package console

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/internal/usagelog"
	"goga/pkg/openaiapi"
)

// fail writes the one error envelope with the code's HTTP status.
func (k *Console) fail(c fiber.Ctx, status int, code openaiapi.Code, message string) error {
	return failCode(c, status, code, message)
}

// cleanErrMessage strips the internal sentinel prefix ("<pkg>: validation
// failed: ") from a sentinel-wrapped error so the admin only sees the
// user-facing reason. Codes and statuses are unaffected.
func cleanErrMessage(err error) string {
	msg := err.Error()
	for _, prefix := range []string{
		"access: validation failed: ",
		"access: conflict: ",
		"registry: validation failed: ",
		"registry: conflict: ",
		"usagelog: validation failed: ",
	} {
		msg = strings.TrimPrefix(msg, prefix)
	}
	return msg
}

// failAccess maps the Access sentinels onto the contract codes.
func (k *Console) failAccess(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, access.ErrUserNotFound):
		return k.fail(c, 404, openaiapi.CodeUserNotFound, "user tidak ditemukan")
	case errors.Is(err, access.ErrNotFound):
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource tidak ditemukan")
	case errors.Is(err, access.ErrConflict):
		return k.fail(c, 409, openaiapi.CodeConflict, cleanErrMessage(err))
	case errors.Is(err, access.ErrValidation):
		return k.fail(c, 422, openaiapi.CodeValidationFailed, cleanErrMessage(err))
	default:
		return k.fail(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
	}
}

// failRegistry maps the Registry sentinels onto the contract codes.
func (k *Console) failRegistry(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, registry.ErrRuleNotFound):
		return k.fail(c, 404, openaiapi.CodeNotFound, "routing rule tidak ditemukan")
	case errors.Is(err, registry.ErrModelNotFound):
		return k.fail(c, 404, openaiapi.CodeNotFound, "model tidak ditemukan")
	case errors.Is(err, registry.ErrNotFound):
		return k.fail(c, 404, openaiapi.CodeProviderNotFound, "provider tidak ditemukan")
	case errors.Is(err, registry.ErrConflict):
		return k.fail(c, 409, openaiapi.CodeConflict, cleanErrMessage(err))
	case errors.Is(err, registry.ErrValidation):
		return k.fail(c, 422, openaiapi.CodeValidationFailed, cleanErrMessage(err))
	default:
		return k.fail(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
	}
}

func (k *Console) failUsage(c fiber.Ctx, err error) error {
	if errors.Is(err, usagelog.ErrValidation) {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, cleanErrMessage(err))
	}
	return k.fail(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
}

// handleUsers: POST /users (create), GET /users (list), POST /users/{id}/apikeys (O5).
func (k *Console) handleUsers(c fiber.Ctx, rest string) error {
	switch {
	case rest == "" && c.Method() == fiber.MethodGet:
		users, err := k.deps.Access.ListUsers(c.Context())
		if err != nil {
			return k.failAccess(c, err)
		}
		return c.JSON(fiber.Map{"users": users})

	case rest == "" && c.Method() == fiber.MethodPost:
		var body struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON user yang valid")
		}
		u, err := k.deps.Access.CreateUser(c.Context(), body.Email, body.Name)
		if err != nil {
			return k.failAccess(c, err)
		}
		c.Status(201)
		return c.JSON(u)

	default:
		// /users/{id}/apikeys
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 2 && parts[1] == "apikeys" && c.Method() == fiber.MethodPost {
			return k.handleIssueAPIKey(c, parts[0])
		}
		if len(parts) == 2 && parts[1] == "apikeys" && c.Method() == fiber.MethodGet {
			return k.handleListAPIKeys(c, parts[0])
		}
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
	}
}

// handleIssueAPIKey is O5: plaintext returned once.
func (k *Console) handleIssueAPIKey(c fiber.Ctx, idStr string) error {
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "user_id tidak valid")
	}
	var body struct {
		ExpiresAt *string `json:"expires_at"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON yang valid")
	}
	if body.ExpiresAt == nil || *body.ExpiresAt == "" {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "expires_at wajib (tidak ada key permanen)")
	}
	exp, err := time.Parse(time.RFC3339, *body.ExpiresAt)
	if err != nil {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "expires_at harus RFC3339")
	}
	issued, err := k.deps.Access.IssueAPIKey(c.Context(), userID, exp)
	if err != nil {
		return k.failAccess(c, err)
	}
	c.Status(201)
	return c.JSON(fiber.Map{
		"id":             issued.ID,
		"user_id":        issued.UserID,
		"api_key":        issued.APIKey,
		"api_key_prefix": issued.APIKeyPrefix,
		"expires_at":     issued.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (k *Console) handleListAPIKeys(c fiber.Ctx, idStr string) error {
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "user_id tidak valid")
	}
	keys, err := k.deps.Access.ListAPIKeys(c.Context(), userID)
	if err != nil {
		return k.failAccess(c, err)
	}
	return c.JSON(fiber.Map{"api_keys": keys})
}

// handleAPIKeys: DELETE /apikeys/{id} is O6 (idempotent 204).
func (k *Console) handleAPIKeys(c fiber.Ctx, rest string) error {
	idStr := strings.Trim(rest, "/")
	if idStr == "" || c.Method() != fiber.MethodDelete {
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "id tidak valid")
	}
	if err := k.deps.Access.RevokeAPIKey(c.Context(), id); err != nil {
		return k.failAccess(c, err)
	}
	return c.SendStatus(204)
}

// handleProviders: GET /providers, PUT /providers/{id} is O7 (id 0 = create),
// plus the O14-O17 model sub-resources under /providers/{id}/models and the
// O18 probe under /providers/{id}/probe.
func (k *Console) handleProviders(c fiber.Ctx, rest string) error {
	trimmed := strings.Trim(rest, "/")
	// /providers/{id}/probe — O18.
	if parts := strings.Split(trimmed, "/"); len(parts) == 2 && parts[1] == "probe" {
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "id provider tidak valid")
		}
		if c.Method() != fiber.MethodPost {
			return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
		}
		var body struct {
			Model string `json:"model"`
		}
		raw := strings.TrimSpace(string(c.Body()))
		if raw == "" || raw[0] != '{' || json.Unmarshal(c.Body(), &body) != nil {
			return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON probe yang valid")
		}
		res, err := k.deps.Registry.ProbeModel(c.Context(), id, body.Model)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(res)
	}
	// /providers/{id}/models[/{model_id}] — O14-O17.
	if parts := strings.Split(trimmed, "/"); len(parts) >= 2 && parts[1] == "models" {
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "id provider tidak valid")
		}
		var modelIDStr string
		if len(parts) == 3 {
			modelIDStr = parts[2]
		} else if len(parts) > 3 {
			return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
		}
		return k.handleProviderModels(c, id, modelIDStr)
	}
	if trimmed == "" && c.Method() == fiber.MethodGet {
		providers, err := k.deps.Registry.ListProviders(c.Context())
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(fiber.Map{"providers": providers})
	}
	if trimmed == "" && c.Method() == fiber.MethodPut {
		return k.putProvider(c, 0)
	}
	if c.Method() == fiber.MethodPut {
		id, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "id provider tidak valid")
		}
		return k.putProvider(c, id)
	}
	if c.Method() == fiber.MethodGet {
		id, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "id provider tidak valid")
		}
		p, err := k.deps.Registry.GetProvider(c.Context(), id)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(p)
	}
	if trimmed != "" && c.Method() == fiber.MethodDelete {
		id, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "id provider tidak valid")
		}
		if err := k.deps.Registry.DeleteProvider(c.Context(), id); err != nil {
			return k.failRegistry(c, err)
		}
		return c.SendStatus(204)
	}
	return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
}

// handleRoutingRules serves O19-O24: list/create, get/update/delete and the
// rule probe under /admin/api/routing-rules.
func (k *Console) handleRoutingRules(c fiber.Ctx, rest string) error {
	trimmed := strings.Trim(rest, "/")

	// Collection: GET list (O19), POST create (O20).
	if trimmed == "" {
		switch c.Method() {
		case fiber.MethodGet:
			page, pageSize := 1, 10
			if raw := c.Query("page"); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil || n < 1 {
					return k.fail(c, 422, openaiapi.CodeValidationFailed, "page harus >= 1")
				}
				page = n
			}
			if raw := c.Query("page_size"); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil || n < 1 || n > 100 {
					return k.fail(c, 422, openaiapi.CodeValidationFailed, "page_size harus 1-100")
				}
				pageSize = n
			}
			out, err := k.deps.Registry.ListRules(c.Context(), page, pageSize)
			if err != nil {
				return k.failRegistry(c, err)
			}
			return c.JSON(out)

		case fiber.MethodPost:
			in, err := registry.DecodeRoutingRuleInput(c.Body())
			if err != nil {
				if errors.Is(err, registry.ErrInvalidBody) {
					return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON routing rule yang valid")
				}
				return k.failRegistry(c, err)
			}
			view, err := k.deps.Registry.CreateRule(c.Context(), in)
			if err != nil {
				return k.failRegistry(c, err)
			}
			c.Status(201)
			return c.JSON(view)

		default:
			return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
		}
	}

	parts := strings.Split(trimmed, "/")
	if len(parts) > 2 {
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
	}
	ruleID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "id routing rule tidak valid")
	}

	// POST /routing-rules/{id}/probe (O24).
	if len(parts) == 2 {
		if parts[1] != "probe" || c.Method() != fiber.MethodPost {
			return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
		}
		res, err := k.deps.Registry.ProbeRule(c.Context(), ruleID)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(res)
	}

	// Item: GET (O21), PUT (O22), DELETE (O23).
	switch c.Method() {
	case fiber.MethodGet:
		view, err := k.deps.Registry.GetRule(c.Context(), ruleID)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(view)

	case fiber.MethodPut:
		in, err := registry.DecodeRoutingRuleInput(c.Body())
		if err != nil {
			if errors.Is(err, registry.ErrInvalidBody) {
				return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON routing rule yang valid")
			}
			return k.failRegistry(c, err)
		}
		view, err := k.deps.Registry.UpdateRule(c.Context(), ruleID, in)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(view)

	case fiber.MethodDelete:
		if err := k.deps.Registry.DeleteRule(c.Context(), ruleID); err != nil {
			return k.failRegistry(c, err)
		}
		return c.SendStatus(204)

	default:
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
	}
}

func (k *Console) putProvider(c fiber.Ctx, id int64) error {
	var body struct {
		Name        string `json:"name"`
		BaseURL     string `json:"base_url"`
		Enabled     *bool  `json:"enabled"` // omitted = enabled (O7 default)
		Connections []struct {
			ID      int64  `json:"id"`
			APIKey  string `json:"api_key"`
			Enabled bool   `json:"enabled"`
			Weight  *int   `json:"weight"`
		} `json:"connections"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON provider yang valid")
	}
	conns := make([]registry.ConnectionInput, 0, len(body.Connections))
	for _, in := range body.Connections {
		conns = append(conns, registry.ConnectionInput{ID: in.ID, APIKey: in.APIKey, Enabled: in.Enabled, Weight: in.Weight})
	}
	view, err := k.deps.Registry.SaveProvider(c.Context(), id, body.Name, body.BaseURL, conns, body.Enabled == nil || *body.Enabled)
	if err != nil {
		return k.failRegistry(c, err)
	}
	return c.JSON(view)
}

// handleDashboard is O12: the Dashboard's 24-hour aggregate plus the newest
// requests (10 rows) in one call. Metrics come from usagelog.SummaryWindow
// over [now-24h, now) plus the previous 24 h window for the comparison line
// (ADR-11); recents are enriched with display names at read time. A failure
// is the single error envelope, never partial fake numbers.
func (k *Console) handleDashboard(c fiber.Ctx) error {
	now := time.Now().UTC()
	sum, err := k.deps.UsageLog.SummaryWindow(c.Context(), now.Add(-24*time.Hour), now)
	if err != nil {
		return k.failUsage(c, err)
	}
	prev, err := k.deps.UsageLog.SummaryWindow(c.Context(), now.Add(-48*time.Hour), now.Add(-24*time.Hour))
	if err != nil {
		return k.failUsage(c, err)
	}
	page, err := k.deps.UsageLog.Query(c.Context(), usagelog.QueryFilter{Limit: 10})
	if err != nil {
		return k.failUsage(c, err)
	}
	k.enrichLogRows(c.Context(), page.Rows)
	return c.JSON(fiber.Map{
		"total_requests":            sum.TotalRequests,
		"success_requests":          sum.SuccessRequests,
		"errors":                    sum.TotalRequests - sum.SuccessRequests,
		"avg_latency_ms":            sum.AvgLatencyMS,
		"p95_latency_ms":            sum.P95LatencyMS,
		"total_tokens":              sum.TotalTokens,
		"prompt_tokens":             sum.PromptTokens,
		"completion_tokens":         sum.CompletionTokens,
		"previous_total_requests":   prev.TotalRequests,
		"previous_success_requests": prev.SuccessRequests,
		"previous_avg_latency_ms":   prev.AvgLatencyMS,
		"previous_total_tokens":     prev.TotalTokens,
		"recent":                    page.Rows,
	})
}

// handleLogs is O8: filters + cursor pagination.
func (k *Console) handleLogs(c fiber.Ctx) error {
	if c.Method() != fiber.MethodGet {
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
	}
	f := usagelog.QueryFilter{
		Model:       c.Query("model"),
		ErrorCode:   c.Query("error_code"),
		StatusGroup: c.Query("status_group"),
		Cursor:      c.Query("cursor"),
	}
	if f.StatusGroup != "" && f.StatusGroup != "success" && f.StatusGroup != "error" {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "status_group harus success atau error")
	}
	parse := func(name string) (string, bool) { return c.Query(name), c.Query(name) != "" }
	if v, ok := parse("user_id"); ok {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "user_id tidak valid")
		}
		f.UserID = n
	}
	if v, ok := parse("status"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "status tidak valid")
		}
		f.Status = n
	}
	if v, ok := parse("limit"); ok {
		n, err := strconv.Atoi(v)
		// An explicit limit must be in range; 0 would otherwise mean "default".
		if err != nil || n < 1 || n > 200 {
			return k.fail(c, 422, openaiapi.CodeValidationFailed, "limit harus 1-200")
		}
		f.Limit = n
	}
	for _, p := range []struct {
		name string
		dst  *time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if v, ok := parse(p.name); ok {
			ts, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return k.fail(c, 422, openaiapi.CodeValidationFailed, p.name+" harus RFC3339")
			}
			*p.dst = ts
		}
	}
	page, err := k.deps.UsageLog.Query(c.Context(), f)
	if err != nil {
		return k.failUsage(c, err)
	}
	k.enrichLogRows(c.Context(), page.Rows)
	return c.JSON(page)
}

// handleProviderModels is O14-O17: list, add, update, delete provider models.
func (k *Console) handleProviderModels(c fiber.Ctx, providerID int64, modelIDStr string) error {
	// Collection: GET list (O14), POST add (O15).
	if modelIDStr == "" {
		switch c.Method() {
		case fiber.MethodGet:
			page, pageSize := 1, 10
			if raw := c.Query("page"); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil || n < 1 {
					return k.fail(c, 422, openaiapi.CodeValidationFailed, "page harus >= 1")
				}
				page = n
			}
			if raw := c.Query("page_size"); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil || n < 1 || n > 100 {
					return k.fail(c, 422, openaiapi.CodeValidationFailed, "page_size harus 1-100")
				}
				pageSize = n
			}
			out, err := k.deps.Registry.ListModels(c.Context(), providerID, page, pageSize)
			if err != nil {
				return k.failRegistry(c, err)
			}
			return c.JSON(out)

		case fiber.MethodPost:
			in, err := registry.DecodeModelInput(c.Body())
			if err != nil {
				if errors.Is(err, registry.ErrInvalidBody) {
					return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON model yang valid")
				}
				return k.failRegistry(c, err)
			}
			view, err := k.deps.Registry.AddModel(c.Context(), providerID, in)
			if err != nil {
				return k.failRegistry(c, err)
			}
			c.Status(201)
			return c.JSON(view)

		default:
			return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
		}
	}

	// Item: PUT update (O16), DELETE (O17).
	modelID, err := strconv.ParseInt(modelIDStr, 10, 64)
	if err != nil {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "model_id tidak valid")
	}
	switch c.Method() {
	case fiber.MethodPut:
		in, err := registry.DecodeModelInput(c.Body())
		if err != nil {
			if errors.Is(err, registry.ErrInvalidBody) {
				return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON model yang valid")
			}
			return k.failRegistry(c, err)
		}
		view, err := k.deps.Registry.UpdateModel(c.Context(), providerID, modelID, in)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(view)

	case fiber.MethodDelete:
		if err := k.deps.Registry.DeleteModel(c.Context(), providerID, modelID); err != nil {
			return k.failRegistry(c, err)
		}
		return c.SendStatus(204)

	default:
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
	}
}
