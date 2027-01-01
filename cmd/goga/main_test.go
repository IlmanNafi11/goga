package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// K9: Fiber route errors keep their status and map onto the closed code list,
// and every envelope carries the request id (from the header, or a fresh one).
func TestErrorHandlerCodes(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler()})
	app.Get("/notfound", func(c fiber.Ctx) error { return fiber.ErrNotFound })
	app.Post("/method", func(c fiber.Ctx) error { return fiber.ErrMethodNotAllowed })
	app.Get("/too-large", func(c fiber.Ctx) error { return fiber.ErrRequestEntityTooLarge })
	app.Get("/boom", func(c fiber.Ctx) error { return errors.New("database exploded") })

	cases := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantCode   string
	}{
		{"404", http.MethodGet, "/notfound", http.StatusNotFound, "not_found"},
		{"405", http.MethodPost, "/method", http.StatusMethodNotAllowed, "invalid_request"},
		{"413", http.MethodGet, "/too-large", http.StatusRequestEntityTooLarge, "invalid_request"},
		{"500", http.MethodGet, "/boom", http.StatusInternalServerError, "internal_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil), fiber.TestConfig{Timeout: 5000})
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", resp.StatusCode, tc.wantStatus, body)
			}
			if !strings.Contains(string(body), `"code":"`+tc.wantCode+`"`) {
				t.Fatalf("body = %s, want code %s", body, tc.wantCode)
			}
			if strings.Contains(string(body), "database exploded") {
				t.Fatalf("error detail leaked to client: %s", body)
			}
			id := resp.Header.Get("X-Request-Id")
			if id == "" {
				t.Fatal("missing X-Request-Id on the error response")
			}
			if !strings.Contains(string(body), `"request_id":"`+id+`"`) {
				t.Fatalf("envelope request_id does not match header %q: %s", id, body)
			}
		})
	}

	// A client-supplied request id is echoed in the envelope and the header.
	req := httptest.NewRequest(http.MethodGet, "/notfound", nil)
	req.Header.Set("X-Request-Id", "req_from_client_123")
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("X-Request-Id") != "req_from_client_123" {
		t.Fatalf("X-Request-Id = %q, want the client value", resp.Header.Get("X-Request-Id"))
	}
	if !strings.Contains(string(body), `"request_id":"req_from_client_123"`) {
		t.Fatalf("body = %s, want the client request id in the envelope", body)
	}
}

// A panic in a route is answered with the one error envelope (500
// internal_error), carries an X-Request-Id, and the app keeps serving.
func TestRecoverMiddlewareEnvelope(t *testing.T) {
	app := fiber.New()
	app.Use(recoverMiddleware())
	app.Get("/boom", func(c fiber.Ctx) error { panic("kaboom: secret detail") })
	app.Get("/ok", func(c fiber.Ctx) error { return c.SendString("ok") })

	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("request after panic failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 body=%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if resp.Header.Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id on panic response")
	}
	got := string(body)
	if !strings.Contains(got, `"code":"internal_error"`) || !strings.Contains(got, `"error"`) {
		t.Fatalf("body = %q, want internal_error envelope", got)
	}
	if strings.Contains(got, "kaboom") {
		t.Fatalf("panic detail leaked to client: %q", got)
	}
	resp2, err := app.Test(httptest.NewRequest(http.MethodGet, "/ok", nil), fiber.TestConfig{Timeout: 5000})
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("app not serving after panic: err=%v status=%v", err, resp2)
	}
}
