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
	reqID := c.Get("X-Request-Id")
	if reqID == "" {
		reqID = openaiapi.NewRequestID()
		c.Set("X-Request-Id", reqID)
	}
	c.Status(status)
	c.Set("Content-Type", "application/json")
	b, err := json.Marshal(openaiapi.NewError(reqID, code, message))
	if err != nil {
		return c.SendString(`{"error":{"message":"internal","type":"server_error","code":"internal_error","param":null,"request_id":""}}`)
	}
	return c.Send(b)
}

// failAccess maps the Access sentinels onto the contract codes.
func (k *Console) failAccess(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, access.ErrUserNotFound):
		return k.fail(c, 404, openaiapi.CodeUserNotFound, "user tidak ditemukan")
	case errors.Is(err, access.ErrNotFound):
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource tidak ditemukan")
	case errors.Is(err, access.ErrConflict):
		return k.fail(c, 409, openaiapi.CodeConflict, "resource sudah ada")
	case errors.Is(err, access.ErrValidation):
		return k.fail(c, 422, openaiapi.CodeValidationFailed, err.Error())
	default:
		return k.fail(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
	}
}

// failRegistry maps the Registry sentinels onto the contract codes.
func (k *Console) failRegistry(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, registry.ErrNotFound):
		return k.fail(c, 404, openaiapi.CodeProviderNotFound, "provider tidak ditemukan")
	case errors.Is(err, registry.ErrConflict):
		return k.fail(c, 409, openaiapi.CodeConflict, "nama provider atau connection secret sudah ada")
	case errors.Is(err, registry.ErrValidation):
		return k.fail(c, 422, openaiapi.CodeValidationFailed, err.Error())
	default:
		return k.fail(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
	}
}

func (k *Console) failUsage(c fiber.Ctx, err error) error {
	if errors.Is(err, usagelog.ErrValidation) {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, err.Error())
	}
	return k.fail(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
}

// handleLogin is O9: password login, session cookie, first-login marker.
func (k *Console) handleLogin(c fiber.Ctx) error {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON login yang valid")
	}
	if strings.TrimSpace(body.Email) == "" {
		return k.fail(c, 422, openaiapi.CodeValidationFailed, "email wajib")
	}
	a, err := k.deps.Access.AuthenticateAdmin(c.Context(), body.Email, body.Password)
	if err != nil {
		return k.fail(c, 401, openaiapi.CodeInvalidCredentials, "email atau password salah")
	}
	Issue(c, k.deps.Secret, a)
	if a.MustChangePassword {
		c.Status(200)
		return c.JSON(fiber.Map{"must_change_password": true})
	}
	return c.SendStatus(204)
}

// handleSetPassword is O10: set (first login) or change the admin password.
func (k *Console) handleSetPassword(c fiber.Ctx) error {
	var body struct {
		Password string `json:"password"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON yang valid")
	}
	admin, err := k.deps.Session.Authenticate(c)
	if err != nil {
		return k.renderSessionError(c, err)
	}
	if err := k.deps.Access.SetPassword(c.Context(), admin.ID, body.Password); err != nil {
		if errors.Is(err, access.ErrWeakPassword) {
			return k.fail(c, 422, openaiapi.CodeWeakPassword, "password minimal 12 karakter")
		}
		return k.failAccess(c, err)
	}
	// Refresh the cookie so the first-login scope lifts immediately.
	fresh, err := k.deps.Access.GetAdmin(c.Context(), admin.ID)
	if err == nil {
		Issue(c, k.deps.Secret, fresh)
	}
	return c.SendStatus(204)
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

// handleProviders: GET /providers, PUT /providers/{id} is O7 (id 0 = create).
func (k *Console) handleProviders(c fiber.Ctx, rest string) error {
	trimmed := strings.Trim(rest, "/")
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
	return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
}

func (k *Console) putProvider(c fiber.Ctx, id int64) error {
	var body struct {
		Name        string `json:"name"`
		BaseURL     string `json:"base_url"`
		Connections []struct {
			ID      int64  `json:"id"`
			APIKey  string `json:"api_key"`
			Enabled bool   `json:"enabled"`
		} `json:"connections"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return k.fail(c, 400, openaiapi.CodeInvalidRequest, "body bukan JSON provider yang valid")
	}
	conns := make([]registry.ConnectionInput, 0, len(body.Connections))
	for _, in := range body.Connections {
		conns = append(conns, registry.ConnectionInput{ID: in.ID, APIKey: in.APIKey, Enabled: in.Enabled})
	}
	view, err := k.deps.Registry.SaveProvider(c.Context(), id, body.Name, body.BaseURL, conns)
	if err != nil {
		return k.failRegistry(c, err)
	}
	return c.JSON(view)
}

// handleLogs is O8: filters + cursor pagination.
func (k *Console) handleLogs(c fiber.Ctx) error {
	if c.Method() != fiber.MethodGet {
		return k.fail(c, 404, openaiapi.CodeNotFound, "resource admin tidak dikenal")
	}
	f := usagelog.QueryFilter{
		Model:     c.Query("model"),
		ErrorCode: c.Query("error_code"),
		Cursor:    c.Query("cursor"),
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
	return c.JSON(page)
}
