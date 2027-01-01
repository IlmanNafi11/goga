package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"goga/internal/platform/platformtest"
)

var testKey = bytes.Repeat([]byte{7}, 32)

func newStore(t *testing.T) *Store {
	t.Helper()
	db := platformtest.OpenDB(t)
	s, err := New(db, testKey)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func mustProvider(t *testing.T, s *Store, name string, conns ...ConnectionInput) ProviderView {
	t.Helper()
	p, err := s.SaveProvider(context.Background(), 0, name, "https://api.example.com/v1", conns)
	if err != nil {
		t.Fatalf("SaveProvider(%s): %v", name, err)
	}
	return p
}

func conn(key string) ConnectionInput { return ConnectionInput{APIKey: key, Enabled: true} }

// Secrets are never plaintext in the DB, and never returned by a response view.
func TestSaveProviderEncryptsSecret(t *testing.T) {
	s := newStore(t)
	secret := "sk-or-v1-super-secret-value"
	p := mustProvider(t, s, "openrouter", conn(secret))

	if len(p.Connections) != 1 {
		t.Fatalf("connections = %d, want 1", len(p.Connections))
	}
	if p.Connections[0].APIKeyPrefix == "" || strings.Contains(p.Connections[0].APIKeyPrefix, secret) {
		t.Fatalf("view leaks secret: %+v", p.Connections[0])
	}

	var blob []byte
	if err := s.db.QueryRow(`SELECT secret_enc FROM connections WHERE id = ?`, p.Connections[0].ID).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte(secret)) || bytes.HasPrefix(blob, []byte("sk-")) {
		t.Fatalf("secret stored as plaintext")
	}
	if len(blob) <= len(secret) {
		t.Fatalf("ciphertext %d bytes not longer than plaintext (nonce+tag expected)", len(blob))
	}
}

// Snapshot decrypts for forwarding and carries a generation that rises on Invalidate.
func TestSnapshotGeneration(t *testing.T) {
	s := newStore(t)
	mustProvider(t, s, "p1", conn("sk-a-123456789"))

	snap, gen := s.Snapshot()
	if len(snap) != 1 || snap[0].Secret != "sk-a-123456789" {
		t.Fatalf("snapshot = %+v, want decrypted secret", snap)
	}
	if !snap[0].Enabled || snap[0].ProviderID == 0 || snap[0].BaseURL == "" {
		t.Fatalf("snapshot fields incomplete: %+v", snap[0])
	}
	if gen == 0 {
		t.Fatalf("generation 0")
	}

	s.Invalidate()
	_, gen2 := s.Snapshot()
	if gen2 <= gen {
		t.Fatalf("generation did not rise: %d -> %d", gen, gen2)
	}
}

// Disabled providers or connections never reach the proxy.
func TestSnapshotSkipsDisabled(t *testing.T) {
	s := newStore(t)
	p := mustProvider(t, s, "p1", conn("sk-a-123456789"), ConnectionInput{APIKey: "sk-b-123456789", Enabled: false})
	if _, err := s.SaveProvider(context.Background(), p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: p.Connections[0].ID, Enabled: true}, {ID: p.Connections[1].ID, Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if snap, _ := s.Snapshot(); len(snap) != 1 {
		t.Fatalf("snapshot = %d connections, want 1 (disabled skipped)", len(snap))
	}
	if _, err := s.db.Exec(`UPDATE providers SET enabled = 0`); err != nil {
		t.Fatal(err)
	}
	s.Invalidate()
	if snap, _ := s.Snapshot(); len(snap) != 0 {
		t.Fatalf("snapshot = %d, want 0 with provider disabled", len(snap))
	}
}

// Provider names are unique case-insensitively -> conflict (409).
func TestProviderNameUniqueNOCASE(t *testing.T) {
	s := newStore(t)
	mustProvider(t, s, "OpenRouter", conn("sk-a-123456789"))
	_, err := s.SaveProvider(context.Background(), 0, "openrouter", "https://x.example.com/v1", []ConnectionInput{conn("sk-b-123456789")})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate NOCASE name: %v, want ErrConflict", err)
	}
}

// Updating an existing connection with an empty api_key keeps the secret
// (the UI never pre-fills it).
func TestUpdateKeepsSecretWhenKeyEmpty(t *testing.T) {
	s := newStore(t)
	p := mustProvider(t, s, "p1", conn("sk-keep-123456789"))
	id := p.Connections[0].ID
	if _, err := s.SaveProvider(context.Background(), p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: id, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	snap, _ := s.Snapshot()
	if len(snap) != 1 || snap[0].Secret != "sk-keep-123456789" {
		t.Fatalf("secret lost on empty-key update: %+v", snap)
	}

	var fp1, fp2 string
	if err := s.db.QueryRow(`SELECT secret_fingerprint FROM connections WHERE id = ?`, id).Scan(&fp1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveProvider(context.Background(), p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: id, APIKey: "sk-new-123456789", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT secret_fingerprint FROM connections WHERE id = ?`, id).Scan(&fp2); err != nil {
		t.Fatal(err)
	}
	if fp1 == fp2 {
		t.Fatalf("fingerprint unchanged after new key")
	}
}

// A reload that fails keeps serving the last valid snapshot (data.md) and
// says so in the log, since the failure is otherwise invisible (plan v13 E17).
func TestSnapshotKeepsLastOnReloadError(t *testing.T) {
	s := newStore(t)
	mustProvider(t, s, "p1", conn("sk-good-123456789"))
	if snap, _ := s.Snapshot(); len(snap) != 1 {
		t.Fatalf("warm snapshot = %d", len(snap))
	}
	var logged strings.Builder
	restore := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(restore)
	// Make decryption fail: corrupt the stored ciphertext, then invalidate.
	if _, err := s.db.Exec(`UPDATE connections SET secret_enc = X'00'`); err != nil {
		t.Fatal(err)
	}
	s.Invalidate()
	snap, gen := s.Snapshot()
	if len(snap) != 1 || snap[0].Secret != "sk-good-123456789" {
		t.Fatalf("failed reload dropped the last good snapshot: %+v (gen %d)", snap, gen)
	}
	if !strings.Contains(logged.String(), "snapshot reload failed") {
		t.Errorf("reload failure was not logged; got %q", logged.String())
	}
}

// A failed load is not remembered for the generation: the next request tries
// the loader again instead of serving the same error until Invalidate.
func TestSnapshotRetryAfterFailure(t *testing.T) {
	var calls atomic.Int32
	s := &snapshot[int]{
		load: func(context.Context) (int, error) {
			calls.Add(1)
			return 0, errors.New("db down")
		},
		timeout: func() time.Duration { return time.Second },
	}
	for i := range 5 {
		if _, err := s.getErr(1); err == nil {
			t.Fatalf("call %d: err = nil, want load error", i)
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("loader calls = %d, want 5 (one per request)", got)
	}
}

// Concurrent Invalidate+Snapshot runs under the race detector without
// duplicate reloads corrupting state (single-flight).
func TestSnapshotSingleFlightConcurrent(t *testing.T) {
	s := newStore(t)
	mustProvider(t, s, "p1", conn("sk-a-123456789"))
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(2)
		go func() { defer wg.Done(); s.Invalidate() }()
		go func() {
			defer wg.Done()
			if snap, _ := s.Snapshot(); len(snap) != 1 {
				t.Errorf("snapshot during concurrent reload = %d", len(snap))
			}
		}()
	}
	wg.Wait()
}

func TestValidation(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	cases := []struct {
		name, pname, baseURL string
		conns                []ConnectionInput
		want                 error
	}{
		{"bad scheme", "p", "ftp://x", []ConnectionInput{conn("sk-a-123456789")}, ErrValidation},
		{"new connection without key", "p", "https://x/v1", []ConnectionInput{{Enabled: true}}, ErrValidation},
		{"empty name", "", "https://x/v1", []ConnectionInput{conn("sk-a-123456789")}, ErrValidation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.SaveProvider(ctx, 0, c.pname, c.baseURL, c.conns); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
	// localhost http is allowed (schema CHECK).
	if _, err := s.SaveProvider(ctx, 0, "local", "http://localhost:8080/v1", []ConnectionInput{conn("sk-a-123456789")}); err != nil {
		t.Fatalf("localhost http rejected: %v", err)
	}
}

func TestNewRejectsBadKey(t *testing.T) {
	db := platformtest.OpenDB(t)
	defer db.Close()
	if _, err := New(db, []byte("short")); !errors.Is(err, ErrBadMasterKey) {
		t.Fatalf("short key: %v, want ErrBadMasterKey", err)
	}
}

// Duplicate secret in one provider is rejected by the DB unique fingerprint.
func TestDuplicateSecretInProvider(t *testing.T) {
	s := newStore(t)
	_, err := s.SaveProvider(context.Background(), 0, "p", "https://x.example.com/v1",
		[]ConnectionInput{conn("sk-dup-123456789"), conn("sk-dup-123456789")})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate secret: %v, want ErrConflict", err)
	}
}

// Reload is bounded: a slow reload gives up at the timeout and keeps the snapshot.
func TestReloadTimeout(t *testing.T) {
	s := newStore(t)
	s.reloadTimeout = time.Nanosecond
	mustProvider(t, s, "p1", conn("sk-a-123456789"))
	if snap, _ := s.Snapshot(); len(snap) != 0 {
		t.Fatalf("snapshot = %d, want 0 when reload times out before first load", len(snap))
	}
}

// The console dialog can create a provider without keys; keys are added
// from the provider detail afterwards (specs/providers.md).
func TestCreateProviderWithoutConnections(t *testing.T) {
	s := newStore(t)
	p, err := s.SaveProvider(context.Background(), 0, "openai", "https://api.openai.com/v1", nil)
	if err != nil {
		t.Fatalf("create without connections: %v", err)
	}
	if p.ID == 0 || p.Connections == nil || len(p.Connections) != 0 {
		t.Fatalf("provider = %+v, want id and empty non-nil connections", p)
	}
	// Snapshot has nothing to route to yet.
	if snap, _ := s.Snapshot(); len(snap) != 0 {
		t.Fatalf("snapshot = %d, want 0 without connections", len(snap))
	}
	// Adding a key later works with the same provider id.
	later, err := s.SaveProvider(context.Background(), p.ID, "openai", "https://api.openai.com/v1",
		[]ConnectionInput{conn("sk-openai-123456789")})
	if err != nil || len(later.Connections) != 1 {
		t.Fatalf("add key later = %+v, %v", later, err)
	}
}

// Provider enabled is persisted on both create and update (the UI toggle
// sends the full PUT).
func TestProviderEnabledPersisted(t *testing.T) {
	s := newStore(t)
	p, err := s.SaveProvider(context.Background(), 0, "p1", "https://x.example.com/v1", []ConnectionInput{conn("sk-a-123456789")})
	if err != nil || !p.Enabled {
		t.Fatalf("default create = %+v, %v (want enabled true)", p, err)
	}
	off, err := s.SaveProvider(context.Background(), p.ID, "p1", "https://x.example.com/v1",
		[]ConnectionInput{conn("sk-b-123456789")}, false)
	if err != nil || off.Enabled {
		t.Fatalf("disable = %+v, %v (want enabled false)", off, err)
	}
	got, err := s.GetProvider(context.Background(), p.ID)
	if err != nil || got.Enabled {
		t.Fatalf("GetProvider after disable = %+v, %v", got, err)
	}
	on, err := s.SaveProvider(context.Background(), p.ID, "p1", "https://x.example.com/v1",
		[]ConnectionInput{conn("sk-c-123456789")}, true)
	if err != nil || !on.Enabled {
		t.Fatalf("re-enable = %+v, %v", on, err)
	}
}

// DeleteProvider removes a provider and its connections (CASCADE) and
// invalidates the snapshot; unknown id is ErrNotFound.
func TestDeleteProvider(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p, err := s.SaveProvider(ctx, 0, "p1", "https://x.example.com/v1", []ConnectionInput{conn("sk-a-123456789")})
	if err != nil {
		t.Fatal(err)
	}
	if snap, _ := s.Snapshot(); len(snap) != 1 {
		t.Fatalf("snapshot before delete = %d, want 1", len(snap))
	}
	if err := s.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	if snap, _ := s.Snapshot(); len(snap) != 0 {
		t.Fatalf("snapshot after delete = %d, want 0", len(snap))
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM connections WHERE provider_id = ?`, p.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("connections after delete = %d (err %v), want 0", n, err)
	}
	if err := s.DeleteProvider(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown delete = %v, want ErrNotFound", err)
	}
}

func intPtr(v int) *int { return &v }

// connection weight is persisted, defaults to 10, must be 1..100, and reaches
// the proxy snapshot (ADR-8).
func TestConnectionWeight(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p, err := s.SaveProvider(ctx, 0, "w", "https://api.example.com/v1", []ConnectionInput{
		{APIKey: "sk-default-123456789", Enabled: true},
		{APIKey: "sk-heavy-123456789", Enabled: true, Weight: intPtr(25)},
	})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	if p.Connections[0].Weight != 10 || p.Connections[1].Weight != 25 {
		t.Fatalf("weights = %d/%d, want 10/25", p.Connections[0].Weight, p.Connections[1].Weight)
	}
	snap, _ := s.Snapshot()
	if len(snap) != 2 || snap[0].Weight != 10 || snap[1].Weight != 25 {
		t.Fatalf("snapshot weights = %+v", snap)
	}
	for _, bad := range []int{-1, 0, 101, 1000} {
		_, err := s.SaveProvider(ctx, 0, "bad", "https://api.example.com/v1", []ConnectionInput{
			{APIKey: "sk-bad-123456789", Enabled: true, Weight: intPtr(bad)},
		})
		if !errors.Is(err, ErrValidation) {
			t.Fatalf("weight %d: err = %v, want ErrValidation", bad, err)
		}
	}
	// Updating an existing connection without sending weight keeps the stored
	// weight instead of resetting it to the default.
	id := p.Connections[1].ID
	updated, err := s.SaveProvider(ctx, p.ID, "w", "https://api.example.com/v1", []ConnectionInput{
		{ID: id, Enabled: true},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if len(updated.Connections) != 1 || updated.Connections[0].Weight != 25 {
		t.Fatalf("updated = %+v, want weight kept at 25", updated.Connections)
	}
}

func strPtr(v string) *string { return &v }
func i64Ptr(v int64) *int64   { return &v }

// provider_models CRUD: add, list with pagination, update, delete, uniqueness
// case-insensitive per provider, cascade on provider delete (O14-O17, ADR-8).
func TestProviderModelsCRUD(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "models", conn("sk-a-123456789"))
	other := mustProvider(t, s, "models-other", conn("sk-b-123456789"))

	m, err := s.AddModel(ctx, p.ID, ModelInput{
		Model: "gpt-4o", ContextTokens: i64Ptr(128000),
		InputCost: strPtr("2.5"), OutputCost: strPtr("10"), CacheReadCost: strPtr("1.25"),
	})
	if err != nil {
		t.Fatalf("AddModel: %v", err)
	}
	if m.ID == 0 || m.ProviderID != p.ID || m.Model != "gpt-4o" {
		t.Fatalf("model view = %+v", m)
	}
	if m.ContextTokens == nil || *m.ContextTokens != 128000 {
		t.Fatalf("context = %v", m.ContextTokens)
	}
	if m.InputCost == nil || *m.InputCost != CostUSD(2500000) || m.OutputCost == nil || *m.OutputCost != CostUSD(10000000) ||
		m.CacheReadCost == nil || *m.CacheReadCost != CostUSD(1250000) || m.CacheWriteCost != nil {
		t.Fatalf("costs = %+v", m)
	}
	if m.CreatedAt == "" || m.UpdatedAt == "" {
		t.Fatalf("timestamps missing: %+v", m)
	}

	// A second model on the same provider and the same model id on another
	// provider is allowed; duplicate name on the same provider (case
	// insensitive) is a conflict.
	m2, err := s.AddModel(ctx, p.ID, ModelInput{Model: "o3-mini"})
	if err != nil {
		t.Fatalf("AddModel second: %v", err)
	}
	if _, err := s.AddModel(ctx, other.ID, ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatalf("same model on another provider: %v", err)
	}
	if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "GPT-4O"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate model: %v, want ErrConflict", err)
	}

	// Two more models for pagination: total 4, page size 2.
	for _, name := range []string{"m3", "m4"} {
		if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: name}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.ListModels(ctx, p.ID, 1, 2)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if page.Total != 4 || page.Page != 1 || page.PageSize != 2 || len(page.Models) != 2 {
		t.Fatalf("page 1 = %+v", page)
	}
	if page.Models[0].ID != m.ID || page.Models[1].ID != m2.ID {
		t.Fatalf("page 1 order = %d,%d", page.Models[0].ID, page.Models[1].ID)
	}
	page2, err := s.ListModels(ctx, p.ID, 2, 2)
	if err != nil || len(page2.Models) != 2 || page2.Models[0].Model != "m3" {
		t.Fatalf("page 2 = %+v, %v", page2, err)
	}

	// Update replaces all fields; omitted costs become NULL, 0 is a real value.
	upd, err := s.UpdateModel(ctx, p.ID, m.ID, ModelInput{
		Model: "gpt-4o-mini", ContextTokens: i64Ptr(200000),
		InputCost: strPtr("0"), CacheWriteCost: strPtr("0.000001"),
	})
	if err != nil {
		t.Fatalf("UpdateModel: %v", err)
	}
	if upd.Model != "gpt-4o-mini" || upd.OutputCost != nil || upd.CacheReadCost != nil {
		t.Fatalf("updated = %+v", upd)
	}
	if upd.InputCost == nil || *upd.InputCost != 0 || upd.CacheWriteCost == nil || *upd.CacheWriteCost != CostUSD(1) {
		t.Fatalf("updated costs = %+v", upd)
	}
	// Update to a name already used by another model on the same provider -> conflict.
	if _, err := s.UpdateModel(ctx, p.ID, m.ID, ModelInput{Model: "O3-MINI"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("update duplicate: %v, want ErrConflict", err)
	}

	// Unknown model / provider.
	if _, err := s.UpdateModel(ctx, p.ID, 99999, ModelInput{Model: "x"}); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("update unknown model: %v, want ErrModelNotFound", err)
	}
	if _, err := s.AddModel(ctx, 99999, ModelInput{Model: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("add to unknown provider: %v, want ErrNotFound", err)
	}
	if _, err := s.ListModels(ctx, 99999, 1, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("list unknown provider: %v, want ErrNotFound", err)
	}

	// Delete: one-time, second delete is ErrModelNotFound.
	if err := s.DeleteModel(ctx, p.ID, m2.ID); err != nil {
		t.Fatalf("DeleteModel: %v", err)
	}
	if err := s.DeleteModel(ctx, p.ID, m2.ID); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("delete again: %v, want ErrModelNotFound", err)
	}

	// Deleting the provider cascades to its models.
	if err := s.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM provider_models WHERE provider_id = ?`, p.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("models after provider delete = %d (err %v), want 0", n, err)
	}
}

// Model validation: name 1..200 after trim, context > 0, costs >= 0 with at
// most 6 decimals (smallest unit 0.000001 USD); errors are ErrValidation.
func TestProviderModelValidation(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "v", conn("sk-a-123456789"))

	bad := []struct {
		name string
		in   ModelInput
	}{
		{"empty model", ModelInput{Model: "   "}},
		{"model over 200 chars", ModelInput{Model: strings.Repeat("a", 201)}},
		{"context zero", ModelInput{Model: "m", ContextTokens: i64Ptr(0)}},
		{"context negative", ModelInput{Model: "m", ContextTokens: i64Ptr(-5)}},
		{"negative input", ModelInput{Model: "m", InputCost: strPtr("-1")}},
		{"negative output", ModelInput{Model: "m", OutputCost: strPtr("-0.1")}},
		{"7 decimals input", ModelInput{Model: "m", InputCost: strPtr("1.2345678")}},
		{"7 decimals cache write", ModelInput{Model: "m", CacheWriteCost: strPtr("0.0000001")}},
		{"not a number", ModelInput{Model: "m", InputCost: strPtr("abc")}},
		{"empty cost", ModelInput{Model: "m", InputCost: strPtr("")}},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.AddModel(ctx, p.ID, c.in); !errors.Is(err, ErrValidation) {
				t.Fatalf("AddModel(%s) = %v, want ErrValidation", c.name, err)
			}
		})
	}
	// Exactly 200 chars and 6 decimals is accepted.
	if _, err := s.AddModel(ctx, p.ID, ModelInput{
		Model: strings.Repeat("a", 200), InputCost: strPtr("0.000001"),
	}); err != nil {
		t.Fatalf("boundary model rejected: %v", err)
	}

	// List pagination validation.
	for _, tc := range []struct{ page, size int }{{0, 10}, {-1, 10}, {1, 0}, {1, 101}} {
		if _, err := s.ListModels(ctx, p.ID, tc.page, tc.size); !errors.Is(err, ErrValidation) {
			t.Fatalf("ListModels(%d,%d) = %v, want ErrValidation", tc.page, tc.size, err)
		}
	}
}

// newProbeStub starts an httptest provider that answers /chat/completions
// with the given handler; the returned base URL uses localhost (schema rule).
func newProbeStub(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1"
}

// ProbeModel (O18): one minimal non-stream chat completion to the provider,
// measuring TTFT and latency; never writes request_log.
func TestProbeModelSuccess(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	base := newProbeStub(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"c1","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	s := newStore(t)
	ctx := context.Background()
	p, err := s.SaveProvider(ctx, 0, "probe-ok", base, []ConnectionInput{conn("sk-probe-secret-123456")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}

	res, err := s.ProbeModel(ctx, p.ID, "gpt-4o")
	if err != nil {
		t.Fatalf("ProbeModel: %v", err)
	}
	if !res.OK || res.Model != "gpt-4o" || res.HTTPStatus != 200 || res.ErrorCode != "" || res.Message != "OK" {
		t.Fatalf("probe result = %+v", res)
	}
	if res.LatencyMS < 0 || res.TTFTMS < 0 || res.TTFTMS > res.LatencyMS {
		t.Fatalf("timings = ttft %d latency %d", res.TTFTMS, res.LatencyMS)
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer sk-probe-secret-123456" {
		t.Fatalf("provider got path=%q auth=%q", gotPath, gotAuth)
	}
	if gotBody["model"] != "gpt-4o" || gotBody["stream"] != false {
		t.Fatalf("probe body = %v", gotBody)
	}
	if mt, ok := gotBody["max_tokens"].(float64); !ok || mt <= 0 || mt > 64 {
		t.Fatalf("probe max_tokens = %v, want small positive", gotBody["max_tokens"])
	}
	if msgs, ok := gotBody["messages"].([]any); !ok || len(msgs) == 0 {
		t.Fatalf("probe messages = %v", gotBody["messages"])
	}
}

// ProbeModel maps upstream failures to the closed code list and never leaks
// the connection secret in the message.
func TestProbeModelFailures(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		delay      time.Duration
		wantOK     bool
		wantStatus int
		wantCode   string
	}{
		{"401", 401, `{"error":{"message":"bad key sk-probe-secret-123456"}}`, 0, false, 401, "invalid_api_key"},
		{"404", 404, `{"error":{"message":"model not found"}}`, 0, false, 404, "not_found"},
		{"429", 429, `{"error":{"message":"slow down"}}`, 0, false, 429, "rate_limited"},
		{"500", 500, `{"error":{"message":"boom"}}`, 0, false, 500, "provider_unavailable"},
		{"503", 503, `{"error":{"message":"boom"}}`, 0, false, 503, "provider_unavailable"},
		{"timeout", 200, `{"id":"c1"}`, 2 * time.Second, false, 0, "provider_unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := newProbeStub(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.delay > 0 {
					select {
					case <-time.After(tc.delay):
					case <-r.Context().Done():
						return
					}
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			s := newStore(t)
			s.probeTimeout = 100 * time.Millisecond
			ctx := context.Background()
			p, err := s.SaveProvider(ctx, 0, "probe-"+tc.name, base, []ConnectionInput{conn("sk-probe-secret-123456")})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"}); err != nil {
				t.Fatal(err)
			}
			res, err := s.ProbeModel(ctx, p.ID, "gpt-4o")
			if err != nil {
				t.Fatalf("ProbeModel returned error: %v", err)
			}
			if res.OK != tc.wantOK || res.HTTPStatus != tc.wantStatus || res.ErrorCode != tc.wantCode {
				t.Fatalf("result = %+v, want ok=%v status=%d code=%s", res, tc.wantOK, tc.wantStatus, tc.wantCode)
			}
			if strings.Contains(res.Message, "sk-probe-secret-123456") {
				t.Fatalf("probe message leaks secret: %q", res.Message)
			}
			if res.OK == false && res.Model != "gpt-4o" {
				t.Fatalf("model = %q", res.Model)
			}
		})
	}
}

// ProbeModel without any enabled connection is 200 ok:false
// no_provider_configured (not an error), and unknown provider/model are
// sentinel errors so the console can answer 404.
func TestProbeModelNoConnectionAndNotFound(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p, err := s.SaveProvider(ctx, 0, "probe-empty", "https://api.example.com/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	res, err := s.ProbeModel(ctx, p.ID, "gpt-4o")
	if err != nil {
		t.Fatalf("ProbeModel: %v", err)
	}
	if res.OK || res.HTTPStatus != 0 || res.ErrorCode != "no_provider_configured" || res.LatencyMS != 0 || res.TTFTMS != 0 {
		t.Fatalf("result = %+v", res)
	}

	if _, err := s.ProbeModel(ctx, 9999, "gpt-4o"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown provider = %v, want ErrNotFound", err)
	}
	if _, err := s.ProbeModel(ctx, p.ID, "no-such-model"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("unknown model = %v, want ErrModelNotFound", err)
	}
}

// ProbeModel chooses connections proportionally to weight (10:20 -> 1:2 over
// many probes) and never touches any other provider's connections.
func TestProbeModelWeightedPick(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p, err := s.SaveProvider(ctx, 0, "probe-weighted", "https://api.example.com/v1", []ConnectionInput{
		{APIKey: "sk-light-123456789", Enabled: true, Weight: intPtr(10)},
		{APIKey: "sk-heavy-123456789", Enabled: true, Weight: intPtr(20)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	// Point the two connections at the two stubs by rewriting base_url per
	// provider is not possible (one provider has one base_url), so assert
	// the weighted picker directly over the two connections.
	conns := []Connection{
		{ID: 101, Weight: 10},
		{ID: 102, Weight: 20},
	}
	counts := map[int64]int{}
	for range 300 {
		counts[s.pickWeighted(conns, conns).ID]++
	}
	if counts[101] != 100 || counts[102] != 200 {
		t.Fatalf("weighted probe picks = %v, want 100/200", counts)
	}
}

// Probe selection state for deleted connections is pruned so probeWeights
// does not grow forever.
func TestProbeWeightsPruned(t *testing.T) {
	s := newStore(t)
	live := []Connection{{ID: 1, Weight: 10}, {ID: 2, Weight: 20}}
	s.pickWeighted([]Connection{{ID: 1, Weight: 10}, {ID: 2, Weight: 20}}, live)
	if _, ok := s.probeWeights[2]; !ok {
		t.Fatal("connection 2 missing from probeWeights before removal")
	}
	live = []Connection{{ID: 1, Weight: 10}, {ID: 3, Weight: 20}}
	s.pickWeighted([]Connection{{ID: 1, Weight: 10}, {ID: 3, Weight: 20}}, live)
	if _, ok := s.probeWeights[2]; ok {
		t.Fatalf("probeWeights still retain removed connection 2: %v", s.probeWeights)
	}
	if _, ok := s.probeWeights[1]; !ok {
		t.Fatal("active connection 1 missing from probeWeights")
	}
	if _, ok := s.probeWeights[3]; !ok {
		t.Fatal("active connection 3 missing from probeWeights")
	}
}

// ListProviders returns the same rows as GetProvider, in provider id order,
// with connections in connection id order and never a nil Connections slice.
func TestListProvidersMatchesGetProvider(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	pa := mustProvider(t, s, "alpha",
		conn("sk-alpha-1-123456789"), conn("sk-alpha-2-123456789"), conn("sk-alpha-3-123456789"))
	pb := mustProvider(t, s, "beta", conn("sk-beta-1-123456789"), conn("sk-beta-2-123456789"))
	pc := mustProvider(t, s, "gamma")

	list, err := s.ListProviders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("ListProviders = %d, want 3", len(list))
	}
	wantIDs := []int64{pa.ID, pb.ID, pc.ID}
	for i, p := range list {
		if p.ID != wantIDs[i] {
			t.Fatalf("order = %d at %d, want %d", p.ID, i, wantIDs[i])
		}
		if p.Connections == nil {
			t.Fatalf("provider %d Connections is nil", p.ID)
		}
		got, err := s.GetProvider(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		gb, _ := json.Marshal(got)
		lb, _ := json.Marshal(p)
		if string(gb) != string(lb) {
			t.Fatalf("ListProviders[%d] = %s, GetProvider = %s", p.ID, lb, gb)
		}
	}
	if len(list[0].Connections) != 3 || len(list[1].Connections) != 2 || len(list[2].Connections) != 0 {
		t.Fatalf("connection counts = %d/%d/%d, want 3/2/0",
			len(list[0].Connections), len(list[1].Connections), len(list[2].Connections))
	}
	for i := 1; i < len(list[0].Connections); i++ {
		if list[0].Connections[i-1].ID >= list[0].Connections[i].ID {
			t.Fatalf("connections not ordered by id: %+v", list[0].Connections)
		}
	}
}

// ProviderModelRefsByID reflects model writes: AddModel invalidates the cached
// map, DeleteModel too.
func TestProviderModelRefsCacheInvalidated(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "models", conn("sk-models-123456789"))
	if refs, err := s.ProviderModelRefsByID(); err != nil || len(refs) != 0 {
		t.Fatalf("initial refs = %v, err = %v, want 0", refs, err)
	}
	m1, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o-mini"})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := s.ProviderModelRefsByID()
	if err != nil || len(refs) != 2 || refs[m1.ID].Model != "gpt-4o" || refs[m2.ID].Model != "gpt-4o-mini" {
		t.Fatalf("refs after add = %+v, want ids %d,%d", refs, m1.ID, m2.ID)
	}
	if err := s.DeleteModel(ctx, p.ID, m1.ID); err != nil {
		t.Fatal(err)
	}
	refs, err = s.ProviderModelRefsByID()
	if err != nil || len(refs) != 1 || refs[m2.ID].Model != "gpt-4o-mini" {
		t.Fatalf("refs after delete = %+v, want only %d", refs, m2.ID)
	}
	// The map is shared read-only like Snapshot(): no copy per call.
	if again, err := s.ProviderModelRefsByID(); err != nil || reflect.ValueOf(again).UnsafePointer() != reflect.ValueOf(refs).UnsafePointer() {
		t.Fatalf("ProviderModelRefsByID copied the map on a fresh cache call")
	}
	// A reload after Invalidate swaps in a new map, so an old map keeps its
	// values.
	old := refs
	if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ProviderModelRefsByID(); err != nil || len(got) != 2 || len(old) != 1 {
		t.Fatalf("reload = %+v, old = %+v; want a new map, old untouched", got, old)
	}
	byID, err := s.ProviderModelRefsByID()
	if err != nil || len(byID) != 2 || byID[m2.ID].Model != "gpt-4o-mini" {
		t.Fatalf("by-id map = %+v, want the two current models", byID)
	}
	if _, stale := byID[m1.ID]; stale {
		t.Fatalf("by-id map kept deleted model %d", m1.ID)
	}
	if again, err := s.ProviderModelRefsByID(); err != nil || len(again) != len(byID) {
		t.Fatalf("by-id map changed without a write")
	}
}

// K4: validating 20 grants and 5 rules is one batched lookup per category
// (providers, provider models, routing rules), not one or more per grant.
func TestValidateGrantsBatchQueries(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	s, err := New(db, testKey)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	p, err := s.SaveProvider(ctx, 0, "big", "https://big.example.com/v1", nil)
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	pairs := make([]GrantPair, 0, 20)
	for i := range 20 {
		model := "model-" + strconv.Itoa(i)
		if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: model}); err != nil {
			t.Fatalf("AddModel %s: %v", model, err)
		}
		pairs = append(pairs, GrantPair{ProviderID: p.ID, Model: model})
	}
	ruleIDs := make([]int64, 0, 5)
	for i := range 5 {
		rule, err := s.CreateRule(ctx, RoutingRuleInput{
			Identifier: "rule-" + strconv.Itoa(i),
			Target:     RoutingHopInput{ProviderID: p.ID, Model: "model-0"},
		})
		if err != nil {
			t.Fatalf("CreateRule: %v", err)
		}
		ruleIDs = append(ruleIDs, rule.ID)
	}

	before := db.QueryCount()
	refs, err := s.ValidateGrants(ctx, []int64{p.ID}, pairs, ruleIDs)
	if err != nil {
		t.Fatalf("ValidateGrants: %v", err)
	}
	if used := db.QueryCount() - before; used > 3 {
		t.Fatalf("ValidateGrants for 20 grants + 5 rules ran %d statements, want <= 3", used)
	}
	if len(refs.Providers) != 1 || len(refs.Models) != 20 || len(refs.Rules) != 5 {
		t.Fatalf("refs = %d providers, %d models, %d rules; want 1/20/5",
			len(refs.Providers), len(refs.Models), len(refs.Rules))
	}
}

// K8: the provider existence check rides on the main query, so looking up a
// model under an unknown provider costs one statement and still reports
// ErrNotFound. The same holds for the other model entry points.
func TestFindModelIDUnknownProvider(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	s, err := New(db, testKey)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	before := db.QueryCount()
	if _, err := s.FindModelID(ctx, 9999, "gpt-4o"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FindModelID unknown provider = %v, want ErrNotFound", err)
	}
	if used := db.QueryCount() - before; used != 1 {
		t.Fatalf("FindModelID unknown provider ran %d statements, want 1", used)
	}

	before = db.QueryCount()
	if _, err := s.ListModels(ctx, 9999, 1, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ListModels unknown provider = %v, want ErrNotFound", err)
	}
	if used := db.QueryCount() - before; used != 1 {
		t.Fatalf("ListModels unknown provider ran %d statements, want 1", used)
	}

	before = db.QueryCount()
	if _, err := s.AddModel(ctx, 9999, ModelInput{Model: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AddModel unknown provider = %v, want ErrNotFound", err)
	}
	if used := db.QueryCount() - before; used != 1 {
		t.Fatalf("AddModel unknown provider ran %d statements, want 1", used)
	}

	// Unknown provider vs unknown model stay distinguishable on the failure
	// path, where the extra existence lookup is allowed to run.
	if _, err := s.UpdateModel(ctx, 9999, 1, ModelInput{Model: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateModel unknown provider = %v, want ErrNotFound", err)
	}
	if err := s.DeleteModel(ctx, 9999, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteModel unknown provider = %v, want ErrNotFound", err)
	}

	p, err := s.SaveProvider(ctx, 0, "models", "https://api.example.com/v1", nil)
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	if _, err := s.FindModelID(ctx, p.ID, "missing"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("FindModelID unknown model = %v, want ErrModelNotFound", err)
	}
	if _, err := s.UpdateModel(ctx, p.ID, 99999, ModelInput{Model: "x"}); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("UpdateModel unknown model = %v, want ErrModelNotFound", err)
	}
	if err := s.DeleteModel(ctx, p.ID, 99999); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("DeleteModel unknown model = %v, want ErrModelNotFound", err)
	}
}

// K2: a refs reload that fails must keep the last valid map and report the
// error, so the proxy can answer 503 instead of treating every grant as
// dangling (403 model_not_allowed).
func TestProviderModelRefsKeepsLastValidOnError(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "models", conn("sk-models-123456789"))
	m, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := s.ProviderModelRefsByID()
	if err != nil || len(refs) != 1 || refs[m.ID].Model != "gpt-4o" {
		t.Fatalf("refs = %v, err = %v, want one model", refs, err)
	}

	// Break the loader: a dropped table makes the next reload fail.
	if _, err := s.db.Exec(`DROP TABLE provider_models`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	s.Invalidate()
	got, err := s.ProviderModelRefsByID()
	if err == nil {
		t.Fatal("ProviderModelRefs = nil error on a failed reload, want an error")
	}
	if len(got) != 1 || got[m.ID].Model != "gpt-4o" {
		t.Fatalf("refs after failed reload = %v, want the last valid map kept", got)
	}
}

// Snapshot returns the cached slice without copying (copy-on-write, O3): two
// calls in the same generation share the backing array, and a reload after
// Invalidate swaps in a new slice while the old one keeps its values.
func TestSnapshotNoCopyPerCall(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "p1", conn("sk-a-123456789"))
	if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	_, gen := s.Snapshot()

	snap1, gen1 := s.Snapshot()
	snap2, gen2 := s.Snapshot()
	if gen1 != gen || gen2 != gen {
		t.Fatalf("generation changed without Invalidate: %d, %d, want %d", gen1, gen2, gen)
	}
	if len(snap1) == 0 || len(snap2) == 0 {
		t.Fatalf("snapshots empty: %d, %d", len(snap1), len(snap2))
	}
	if &snap1[0] != &snap2[0] {
		t.Fatalf("Snapshot copied the slice: %p != %p", &snap1[0], &snap2[0])
	}
	old := snap1[0]

	s.Invalidate()
	snap3, gen3 := s.Snapshot()
	if gen3 == gen {
		t.Fatalf("generation did not rise on Invalidate")
	}
	if &snap3[0] == &snap1[0] {
		t.Fatalf("reload reused the old backing array")
	}
	if snap1[0] != old {
		t.Fatalf("old snapshot mutated by reload: %+v, want %+v", snap1[0], old)
	}
}

// RoutingSnapshot returns the cached slice without copying (copy-on-write):
// rules and their hop slices are shared within a generation and replaced on
// reload.
func TestRoutingSnapshotNoCopyPerCall(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	if _, err := s.CreateRule(ctxFn(), sampleRuleInput(p1, p2)); err != nil {
		t.Fatal(err)
	}
	s.RoutingSnapshot()

	rules1, gen1 := s.RoutingSnapshot()
	rules2, gen2 := s.RoutingSnapshot()
	if gen1 != gen2 {
		t.Fatalf("generation changed without Invalidate: %d, %d", gen1, gen2)
	}
	if len(rules1) == 0 || len(rules1[0].Hops) == 0 {
		t.Fatalf("rules empty: %+v", rules1)
	}
	if &rules1[0] != &rules2[0] {
		t.Fatalf("RoutingSnapshot copied the slice: %p != %p", &rules1[0], &rules2[0])
	}
	if &rules1[0].Hops[0] != &rules2[0].Hops[0] {
		t.Fatalf("RoutingSnapshot copied the hops: %p != %p", &rules1[0].Hops[0], &rules2[0].Hops[0])
	}
	oldRule, oldHop := rules1[0], rules1[0].Hops[0]

	s.Invalidate()
	rules3, gen3 := s.RoutingSnapshot()
	if gen3 == gen1 {
		t.Fatalf("generation did not rise on Invalidate")
	}
	if len(rules3) == 0 || &rules3[0] == &rules1[0] {
		t.Fatalf("reload reused the old rules backing array")
	}
	if &rules3[0].Hops[0] == &rules1[0].Hops[0] {
		t.Fatalf("reload reused the old hops backing array")
	}
	if rules1[0].ID != oldRule.ID || rules1[0].Identifier != oldRule.Identifier ||
		len(rules1[0].Hops) != len(oldRule.Hops) || rules1[0].Hops[0] != oldHop {
		t.Fatalf("old routing snapshot mutated by reload: %+v", rules1[0])
	}
}

// updateConnection keeps its stored fields across the four combinations of
// APIKey (empty / set) and Weight (nil / set) (A31, audit 5.1).
func TestUpdateConnectionCombinations(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	w := func(n int) *int { return &n }

	p := mustProvider(t, s, "p1", ConnectionInput{APIKey: "sk-a-123456789", Enabled: true, Weight: w(30)})
	connID := p.Connections[0].ID
	prefixOfSecret := p.Connections[0].APIKeyPrefix

	// (1) no key, no weight: weight and secret stay.
	p2, err := s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: connID, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	if p2.Connections[0].Weight != 30 || p2.Connections[0].APIKeyPrefix != prefixOfSecret || !p2.Connections[0].Enabled {
		t.Fatalf("(1) = %+v, want weight 30 / same prefix / enabled", p2.Connections[0])
	}

	// (2) no key, weight set: weight changes, secret stays.
	p3, err := s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: connID, Enabled: false, Weight: w(70)}})
	if err != nil {
		t.Fatal(err)
	}
	if p3.Connections[0].Weight != 70 || p3.Connections[0].APIKeyPrefix != prefixOfSecret || p3.Connections[0].Enabled {
		t.Fatalf("(2) = %+v, want weight 70 / same prefix / disabled", p3.Connections[0])
	}

	// (3) key set, no weight: secret/prefix change, weight stays.
	p4, err := s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: connID, APIKey: "sk-b-987654321", Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	if p4.Connections[0].Weight != 70 || p4.Connections[0].APIKeyPrefix == prefixOfSecret || !p4.Connections[0].Enabled {
		t.Fatalf("(3) = %+v, want weight 70 / new prefix / enabled", p4.Connections[0])
	}
	prefixOfSecret = p4.Connections[0].APIKeyPrefix

	// (4) key set, weight set: both change.
	p5, err := s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: connID, APIKey: "sk-c-111222333", Enabled: true, Weight: w(15)}})
	if err != nil {
		t.Fatal(err)
	}
	if p5.Connections[0].Weight != 15 || p5.Connections[0].APIKeyPrefix == prefixOfSecret || !p5.Connections[0].Enabled {
		t.Fatalf("(4) = %+v, want weight 15 / new prefix / enabled", p5.Connections[0])
	}

	// The fingerprint follows the secret, not the weight.
	var fp string
	if err := s.db.QueryRow(`SELECT secret_fingerprint FROM connections WHERE id = ?`, connID).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	if fp != fingerprint("sk-c-111222333") {
		t.Fatalf("fingerprint = %q, want fingerprint of the last secret", fp)
	}
}

// updateConnection surfaces a duplicate secret as ErrConflict and an unusable
// store as ErrStoreUnavailable (A31, audit 5.1).
func TestUpdateConnectionErrors(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "p1", conn("sk-a-123456789"), conn("sk-b-987654321"))
	c1, c2 := p.Connections[0].ID, p.Connections[1].ID

	// Updating one connection to the other's secret is a conflict.
	_, err := s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: c1, APIKey: "sk-b-987654321", Enabled: true}, {ID: c2, Enabled: true}})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate secret on update: %v, want ErrConflict", err)
	}

	// A closed DB makes the UPDATE fail with ErrStoreUnavailable.
	s.db.Close()
	_, err = s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: c1, Enabled: true}})
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("closed store: %v, want ErrStoreUnavailable", err)
	}
}

// A failed UPDATE (not a unique violation) surfaces as ErrStoreUnavailable
// (A31, audit 5.1).
func TestUpdateConnectionStoreUnavailable(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "p1", conn("sk-a-123456789"))
	if _, err := s.db.ExecContext(ctx,
		`CREATE TRIGGER fail_conn_update BEFORE UPDATE ON connections BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: p.Connections[0].ID, Enabled: true}})
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("failed update: %v, want ErrStoreUnavailable", err)
	}
}

// A nonce generation failure surfaces as a seal error, not a silent empty
// secret (A31, audit 5.1).
func TestUpdateConnectionSealError(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := mustProvider(t, s, "p1", conn("sk-a-123456789"))
	old := randRead
	randRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	defer func() { randRead = old }()

	_, err := s.SaveProvider(ctx, p.ID, "p1", "https://api.example.com/v1",
		[]ConnectionInput{{ID: p.Connections[0].ID, APIKey: "sk-new-123456789", Enabled: true}})
	if err == nil || !strings.Contains(err.Error(), "nonce") {
		t.Fatalf("seal failure = %v, want a nonce error", err)
	}
}

// Regression A7/R2: pickWeighted prunes its rotation state against all live
// connections, not just the connections of the provider being probed (A36).
func TestProbeWeightsKeptAcrossProviders(t *testing.T) {
	s := newStore(t)
	connsA := []Connection{{ID: 1, Weight: 10}, {ID: 2, Weight: 20}}
	connsB := []Connection{{ID: 3, Weight: 10}, {ID: 4, Weight: 20}}
	live := append(append([]Connection{}, connsA...), connsB...)

	s.pickWeighted(connsA, live)
	s.pickWeighted(connsB, live)
	for _, id := range []int64{1, 2} {
		if _, ok := s.probeWeights[id]; !ok {
			t.Fatalf("cross-provider pruning dropped probe weight state for connection %d: %v", id, s.probeWeights)
		}
	}
}

// The snapshot loaders honour the load context, so a stuck query cannot hold
// the single-flight lock past the reload timeout (plan v15 H2).
func TestLoadModelRefsContext(t *testing.T) {
	s := newStore(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := s.loadModelRefs(ctx); err == nil || !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("loadModelRefs with expired ctx = %v, want a context deadline error", err)
	}
}

func TestLoadAvailableModelsContext(t *testing.T) {
	s := newStore(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := s.loadAvailableModels(ctx); err == nil || !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("loadAvailableModels with expired ctx = %v, want a context deadline error", err)
	}
}
