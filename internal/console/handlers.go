package console

import (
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

// errMapping is one row of a boundary's error table: a sentinel error and the
// envelope it renders as. Rows are checked in order, so more specific
// sentinels come first. An empty Message means the sentinel-wrapped reason,
// with its package prefix stripped.
type errMapping struct {
	Sentinel error
	Status   int
	Code     openaiapi.Code
	Message  string
}

// errInternal is the envelope for anything no row matches. The error text is
// never sent to the admin.
var errInternal = &errMapping{Status: 500, Code: openaiapi.CodeInternalError, Message: "kesalahan internal"}

// The three boundaries' tables. Adding a sentinel means adding a row here; the
// mapper and cleanErrMessage both derive from these tables, so there is no
// second list to keep in sync.
var (
	accessErrors = []errMapping{
		{Sentinel: access.ErrUserNotFound, Status: 404, Code: openaiapi.CodeUserNotFound, Message: "user tidak ditemukan"},
		{Sentinel: access.ErrNotFound, Status: 404, Code: openaiapi.CodeNotFound, Message: "resource tidak ditemukan"},
		{Sentinel: access.ErrConflict, Status: 409, Code: openaiapi.CodeConflict},
		{Sentinel: access.ErrValidation, Status: 422, Code: openaiapi.CodeValidationFailed},
	}
	registryErrors = []errMapping{
		{Sentinel: registry.ErrRuleNotFound, Status: 404, Code: openaiapi.CodeNotFound, Message: "routing rule tidak ditemukan"},
		{Sentinel: registry.ErrModelNotFound, Status: 404, Code: openaiapi.CodeNotFound, Message: "model tidak ditemukan"},
		{Sentinel: registry.ErrNotFound, Status: 404, Code: openaiapi.CodeProviderNotFound, Message: "provider tidak ditemukan"},
		{Sentinel: registry.ErrConflict, Status: 409, Code: openaiapi.CodeConflict},
		{Sentinel: registry.ErrValidation, Status: 422, Code: openaiapi.CodeValidationFailed},
	}
	usageErrors = []errMapping{
		{Sentinel: usagelog.ErrValidation, Status: 422, Code: openaiapi.CodeValidationFailed},
	}
	allErrorTables = [][]errMapping{accessErrors, registryErrors, usageErrors}
)

// mapError is the one mapper: it matches err against a boundary's table and
// writes the envelope, falling back to 500 internal_error.
func mapError(c fiber.Ctx, table []errMapping, err error) error {
	for _, row := range table {
		if !errors.Is(err, row.Sentinel) {
			continue
		}
		msg := row.Message
		if msg == "" {
			msg = cleanErrMessage(err)
		}
		return failCode(c, row.Status, row.Code, msg)
	}
	return failCode(c, errInternal.Status, errInternal.Code, errInternal.Message)
}

// cleanErrMessage strips the internal sentinel prefix ("<pkg>: validation
// failed: ") from a sentinel-wrapped error so the admin only sees the
// user-facing reason. The prefixes come from the tables' own sentinels.
func cleanErrMessage(err error) string {
	msg := err.Error()
	for _, table := range allErrorTables {
		for _, row := range table {
			msg = strings.TrimPrefix(msg, row.Sentinel.Error()+": ")
		}
	}
	return msg
}

// failAccess maps the Access sentinels onto the contract codes.
func (k *Console) failAccess(c fiber.Ctx, err error) error {
	return mapError(c, accessErrors, err)
}

// failRegistry maps the Registry sentinels onto the contract codes.
func (k *Console) failRegistry(c fiber.Ctx, err error) error {
	return mapError(c, registryErrors, err)
}

// failUsage maps the Usage Log sentinels onto the contract codes.
func (k *Console) failUsage(c fiber.Ctx, err error) error {
	return mapError(c, usageErrors, err)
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
		if ok, err := bindBodyOrFail(k, c, &body, "user"); !ok {
			return err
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
		return k.notFound(c)
	}
}

// handleIssueAPIKey is O5: plaintext returned once.
func (k *Console) handleIssueAPIKey(c fiber.Ctx, idStr string) error {
	userID, ok, err := k.parseIDOrFail(c, idStr, "user_id tidak valid", false)
	if !ok {
		return err
	}
	var body struct {
		ExpiresAt *string `json:"expires_at"`
	}
	if ok, err := bindBodyOrFail(k, c, &body, ""); !ok {
		return err
	}
	if body.ExpiresAt == nil || *body.ExpiresAt == "" {
		return failCode(c, 422, openaiapi.CodeValidationFailed, "expires_at wajib (tidak ada key permanen)")
	}
	exp, err := time.Parse(time.RFC3339, *body.ExpiresAt)
	if err != nil {
		return failCode(c, 422, openaiapi.CodeValidationFailed, "expires_at harus RFC3339")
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
	userID, ok, err := k.parseIDOrFail(c, idStr, "user_id tidak valid", false)
	if !ok {
		return err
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
		return k.notFound(c)
	}
	id, ok, err := k.parseIDOrFail(c, idStr, "id tidak valid", false)
	if !ok {
		return err
	}
	if err := k.deps.Access.RevokeAPIKey(c.Context(), id); err != nil {
		return k.failAccess(c, err)
	}
	return c.SendStatus(204)
}

// handleProviders: GET /providers, PUT /providers/{id} is O7 (id 0 = create),
// plus the O14-O17 model sub-resources under /providers/{id}/models, the O34
// refresh under /providers/{id}/models/refresh and the O18 probe under
// /providers/{id}/probe.
func (k *Console) handleProviders(c fiber.Ctx, rest string) error {
	trimmed := strings.Trim(rest, "/")
	// /providers/{id}/probe — O18.
	if parts := strings.Split(trimmed, "/"); len(parts) == 2 && parts[1] == "probe" {
		id, ok, err := k.parseIDOrFail(c, parts[0], "id provider tidak valid", false)
		if !ok {
			return err
		}
		if c.Method() != fiber.MethodPost {
			return k.notFound(c)
		}
		var body struct {
			Model string `json:"model"`
		}
		if ok, err := bindBodyOrFail(k, c, &body, "probe"); !ok {
			return err
		}
		res, err := k.deps.Registry.ProbeModel(c.Context(), id, body.Model)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(res)
	}
	// /providers/{id}/models/refresh — O34 (ADR-12). Checked before the
	// model_id branch so "refresh" is never parsed as an id.
	if parts := strings.Split(trimmed, "/"); len(parts) == 3 && parts[1] == "models" && parts[2] == "refresh" {
		id, ok, err := k.parseIDOrFail(c, parts[0], "id provider tidak valid", false)
		if !ok {
			return err
		}
		if c.Method() != fiber.MethodPost {
			return k.notFound(c)
		}
		res, err := k.deps.Registry.DiscoverModels(c.Context(), id)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(res)
	}
	// /providers/{id}/models[/{model_id}] — O14-O17.
	if parts := strings.Split(trimmed, "/"); len(parts) >= 2 && parts[1] == "models" {
		id, ok, err := k.parseIDOrFail(c, parts[0], "id provider tidak valid", false)
		if !ok {
			return err
		}
		var modelIDStr string
		if len(parts) == 3 {
			modelIDStr = parts[2]
		} else if len(parts) > 3 {
			return k.notFound(c)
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
		id, ok, err := k.parseIDOrFail(c, trimmed, "id provider tidak valid", true)
		if !ok {
			return err
		}
		return k.putProvider(c, id)
	}
	if c.Method() == fiber.MethodGet {
		id, ok, err := k.parseIDOrFail(c, trimmed, "id provider tidak valid", false)
		if !ok {
			return err
		}
		p, err := k.deps.Registry.GetProvider(c.Context(), id)
		if err != nil {
			return k.failRegistry(c, err)
		}
		return c.JSON(p)
	}
	if trimmed != "" && c.Method() == fiber.MethodDelete {
		id, ok, err := k.parseIDOrFail(c, trimmed, "id provider tidak valid", false)
		if !ok {
			return err
		}
		if err := k.deps.Registry.DeleteProvider(c.Context(), id); err != nil {
			return k.failRegistry(c, err)
		}
		return c.SendStatus(204)
	}
	return k.notFound(c)
}

// handleRoutingRules serves O19-O24: list/create, get/update/delete and the
// rule probe under /admin/api/routing-rules.
func (k *Console) handleRoutingRules(c fiber.Ctx, rest string) error {
	trimmed := strings.Trim(rest, "/")

	// Collection: GET list (O19), POST create (O20).
	if trimmed == "" {
		switch c.Method() {
		case fiber.MethodGet:
			page, pageSize, msg := parsePageQuery(c)
			if msg != "" {
				return failCode(c, 422, openaiapi.CodeValidationFailed, msg)
			}
			out, err := k.deps.Registry.ListRules(c.Context(), page, pageSize)
			if err != nil {
				return k.failRegistry(c, err)
			}
			return c.JSON(out)

		case fiber.MethodPost:
			in, ok, err := decodeBodyOrFail(k, c, "routing rule", registry.DecodeRoutingRuleInput, k.failRegistry)
			if !ok {
				return err
			}
			view, err := k.deps.Registry.CreateRule(c.Context(), in)
			if err != nil {
				return k.failRegistry(c, err)
			}
			c.Status(201)
			return c.JSON(view)

		default:
			return k.notFound(c)
		}
	}

	parts := strings.Split(trimmed, "/")
	if len(parts) > 2 {
		return k.notFound(c)
	}
	ruleID, ok, err := k.parseIDOrFail(c, parts[0], "id routing rule tidak valid", false)
	if !ok {
		return err
	}

	// POST /routing-rules/{id}/probe (O24).
	if len(parts) == 2 {
		if parts[1] != "probe" || c.Method() != fiber.MethodPost {
			return k.notFound(c)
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
		in, ok, err := decodeBodyOrFail(k, c, "routing rule", registry.DecodeRoutingRuleInput, k.failRegistry)
		if !ok {
			return err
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
		return k.notFound(c)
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
	if ok, err := bindBodyOrFail(k, c, &body, "provider"); !ok {
		return err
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
	// Previous window only feeds the comparison aggregates; skip its p95 scan.
	prev, err := k.deps.UsageLog.SummaryWindowWithP95(c.Context(), now.Add(-48*time.Hour), now.Add(-24*time.Hour), false)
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
		return k.notFound(c)
	}
	f := usagelog.QueryFilter{
		Model:       c.Query("model"),
		ErrorCode:   c.Query("error_code"),
		StatusGroup: c.Query("status_group"),
		Cursor:      c.Query("cursor"),
	}
	if f.StatusGroup != "" && f.StatusGroup != "success" && f.StatusGroup != "error" {
		return failCode(c, 422, openaiapi.CodeValidationFailed, "status_group harus success atau error")
	}
	parse := func(name string) (string, bool) { return c.Query(name), c.Query(name) != "" }
	if v, ok := parse("user_id"); ok {
		n, ok, err := k.parseIDOrFail(c, v, "user_id tidak valid", false)
		if !ok {
			return err
		}
		f.UserID = n
	}
	if v, ok := parse("status"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return failCode(c, 422, openaiapi.CodeValidationFailed, "status tidak valid")
		}
		f.Status = n
	}
	if v, ok := parse("limit"); ok {
		n, err := strconv.Atoi(v)
		// An explicit limit must be in range; 0 would otherwise mean "default".
		if err != nil || n < 1 || n > 200 {
			return failCode(c, 422, openaiapi.CodeValidationFailed, "limit harus 1-200")
		}
		f.Limit = n
	}
	if ok, err := parseTimeRange(c, &f.From, &f.To); !ok {
		return err
	}
	page, err := k.deps.UsageLog.Query(c.Context(), f)
	if err != nil {
		return k.failUsage(c, err)
	}
	k.enrichLogRows(c.Context(), page.Rows)
	return c.JSON(page)
}

// handleModelsBatch is O36: GET /admin/api/models?provider_ids=1,2 returns
// every model of the listed providers in one query, so a dialog that needs the
// model list of every provider costs one request instead of one per provider
// (plan v16 K6).
func (k *Console) handleModelsBatch(c fiber.Ctx) error {
	raw := strings.TrimSpace(c.Query("provider_ids"))
	ids := make([]int64, 0)
	if raw != "" {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil || id <= 0 {
				return failCode(c, 422, openaiapi.CodeValidationFailed, "provider_ids harus daftar id provider yang valid")
			}
			ids = append(ids, id)
		}
	}
	models, err := k.deps.Registry.ListModelsBatch(c.Context(), ids)
	if err != nil {
		return k.failRegistry(c, err)
	}
	return c.JSON(fiber.Map{"models": models})
}

// handleProviderModels is O14-O17: list, add, update, delete provider models.
func (k *Console) handleProviderModels(c fiber.Ctx, providerID int64, modelIDStr string) error {
	// Collection: GET list (O14), POST add (O15).
	if modelIDStr == "" {
		switch c.Method() {
		case fiber.MethodGet:
			page, pageSize, msg := parsePageQuery(c)
			if msg != "" {
				return failCode(c, 422, openaiapi.CodeValidationFailed, msg)
			}
			out, err := k.deps.Registry.ListModels(c.Context(), providerID, page, pageSize)
			if err != nil {
				return k.failRegistry(c, err)
			}
			return c.JSON(out)

		case fiber.MethodPost:
			in, ok, err := decodeBodyOrFail(k, c, "model", registry.DecodeModelInput, k.failRegistry)
			if !ok {
				return err
			}
			view, err := k.deps.Registry.AddModel(c.Context(), providerID, in)
			if err != nil {
				return k.failRegistry(c, err)
			}
			c.Status(201)
			return c.JSON(view)

		default:
			return k.notFound(c)
		}
	}

	// Item: PUT update (O16), DELETE (O17).
	modelID, ok, err := k.parseIDOrFail(c, modelIDStr, "model_id tidak valid", false)
	if !ok {
		return err
	}
	switch c.Method() {
	case fiber.MethodPut:
		in, ok, err := decodeBodyOrFail(k, c, "model", registry.DecodeModelInput, k.failRegistry)
		if !ok {
			return err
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
		return k.notFound(c)
	}
}
