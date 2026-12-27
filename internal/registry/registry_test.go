package registry

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goga/internal/platform"
)

var testKey = bytes.Repeat([]byte{7}, 32)

func newStore(t *testing.T) *Store {
	t.Helper()
	db, err := platform.Open(platform.Config{Path: filepath.Join(t.TempDir(), "goga.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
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

// A reload that fails keeps serving the last valid snapshot (data.md).
func TestSnapshotKeepsLastOnReloadError(t *testing.T) {
	s := newStore(t)
	mustProvider(t, s, "p1", conn("sk-good-123456789"))
	if snap, _ := s.Snapshot(); len(snap) != 1 {
		t.Fatalf("warm snapshot = %d", len(snap))
	}
	// Make decryption fail: corrupt the stored ciphertext, then invalidate.
	if _, err := s.db.Exec(`UPDATE connections SET secret_enc = X'00'`); err != nil {
		t.Fatal(err)
	}
	s.Invalidate()
	snap, gen := s.Snapshot()
	if len(snap) != 1 || snap[0].Secret != "sk-good-123456789" {
		t.Fatalf("failed reload dropped the last good snapshot: %+v (gen %d)", snap, gen)
	}
	if s.LastReloadError() == nil {
		t.Fatalf("reload error not recorded")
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
	db, err := platform.Open(platform.Config{Path: filepath.Join(t.TempDir(), "goga.db")})
	if err != nil {
		t.Fatal(err)
	}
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
	if _, _ = s.Snapshot(); s.LastReloadError() == nil {
		t.Fatalf("expected timeout error recorded")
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
