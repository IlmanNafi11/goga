package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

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
