// Command goga is the single binary: it opens the database, wires the three
// core boundaries and the proxy/console edges, and serves HTTP until a
// shutdown signal. Configuration comes from the environment.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/console"
	"goga/internal/platform"
	"goga/internal/proxy"
	"goga/internal/registry"
	"goga/internal/usagelog"
	"goga/pkg/openaiapi"
)

func main() {
	if err := run(); err != nil {
		slog.Error("goga exited", "err", err)
		os.Exit(1)
	}
}

// config is the environment contract (README runbook documents it).
type config struct {
	addr           string
	dbPath         string
	secretKey      []byte // GOGA_SECRET_KEY: 64 hex chars (32 bytes) or raw 32 bytes
	bootstrapAdmin string // GOGA_BOOTSTRAP_ADMIN: email of the first admin allowlist row (seed once; empty = skip)
	publicURL      string // GOGA_PUBLIC_URL: base URL used to derive the OAuth redirect URI
	googleClientID string // GOOGLE_CLIENT_ID
	googleSecret   string // GOOGLE_CLIENT_SECRET
	googleRedirect string // GOOGLE_REDIRECT_URI (default <GOGA_PUBLIC_URL>/admin/api/auth/callback)
	// Endpoint overrides for tests and the verification harness; empty = Google production.
	googleAuthorizeURL string // GOOGLE_AUTHORIZE_URL
	googleTokenURL     string // GOOGLE_TOKEN_URL
	googleJWKSURL      string // GOOGLE_JWKS_URL
}

func loadConfig() (config, error) {
	c := config{
		addr:           envOr("GOGA_ADDR", "127.0.0.1:8080"),
		dbPath:         envOr("GOGA_DB", "goga.db"),
		bootstrapAdmin: strings.ToLower(strings.TrimSpace(os.Getenv("GOGA_BOOTSTRAP_ADMIN"))), // seed email, no credential
		publicURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("GOGA_PUBLIC_URL")), "/"),
		googleClientID: strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")),
		googleSecret:   strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET")),
		googleRedirect: strings.TrimSpace(os.Getenv("GOOGLE_REDIRECT_URI")),

		googleAuthorizeURL: strings.TrimSpace(os.Getenv("GOOGLE_AUTHORIZE_URL")),
		googleTokenURL:     strings.TrimSpace(os.Getenv("GOOGLE_TOKEN_URL")),
		googleJWKSURL:      strings.TrimSpace(os.Getenv("GOOGLE_JWKS_URL")),
	}
	if c.googleRedirect == "" && c.publicURL != "" {
		c.googleRedirect = c.publicURL + "/admin/api/auth/callback"
	}
	raw := os.Getenv("GOGA_SECRET_KEY")
	switch {
	case raw == "":
		return c, errors.New("GOGA_SECRET_KEY is required (32 bytes, hex or raw)")
	case len(raw) == 64 && isHex(raw):
		b, err := hex.DecodeString(raw)
		if err != nil {
			return c, fmt.Errorf("GOGA_SECRET_KEY: %w", err)
		}
		c.secretKey = b
	case len(raw) == registry.MasterKeySize:
		c.secretKey = []byte(raw)
	default:
		return c, fmt.Errorf("GOGA_SECRET_KEY must be 32 bytes (got %d)", len(raw))
	}
	return c, nil
}

// errorHandler turns any handler error into the one error envelope: a Fiber
// route error keeps its status and maps onto the closed code list, everything
// else is a 500 internal_error. The envelope carries the request id from the
// X-Request-Id header, or a fresh one echoed on the response (plan v16 K9).
func errorHandler() fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		status, code, message := fiber.StatusInternalServerError, openaiapi.CodeInternalError, "internal"
		var fe *fiber.Error
		if errors.As(err, &fe) {
			switch fe.Code {
			case fiber.StatusNotFound:
				status, code, message = fe.Code, openaiapi.CodeNotFound, "endpoint tidak ditemukan"
			case fiber.StatusBadRequest, fiber.StatusMethodNotAllowed, fiber.StatusRequestEntityTooLarge:
				status, code, message = fe.Code, openaiapi.CodeInvalidRequest, "request tidak valid"
			}
		}
		reqID := c.Get("X-Request-Id")
		if reqID == "" {
			reqID = openaiapi.NewRequestID()
		}
		c.Set("X-Request-Id", reqID)
		c.Status(status)
		c.Set("Content-Type", "application/json")
		return c.SendString(string(openaiapi.MarshalEnvelope(openaiapi.NewError(reqID, code, message))))
	}
}

// recoverMiddleware catches a panic in any later handler or middleware,
// logs the stack, and answers the standard internal_error envelope with the
// request id, so a panic never tears the connection down without a body.
func recoverMiddleware() fiber.Handler {
	return func(c fiber.Ctx) (err error) {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			slog.Error("panic recovered", "path", c.Path(), "method", c.Method(), "panic", r, "stack", string(debug.Stack()))
			reqID := c.Get("X-Request-Id")
			if reqID == "" {
				reqID = openaiapi.NewRequestID()
				c.Set("X-Request-Id", reqID)
			}
			c.Status(fiber.StatusInternalServerError)
			c.Set("Content-Type", "application/json")
			_ = c.SendString(string(openaiapi.MarshalEnvelope(openaiapi.NewError(reqID, openaiapi.CodeInternalError, "internal"))))
			err = nil // the response is written; no double handling
		}()
		return c.Next()
	}
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	db, err := platform.Open(platform.Config{Path: cfg.dbPath})
	if err != nil {
		return err
	}
	defer db.Close()

	acc := access.New(db)
	reg, err := registry.New(db, cfg.secretKey)
	if err != nil {
		return err
	}
	logs := usagelog.New(db, usagelog.Config{})
	defer logs.Close()

	gw := proxy.New(acc, reg, logs)

	app := fiber.New(fiber.Config{
		AppName:      "goga",
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // streams may outlive any fixed write deadline
		IdleTimeout:  120 * time.Second,
		ErrorHandler: errorHandler(),
	})

	// Recover turns a handler panic into the one error envelope (500
	// internal_error) and keeps the process serving; the stack goes to slog,
	// never to the client.
	app.Use(recoverMiddleware())

	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })
	app.All("/v1/chat/completions", gw.Handler())
	app.All("/v1/models", gw.ModelsHandler())
	app.All("/v1/*", gw.Handler())
	app.All("/v1", gw.Handler())

	if cfg.bootstrapAdmin != "" {
		if err := db.SeedAdmin(context.Background(), cfg.bootstrapAdmin); err != nil {
			return err
		}
	}
	admin, err := console.Mount(console.Deps{
		Access: acc, Registry: reg, UsageLog: logs, Secret: cfg.secretKey,
		Google: console.GoogleConfig{
			ClientID:     cfg.googleClientID,
			ClientSecret: cfg.googleSecret,
			RedirectURI:  cfg.googleRedirect,
			AuthorizeURL: cfg.googleAuthorizeURL,
			TokenURL:     cfg.googleTokenURL,
			JWKSURL:      cfg.googleJWKSURL,
		},
	})
	if err != nil {
		return err
	}
	app.All("/admin/api/*", admin.Handler())
	app.All("/admin/api", admin.Handler())

	// Console UI: the embedded page and its assets. Unauthenticated: the page
	// itself holds no data; its fetch calls to /admin/api enforce the session.
	app.Get("/admin", admin.UIPage())
	app.Get("/admin/", admin.UIPage())
	app.Get("/admin/static/*", admin.UIStatic())
	// SPA deep links (/admin/providers, /admin/logs?...) serve the same page.
	app.Get("/admin/*", admin.UIPage())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.Listen(cfg.addr, fiber.ListenConfig{
			GracefulContext:       ctx,
			DisableStartupMessage: true,
		})
	}()
	slog.Info("goga listening", "addr", cfg.addr, "db", cfg.dbPath)

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, fiber.ErrServiceUnavailable) {
			return err
		}
	case <-ctx.Done():
		slog.Info("goga shutting down")
		if err := app.Shutdown(); err != nil {
			return err
		}
		<-errCh
	}
	return nil
}
