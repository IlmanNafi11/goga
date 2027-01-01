package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"goga/internal/platform/platformtest"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	db := platformtest.OpenDB(t)
	return New(db)
}

func mustUser(t *testing.T, s *Store) User {
	t.Helper()
	u, err := s.CreateUser(context.Background(), "dev@example.com", "Dev")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u
}

func future() time.Time { return time.Now().Add(time.Hour).UTC().Truncate(time.Second) }

// The issued plaintext is returned once; only its sha-256 hex is stored.
func TestIssueStoresHashOnly(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	issued, err := s.IssueAPIKey(context.Background(), u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(issued.APIKey, "sk-goga-") {
		t.Fatalf("key %q missing sk-goga- prefix", issued.APIKey)
	}
	if len(issued.APIKey) < 20 || len(issued.APIKey) > 128 {
		t.Fatalf("key length %d outside 20-128", len(issued.APIKey))
	}
	if issued.APIKeyPrefix != issued.APIKey[:12] {
		t.Fatalf("prefix %q != first 12 of key", issued.APIKeyPrefix)
	}

	sum := sha256.Sum256([]byte(issued.APIKey))
	wantHash := hex.EncodeToString(sum[:])

	var hash, stored string
	if err := s.db.QueryRow(`SELECT key_hash, key_prefix FROM api_keys WHERE id = ?`, issued.ID).Scan(&hash, &stored); err != nil {
		t.Fatal(err)
	}
	if stored != issued.APIKeyPrefix {
		t.Fatalf("stored prefix %q != issued prefix %q", stored, issued.APIKeyPrefix)
	}
	if hash != wantHash {
		t.Fatalf("stored hash %q != sha256 %q", hash, wantHash)
	}
	if len(hash) != 64 {
		t.Fatalf("hash length %d, want 64 hex", len(hash))
	}

	// No text column anywhere may contain the plaintext key.
	var leaks int
	err = s.db.QueryRow(`SELECT COUNT(*) FROM (
		SELECT id FROM api_keys WHERE key_hash LIKE ? OR key_prefix LIKE ? || '%'
	)`, issued.APIKey, issued.APIKey).Scan(&leaks)
	if err != nil {
		t.Fatal(err)
	}
	if leaks != 0 {
		t.Fatalf("plaintext key leaked into api_keys")
	}
}

func TestValidateAPIKeyAcceptsActiveKey(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	exp := future()
	issued, err := s.IssueAPIKey(context.Background(), u.ID, exp)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.ValidateAPIKey(context.Background(), issued.APIKey)
	if err != nil {
		t.Fatalf("ValidateAPIKey: %v", err)
	}
	if p.UserID != u.ID || p.APIKeyID != issued.ID || !p.ExpiresAt.Equal(exp) {
		t.Fatalf("principal = %+v, want user %d key %d exp %v", p, u.ID, issued.ID, exp)
	}
}

// A validated key is cached by hash: the second call does not touch the DB
// (plan v14 G5, assumption P2). The cache is invalidated by every key write.
func TestValidateAPIKeyCached(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	issued, err := s.IssueAPIKey(ctx, u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.ValidateAPIKey(ctx, issued.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	// A closed DB proves the second call is served from memory.
	s.db.Close()
	second, err := s.ValidateAPIKey(ctx, issued.APIKey)
	if err != nil {
		t.Fatalf("cached ValidateAPIKey failed: %v", err)
	}
	if second != first {
		t.Fatalf("cached principal = %+v, want %+v", second, first)
	}
}

// The key cache is bounded by keyCacheMax and evicts the least recently used
// entry, not the whole cache: a burst past the cap must not leave one entry
// behind (plan v15 H8).
func TestKeyCacheLRUEvictsOldest(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	raw := func(i int) string { return "sk-goga-lru-key-" + strconv.Itoa(i) + "-0123456789" }
	// Seed rows directly; the raw key's sha-256 is what the cache looks up.
	for i := 0; i <= keyCacheMax+1; i++ {
		sum := sha256.Sum256([]byte(raw(i)))
		if _, err := s.db.Exec(
			`INSERT INTO api_keys(user_id, key_hash, key_prefix, status, created_at) VALUES(?, ?, ?, 'active', ?)`,
			u.ID, hex.EncodeToString(sum[:]), raw(i)[:12], "2026-01-01T00:00:00.000Z"); err != nil {
			t.Fatal(err)
		}
	}
	// keyCacheMax+1 validations fill the cache and evict the oldest (key 0).
	for i := 0; i <= keyCacheMax; i++ {
		if _, err := s.ValidateAPIKey(ctx, raw(i)); err != nil {
			t.Fatalf("ValidateAPIKey(%d): %v", i, err)
		}
	}
	s.keyMu.RLock()
	n := len(s.keyCache)
	_, kept0 := s.keyCache[sha256.Sum256([]byte(raw(0)))]
	_, kept1 := s.keyCache[sha256.Sum256([]byte(raw(1)))]
	s.keyMu.RUnlock()
	if n != keyCacheMax {
		t.Fatalf("key cache holds %d entries, want %d (old code cleared it to 1)", n, keyCacheMax)
	}
	if kept0 {
		t.Fatalf("oldest key 0 was not evicted")
	}
	if !kept1 {
		t.Fatalf("key 1 missing from cache")
	}
	// Re-validating key 1 (a hit) makes it the most recent, so the next insert
	// evicts key 2 instead of key 1.
	if _, err := s.ValidateAPIKey(ctx, raw(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidateAPIKey(ctx, raw(keyCacheMax+1)); err != nil {
		t.Fatal(err)
	}
	s.keyMu.RLock()
	_, kept1After := s.keyCache[sha256.Sum256([]byte(raw(1)))]
	_, kept2After := s.keyCache[sha256.Sum256([]byte(raw(2)))]
	_, keptNew := s.keyCache[sha256.Sum256([]byte(raw(keyCacheMax+1)))]
	s.keyMu.RUnlock()
	if !kept1After || kept2After || !keptNew {
		t.Fatalf("LRU eviction wrong: key1=%v key2=%v new=%v, want key1 and new kept, key2 evicted",
			kept1After, kept2After, keptNew)
	}
}

// Revoking a key drops it from the cache, so the next validation sees the
// revocation at once (plan v14 G5, P2: writes invalidate explicitly).
func TestValidateAPIKeyCacheInvalidatedOnRevoke(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	issued, err := s.IssueAPIKey(ctx, u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidateAPIKey(ctx, issued.APIKey); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAPIKey(ctx, issued.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidateAPIKey(ctx, issued.APIKey); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("revoked key after cache: %v, want ErrKeyRevoked", err)
	}
}

func TestValidateAPIKeyErrors(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()

	if _, err := s.ValidateAPIKey(ctx, "sk-goga-unknown"); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("unknown key: %v, want ErrInvalidKey", err)
	}

	// Expiry is enforced at validation, not insert (schema comment): a key
	// that lapses after issue must be rejected.
	expired, err := s.IssueAPIKey(ctx, u.ID, time.Now().Add(time.Minute).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE api_keys SET expires_at = ? WHERE id = ?`,
		time.Now().Add(-time.Minute).UTC().Format("2006-01-02T15:04:05.000Z"), expired.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidateAPIKey(ctx, expired.APIKey); !errors.Is(err, ErrKeyExpired) {
		t.Errorf("expired key: %v, want ErrKeyExpired", err)
	}

	revoked, err := s.IssueAPIKey(ctx, u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAPIKey(ctx, revoked.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidateAPIKey(ctx, revoked.APIKey); !errors.Is(err, ErrKeyRevoked) {
		t.Errorf("revoked key: %v, want ErrKeyRevoked", err)
	}
}

// Soft delete: a deactivated user's key is not a valid principal.
func TestValidateAPIKeyRejectsInactiveUser(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	issued, err := s.IssueAPIKey(context.Background(), u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE users SET is_active = 0 WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidateAPIKey(context.Background(), issued.APIKey); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("inactive user key: %v, want ErrInvalidKey", err)
	}
}

// O6: revoke is one-way and idempotent; the row and its history stay.
func TestRevokeIdempotent(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	issued, err := s.IssueAPIKey(context.Background(), u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.RevokeAPIKey(ctx, issued.ID); err != nil {
		t.Fatalf("first revoke: %v", err)
	}
	if err := s.RevokeAPIKey(ctx, issued.ID); err != nil {
		t.Fatalf("second revoke must be 204-equivalent nil: %v", err)
	}
	var status string
	var revokedAt *string
	if err := s.db.QueryRow(`SELECT status, revoked_at FROM api_keys WHERE id = ?`, issued.ID).Scan(&status, &revokedAt); err != nil {
		t.Fatal(err)
	}
	if status != "revoked" || revokedAt == nil {
		t.Fatalf("status=%q revoked_at=%v, want revoked + set", status, revokedAt)
	}

	// One-way: nothing in the API can revive it, and the CHECK forbids it.
	if _, err := s.db.Exec(`UPDATE api_keys SET status = 'active' WHERE id = ?`, issued.ID); err == nil {
		t.Fatal("DB allowed active with revoked_at set")
	}
}

func TestRevokeUnknownKey(t *testing.T) {
	s := newStore(t)
	if err := s.RevokeAPIKey(context.Background(), 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke unknown: %v, want ErrNotFound", err)
	}
}

func TestIssueForUnknownUser(t *testing.T) {
	s := newStore(t)
	if _, err := s.IssueAPIKey(context.Background(), 42, future()); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("issue for unknown user: %v, want ErrUserNotFound", err)
	}
}

// SQLite failure is a store outage (503), not an invalid key (401).
func TestValidateStoreUnavailable(t *testing.T) {
	db := platformtest.OpenDB(t)
	s := New(db)
	db.Close()
	// Well-formed key so the lookup (not the format check) hits the dead DB.
	if _, err := s.ValidateAPIKey(context.Background(), "sk-goga-0123456789ABCDEFGHIJ"); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("closed db: %v, want ErrStoreUnavailable", err)
	}
}

// Duplicate email surfaces a conflict the console maps to 409 (ADR-6: users
// carry no IdP identity).
func TestCreateUserConflict(t *testing.T) {
	s := newStore(t)
	mustUser(t, s)
	if _, err := s.CreateUser(context.Background(), "dev@example.com", "Again"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate email: %v, want ErrConflict", err)
	}
}

// Listing never exposes the key material, only prefix and metadata.
func TestListAPIKeys(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	if _, err := s.IssueAPIKey(context.Background(), u.ID, future()); err != nil {
		t.Fatal(err)
	}
	keys, err := s.ListAPIKeys(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 {
		t.Fatalf("keys = %d, want 1", len(keys))
	}
	if len(keys[0].APIKeyPrefix) != 12 || keys[0].Status != "active" {
		t.Fatalf("view = %+v", keys[0])
	}
}

// Admin is an allowlist row (ADR-7): seeded email only, google_sub NULL
// until the first successful Google sign-in binds it.
func TestAdminAllowlistBindGoogleSub(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if err := s.db.SeedAdmin(ctx, "Admin@Example.com"); err != nil {
		t.Fatal(err)
	}
	a, err := s.GetAdminByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatalf("GetAdminByEmail: %v", err)
	}
	if a.Email != "admin@example.com" || a.GoogleSub != nil {
		t.Fatalf("seeded admin = %+v, want email + nil google_sub", a)
	}

	// First bind stores the sub.
	if err := s.BindGoogleSub(ctx, a.ID, "google-sub-1"); err != nil {
		t.Fatalf("BindGoogleSub: %v", err)
	}
	got, err := s.GetAdminByGoogleSub(ctx, "google-sub-1")
	if err != nil || got.ID != a.ID {
		t.Fatalf("GetAdminByGoogleSub = %+v, %v", got, err)
	}
	// Idempotent: same sub again is a no-op.
	if err := s.BindGoogleSub(ctx, a.ID, "google-sub-1"); err != nil {
		t.Fatalf("BindGoogleSub idempotent: %v", err)
	}
	// Same admin, different sub: conflict.
	if err := s.BindGoogleSub(ctx, a.ID, "google-sub-2"); !errors.Is(err, ErrConflict) {
		t.Fatalf("rebind to other sub = %v, want ErrConflict", err)
	}
	// Another admin cannot take a bound sub.
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO admins(email, created_at, updated_at) VALUES ('other@example.com','2026-12-26T00:00:00Z','2026-12-26T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	other, _ := s.GetAdminByEmail(ctx, "other@example.com")
	if err := s.BindGoogleSub(ctx, other.ID, "google-sub-1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("sub already bound to another admin = %v, want ErrConflict", err)
	}
	// Unknown admin is ErrUserNotFound.
	if err := s.BindGoogleSub(ctx, 999, "google-sub-9"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("unknown admin = %v, want ErrUserNotFound", err)
	}
}

// Schema v3 stores an allowlist only: admins has exactly id, email,
// google_sub, created_at, updated_at (ADR-7).
func TestAdminHasNoPasswordStorage(t *testing.T) {
	s := newStore(t)
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info('admins') ORDER BY cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"id", "email", "google_sub", "created_at", "updated_at"}
	if strings.Join(cols, ",") != strings.Join(want, ",") {
		t.Fatalf("admins columns = %v, want %v (ADR-7: allowlist + google_sub only)", cols, want)
	}
}

// --- Virtual keys (ADR-10, schema v6) -------------------------------------

// CreateVirtualKey stores only the hash, returns the plaintext once, accepts
// expires_at nil (= Never), and persists grants in both grant tables in one
// transaction.
func TestVirtualKeyCreateStoresHashOnly(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID,
		Name:   "Claude Code — laptop",
		Scope: VirtualKeyScopeInput{
			ProviderModelIDs: []int64{7, 8},
			RuleIDs:          []int64{3},
		},
		Limits: VirtualKeyLimitsInput{
			MaxTokens: int64Ptr(1000000), MaxTokensPeriod: strPtr("1m"),
		},
		AllowedIPs: []string{"203.0.113.24", "198.51.100.0/24"},
	})
	if err != nil {
		t.Fatalf("CreateVirtualKey: %v", err)
	}
	key := issued.APIKey
	if !strings.HasPrefix(key, "sk-goga-") || issued.APIKeyPrefix != key[:12] {
		t.Fatalf("issued = %+v", issued)
	}
	if issued.UserID != u.ID || issued.Name != "Claude Code — laptop" {
		t.Fatalf("issued = %+v", issued)
	}
	if issued.ExpiresAt != nil {
		t.Fatalf("expires_at = %v, want nil (Never)", issued.ExpiresAt)
	}

	// Only the hash is stored; the plaintext never appears in any column.
	sum := sha256.Sum256([]byte(key))
	wantHash := hex.EncodeToString(sum[:])
	var hash string
	var exp *string
	if err := s.db.QueryRow(`SELECT key_hash, expires_at FROM api_keys WHERE id = ?`, issued.ID).Scan(&hash, &exp); err != nil {
		t.Fatal(err)
	}
	if hash != wantHash {
		t.Fatalf("stored hash = %q, want %q", hash, wantHash)
	}
	if exp != nil {
		t.Fatalf("stored expires_at = %v, want NULL", *exp)
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_keys WHERE key_hash = ? OR key_prefix = ? OR name = ?`, key, key, key); n != 0 {
		t.Fatalf("plaintext key leaked into api_keys")
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_key_provider_models WHERE api_key_id = ?`, issued.ID); n != 2 {
		t.Fatalf("provider model grants = %d, want 2", n)
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_key_routing_rules WHERE api_key_id = ?`, issued.ID); n != 1 {
		t.Fatalf("rule grants = %d, want 1", n)
	}

	// The key validates with zero ExpiresAt (Never).
	p, err := s.ValidateAPIKey(ctx, key)
	if err != nil {
		t.Fatalf("ValidateAPIKey: %v", err)
	}
	if p.UserID != u.ID || p.APIKeyID != issued.ID || !p.ExpiresAt.IsZero() {
		t.Fatalf("principal = %+v, want user %d key %d zero expiry", p, u.ID, issued.ID)
	}

	// List/get never return the plaintext.
	page, err := s.ListVirtualKeys(ctx, 1, 10)
	if err != nil {
		t.Fatalf("ListVirtualKeys: %v", err)
	}
	if page.Total != 1 || len(page.VirtualKeys) != 1 || page.VirtualKeys[0].ID != issued.ID {
		t.Fatalf("page = %+v", page)
	}
	v0 := page.VirtualKeys[0]
	if v0.Name != "Claude Code — laptop" || v0.ExpiresAt != nil || v0.Status != "active" {
		t.Fatalf("view = %+v", v0)
	}
	if len(v0.Scope.ProviderModelIDs) != 2 || len(v0.Scope.RuleIDs) != 1 {
		t.Fatalf("view grants = %+v", v0.Scope)
	}
	got, err := s.GetVirtualKey(ctx, issued.ID)
	if err != nil {
		t.Fatalf("GetVirtualKey: %v", err)
	}
	if got.Name != "Claude Code — laptop" || got.APIKeyPrefix != key[:12] {
		t.Fatalf("got = %+v", got)
	}
	raw, _ := json.Marshal(page)
	if strings.Contains(string(raw), key) {
		t.Fatalf("list leaked plaintext key: %s", raw)
	}
}

// UpdateVirtualKey is a full replace of name/expiry/limits/ips/grants in one
// transaction; a revoked key cannot be changed (ErrValidation with the
// contract message); unknown id is ErrNotFound.
func TestVirtualKeyUpdateFullReplace(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID, Name: "first",
		Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{1, 2}, RuleIDs: []int64{1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	exp := future()
	upd, err := s.UpdateVirtualKey(ctx, issued.ID, VirtualKeyInput{
		Name:      "second",
		ExpiresAt: &exp,
		Scope:     VirtualKeyScopeInput{ProviderModelIDs: []int64{2}, RuleIDs: []int64{4, 5}},
		Limits: VirtualKeyLimitsInput{
			MaxTokens: int64Ptr(500), MaxTokensPeriod: strPtr("1d"),
			MaxRequests: int64Ptr(120), MaxRequestsPeriod: strPtr("1m"),
		},
		AllowedIPs: []string{"10.0.0.0/8"},
	})
	if err != nil {
		t.Fatalf("UpdateVirtualKey: %v", err)
	}
	if upd.Name != "second" || upd.ExpiresAt == nil || !upd.ExpiresAt.Equal(exp.UTC().Truncate(time.Second)) {
		t.Fatalf("updated = %+v", upd)
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_key_provider_models WHERE api_key_id = ?`, issued.ID); n != 1 {
		t.Fatalf("provider model grants after update = %d, want 1", n)
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_key_routing_rules WHERE api_key_id = ?`, issued.ID); n != 2 {
		t.Fatalf("rule grants after update = %d, want 2", n)
	}
	if len(upd.Scope.ProviderModelIDs) != 1 || upd.Scope.ProviderModelIDs[0] != 2 || len(upd.Scope.RuleIDs) != 2 {
		t.Fatalf("updated grants = %+v", upd.Scope)
	}
	if len(upd.AllowedIPs) != 1 || upd.AllowedIPs[0] != "10.0.0.0/8" {
		t.Fatalf("updated allowed ips = %v", upd.AllowedIPs)
	}
	if upd.Limits.MaxTokens == nil || *upd.Limits.MaxTokens != 500 || upd.Limits.MaxTokensPeriod == nil || *upd.Limits.MaxTokensPeriod != "1d" {
		t.Fatalf("updated limits = %+v", upd.Limits)
	}
	if upd.Limits.MaxIPs != nil {
		t.Fatalf("max_ips = %v, want nil (unlimited)", *upd.Limits.MaxIPs)
	}

	// The secret never changes and is never returned.
	if _, err := s.ValidateAPIKey(ctx, issued.APIKey); err != nil {
		t.Fatalf("key stopped validating after update: %v", err)
	}

	// Revoked keys cannot be changed.
	if err := s.RevokeVirtualKey(ctx, issued.ID); err != nil {
		t.Fatalf("RevokeVirtualKey: %v", err)
	}
	if _, err := s.UpdateVirtualKey(ctx, issued.ID, VirtualKeyInput{
		Name: "third", Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{1}},
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("update revoked = %v, want ErrValidation", err)
	} else if !strings.Contains(err.Error(), "Revoked keys cannot be changed.") {
		t.Fatalf("update revoked message = %q", err.Error())
	}

	if _, err := s.UpdateVirtualKey(ctx, 999, VirtualKeyInput{
		Name: "x", Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{1}},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update unknown = %v, want ErrNotFound", err)
	}
}

// Validation: name 1..64, scope at least one grant, allowed IPs valid and
// ≤ 256, limits and periods are complete pairs from the nine period codes.
func TestVirtualKeyValidation(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	validScope := VirtualKeyScopeInput{ProviderModelIDs: []int64{1}}

	cases := []struct {
		name string
		in   VirtualKeyInput
	}{
		{"empty name", VirtualKeyInput{UserID: u.ID, Name: "", Scope: validScope}},
		{"name too long", VirtualKeyInput{UserID: u.ID, Name: strings.Repeat("a", 65), Scope: validScope}},
		{"empty scope", VirtualKeyInput{UserID: u.ID, Name: "k"}},
		{"past expiry", VirtualKeyInput{UserID: u.ID, Name: "k", ExpiresAt: timePtr(time.Now().Add(-time.Hour)), Scope: validScope}},
		{"limit without period", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, Limits: VirtualKeyLimitsInput{MaxTokens: int64Ptr(10)}}},
		{"period without limit", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, Limits: VirtualKeyLimitsInput{MaxTokensPeriod: strPtr("1m")}}},
		{"zero limit", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, Limits: VirtualKeyLimitsInput{MaxRequests: int64Ptr(0), MaxRequestsPeriod: strPtr("1m")}}},
		{"negative limit", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, Limits: VirtualKeyLimitsInput{MaxIPs: int64Ptr(-1), MaxIPsPeriod: strPtr("1m")}}},
		{"bad period", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, Limits: VirtualKeyLimitsInput{MaxTokens: int64Ptr(1), MaxTokensPeriod: strPtr("2m")}}},
		{"bad ip", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, AllowedIPs: []string{"not-an-ip"}}},
		{"partial cidr ip", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, AllowedIPs: []string{"10.0.0.0/99"}}},
		{"too many ips", VirtualKeyInput{UserID: u.ID, Name: "k", Scope: validScope, AllowedIPs: repeatIPs(257)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.CreateVirtualKey(ctx, tc.in); !errors.Is(err, ErrValidation) {
				t.Fatalf("CreateVirtualKey = %v, want ErrValidation", err)
			}
		})
	}

	// Unknown user is ErrUserNotFound.
	if _, err := s.CreateVirtualKey(ctx, VirtualKeyInput{UserID: 999, Name: "k", Scope: validScope}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("unknown user = %v, want ErrUserNotFound", err)
	}

	// Every one of the nine periods is accepted.
	for _, period := range []string{"1m", "5m", "15m", "30m", "1h", "6h", "1d", "7d", "30d"} {
		_, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
			UserID: u.ID, Name: "k-" + period, Scope: validScope,
			Limits: VirtualKeyLimitsInput{MaxTokens: int64Ptr(10), MaxTokensPeriod: strPtr(period)},
		})
		if err != nil {
			t.Fatalf("period %q rejected: %v", period, err)
		}
	}

	// Pagination bounds.
	if _, err := s.ListVirtualKeys(ctx, 0, 10); !errors.Is(err, ErrValidation) {
		t.Fatalf("page 0 = %v, want ErrValidation", err)
	}
	if _, err := s.ListVirtualKeys(ctx, 1, 101); !errors.Is(err, ErrValidation) {
		t.Fatalf("page_size 101 = %v, want ErrValidation", err)
	}
}

// VirtualKeyPolicy is cached per key id, invalidated on every write, and
// reports the restrictive scope, limits and parsed allowed-IP prefixes. A key
// with no grants is unrestricted.
func TestVirtualKeyPolicyCacheInvalidation(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()

	// Legacy key: no grants -> unrestricted.
	legacy, err := s.IssueAPIKey(ctx, u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	pol, err := s.VirtualKeyPolicy(ctx, legacy.ID)
	if err != nil {
		t.Fatalf("legacy policy: %v", err)
	}
	if pol.Scope.Restricted || len(pol.Scope.ProviderModelIDs) != 0 || len(pol.Scope.RuleIDs) != 0 {
		t.Fatalf("legacy policy = %+v, want unrestricted", pol)
	}
	if len(pol.AllowedIPs) != 0 || pol.Limits.MaxTokens != nil {
		t.Fatalf("legacy policy limits/ips = %+v", pol)
	}

	// Create a scoped key and check the policy contents.
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID, Name: "scoped",
		Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{2}, RuleIDs: []int64{9}},
		Limits: VirtualKeyLimitsInput{
			MaxRequests: int64Ptr(2), MaxRequestsPeriod: strPtr("1m"),
		},
		AllowedIPs: []string{"203.0.113.24", "198.51.100.0/24"},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := issued.ID
	pol, err = s.VirtualKeyPolicy(ctx, id)
	if err != nil {
		t.Fatalf("scoped policy: %v", err)
	}
	if !pol.Scope.Restricted || len(pol.Scope.ProviderModelIDs) != 1 || pol.Scope.ProviderModelIDs[0] != 2 ||
		len(pol.Scope.RuleIDs) != 1 || pol.Scope.RuleIDs[0] != 9 {
		t.Fatalf("scope = %+v", pol.Scope)
	}
	if pol.Limits.MaxRequests == nil || *pol.Limits.MaxRequests != 2 || pol.Limits.MaxRequestsPeriod == nil || *pol.Limits.MaxRequestsPeriod != "1m" {
		t.Fatalf("limits = %+v", pol.Limits)
	}
	if len(pol.AllowedIPs) != 2 {
		t.Fatalf("allowed ips = %+v", pol.AllowedIPs)
	}
	if pol.AllowedIPs[0].String() != "203.0.113.24/32" || pol.AllowedIPs[1].String() != "198.51.100.0/24" {
		t.Fatalf("allowed ips = %+v", pol.AllowedIPs)
	}

	// Second lookup returns the cached value (same content).
	pol2, err := s.VirtualKeyPolicy(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !pol2.Scope.Restricted || len(pol2.Scope.ProviderModelIDs) != 1 || pol2.Scope.ProviderModelIDs[0] != 2 {
		t.Fatalf("cached policy = %+v", pol2)
	}

	// InvalidatePolicies forces a reload: an update is visible on the next read.
	s.InvalidatePolicies()
	if _, err := s.UpdateVirtualKey(ctx, id, VirtualKeyInput{
		Name:  "scoped",
		Scope: VirtualKeyScopeInput{RuleIDs: []int64{11}},
	}); err != nil {
		t.Fatal(err)
	}
	pol3, err := s.VirtualKeyPolicy(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !pol3.Scope.Restricted || len(pol3.Scope.ProviderModelIDs) != 0 ||
		len(pol3.Scope.RuleIDs) != 1 || pol3.Scope.RuleIDs[0] != 11 {
		t.Fatalf("policy after update = %+v", pol3.Scope)
	}
	if pol3.Limits.MaxRequests != nil || len(pol3.AllowedIPs) != 0 {
		t.Fatalf("policy after update kept old limits/ips: %+v", pol3)
	}

	// Unknown key id is ErrNotFound.
	if _, err := s.VirtualKeyPolicy(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown policy = %v, want ErrNotFound", err)
	}
}

// G11: a stored allowed_ips_json row that is not valid JSON, or holds an entry
// that is not an IP or CIDR, is rejected when the policy loads (ErrStoreUnavailable)
// instead of becoming a policy that matches nothing.
func TestVirtualKeyAllowedIPsLoadInvalid(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	issued, err := s.IssueAPIKey(ctx, u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		raw  string
	}{
		{"not json", "not-json"},
		{"not an array of strings", `{"a":1}`},
		{"bad ip", `["203.0.113.1","not-an-ip"]`},
		{"bad cidr", `["203.0.113.0/99"]`},
		{"empty entry", `[""]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.db.Exec(`UPDATE api_keys SET allowed_ips_json = ? WHERE id = ?`, c.raw, issued.ID); err != nil {
				t.Fatal(err)
			}
			s.InvalidatePolicies()
			if _, err := s.VirtualKeyPolicy(ctx, issued.ID); !errors.Is(err, ErrStoreUnavailable) {
				t.Fatalf("VirtualKeyPolicy error = %v, want ErrStoreUnavailable", err)
			}
			if _, err := s.GetVirtualKey(ctx, issued.ID); !errors.Is(err, ErrStoreUnavailable) {
				t.Fatalf("GetVirtualKey error = %v, want ErrStoreUnavailable", err)
			}
		})
	}
}

// G11: the same row with valid entries loads on both paths.
func TestVirtualKeyAllowedIPsLoadValid(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	issued, err := s.IssueAPIKey(ctx, u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE api_keys SET allowed_ips_json = ? WHERE id = ?`,
		`["203.0.113.24","198.51.100.0/24"]`, issued.ID); err != nil {
		t.Fatal(err)
	}
	s.InvalidatePolicies()
	pol, err := s.VirtualKeyPolicy(ctx, issued.ID)
	if err != nil {
		t.Fatalf("VirtualKeyPolicy: %v", err)
	}
	if len(pol.AllowedIPs) != 2 || pol.AllowedIPs[0].String() != "203.0.113.24/32" || pol.AllowedIPs[1].String() != "198.51.100.0/24" {
		t.Fatalf("allowed ips = %+v", pol.AllowedIPs)
	}
	view, err := s.GetVirtualKey(ctx, issued.ID)
	if err != nil {
		t.Fatalf("GetVirtualKey: %v", err)
	}
	if len(view.AllowedIPs) != 2 || view.AllowedIPs[0] != "203.0.113.24" || view.AllowedIPs[1] != "198.51.100.0/24" {
		t.Fatalf("view allowed ips = %+v", view.AllowedIPs)
	}
}

// plan v14 G9: a cache hit returns the shared policy without cloning it, so
// the cost is one map lookup regardless of the grant count.
func BenchmarkVirtualKeyPolicyHit(b *testing.B) {
	t := &testing.T{}
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	ids := make([]int64, 0, 100)
	for i := range 100 {
		ids = append(ids, int64(i+1))
	}
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID, Name: "bench",
		Scope: VirtualKeyScopeInput{ProviderModelIDs: ids, RuleIDs: ids},
		Limits: VirtualKeyLimitsInput{
			MaxRequests: int64Ptr(2), MaxRequestsPeriod: strPtr("1m"),
		},
		AllowedIPs: []string{"203.0.113.24", "198.51.100.0/24"},
	})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.VirtualKeyPolicy(ctx, issued.ID); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := s.VirtualKeyPolicy(ctx, issued.ID); err != nil {
			b.Fatal(err)
		}
	}
}

// RevokeVirtualKey is idempotent, soft (row and grants stay), and makes
// ValidateAPIKey reject the key.
func TestVirtualKeyRevoke(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID, Name: "to-revoke",
		Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := issued.ID
	if err := s.RevokeVirtualKey(ctx, id); err != nil {
		t.Fatalf("RevokeVirtualKey: %v", err)
	}
	if err := s.RevokeVirtualKey(ctx, id); err != nil {
		t.Fatalf("second RevokeVirtualKey must be idempotent: %v", err)
	}
	if _, err := s.ValidateAPIKey(ctx, issued.APIKey); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("revoked virtual key = %v, want ErrKeyRevoked", err)
	}
	got, err := s.GetVirtualKey(ctx, id)
	if err != nil {
		t.Fatalf("GetVirtualKey after revoke: %v", err)
	}
	if got.Status != "revoked" || got.RevokedAt == nil {
		t.Fatalf("revoked view = %+v", got)
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_key_provider_models WHERE api_key_id = ?`, id); n != 1 {
		t.Fatalf("grants after revoke = %d, want 1 (grants stay)", n)
	}
	if err := s.RevokeVirtualKey(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke unknown = %v, want ErrNotFound", err)
	}
}

// CreateVirtualKey with UserID 0 creates an internal user
// virtual-key+<uuid>@goga.local and issues the key under it.
func TestVirtualKeyCreateAutoUser(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		Name:  "auto",
		Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{1}},
	})
	if err != nil {
		t.Fatalf("CreateVirtualKey: %v", err)
	}
	if issued.UserID == 0 {
		t.Fatalf("issued = %+v", issued)
	}
	var email string
	if err := s.db.QueryRow(`SELECT email FROM users WHERE id = ?`, issued.UserID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(email, "virtual-key+") || !strings.HasSuffix(email, "@goga.local") {
		t.Fatalf("auto user email = %q", email)
	}
}

// IssueAPIKey (O5 legacy path) still works, leaves name at the schema default
// and fills updated_at.
func TestIssueAPIKeyLegacyStillWorks(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	issued, err := s.IssueAPIKey(context.Background(), u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	var name string
	var updated *string
	if err := s.db.QueryRow(`SELECT name, updated_at FROM api_keys WHERE id = ?`, issued.ID).Scan(&name, &updated); err != nil {
		t.Fatal(err)
	}
	if name != "key" || updated == nil {
		t.Fatalf("legacy key name=%q updated_at=%v", name, updated)
	}
}

func count2(t *testing.T, s *Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func int64Ptr(v int64) *int64        { return &v }
func strPtr(v string) *string        { return &v }
func timePtr(t time.Time) *time.Time { return &t }
func repeatIPs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "10.0.0.1"
	}
	return out
}

// The in-memory policy cache is bounded: loading more distinct keys than the
// cap keeps at most the cap entries (oldest evicted).
func TestVirtualKeyPolicyCacheBounded(t *testing.T) {
	s := newStore(t)
	u := mustUser(t, s)
	ctx := context.Background()
	iss, err := s.IssueAPIKey(ctx, u.ID, future())
	if err != nil {
		t.Fatal(err)
	}
	// Seed 1024 api_keys rows directly (cheap) so each policy load is a miss.
	for i := 0; i < 1024; i++ {
		suffix := strconv.Itoa(i)
		if _, err := s.db.Exec(
			`INSERT INTO api_keys(user_id, key_hash, key_prefix, status, created_at) VALUES(?, ?, ?, 'active', ?)`,
			u.ID, "hash-"+suffix, "sk-goga-x"+suffix, "2026-01-01T00:00:00.000Z"); err != nil {
			t.Fatal(err)
		}
	}
	var ids []int64
	rows, err := s.db.Query(`SELECT id FROM api_keys ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) != 1025 {
		t.Fatalf("seeded %d keys, want 1025", len(ids))
	}
	for _, id := range ids {
		if _, err := s.VirtualKeyPolicy(ctx, id); err != nil {
			t.Fatalf("VirtualKeyPolicy(%d): %v", id, err)
		}
	}
	s.polMu.RLock()
	n := len(s.policies)
	_, oldestKept := s.policies[iss.ID]
	_, newestKept := s.policies[ids[1024]]
	s.polMu.RUnlock()
	if n > 1024 {
		t.Fatalf("policy cache grew to %d entries, want <= 1024", n)
	}
	if oldestKept {
		t.Fatalf("oldest key %d should have been evicted", iss.ID)
	}
	if !newestKept {
		t.Fatalf("newest key %d missing from cache", ids[1024])
	}
}

// A policy hit still updates the LRU order: touching an older key moves it to
// the most-recent end, so the next eviction drops a different key (plan v15
// H12 keeps this behaviour while skipping the write lock for the newest).
func TestVirtualKeyPolicyHitRefreshesOrder(t *testing.T) {
	s := newStore(t)
	s.polMu.Lock()
	for i := range policyCacheMax {
		s.putPolicyLocked(0, int64(i+1), VirtualKeyPolicy{Name: "k" + strconv.Itoa(i)})
	}
	s.polMu.Unlock()
	ctx := context.Background()
	// Hit the oldest key (1): it must move to the most-recent end.
	if _, err := s.VirtualKeyPolicy(ctx, 1); err != nil {
		t.Fatal(err)
	}
	s.polMu.RLock()
	last := s.policyOrder[len(s.policyOrder)-1]
	s.polMu.RUnlock()
	if last != 1 {
		t.Fatalf("most recent = %d, want 1 after a hit", last)
	}
	// Filling one more entry evicts key 2, not key 1.
	s.polMu.Lock()
	s.putPolicyLocked(0, policyCacheMax+1, VirtualKeyPolicy{Name: "new"})
	_, kept1 := s.policies[1]
	_, kept2 := s.policies[2]
	s.polMu.Unlock()
	if !kept1 || kept2 {
		t.Fatalf("after hit: key1=%v key2=%v, want key1 kept and key2 evicted", kept1, kept2)
	}
}

// E2: two concurrent misses on the same key both insert; the second insert
// must not duplicate the LRU id, which would make one eviction wipe the cache.
func TestVirtualKeyPolicyCacheOrderStaysUnique(t *testing.T) {
	s := newStore(t)
	s.polMu.Lock()
	for i := range policyCacheMax {
		id := int64(i + 1)
		s.putPolicyLocked(0, id, VirtualKeyPolicy{Name: "k" + strconv.Itoa(i)})
	}
	gen := s.polGen
	// Two goroutines that both missed and both load the same key.
	s.putPolicyLocked(gen, 1, VirtualKeyPolicy{Name: "dup"})
	s.putPolicyLocked(gen, 1, VirtualKeyPolicy{Name: "dup"})
	n := len(s.policies)
	orderLen := len(s.policyOrder)
	dupInOrder := 0
	for _, id := range s.policyOrder {
		if id == 1 {
			dupInOrder++
		}
	}
	s.polMu.Unlock()
	if dupInOrder != 1 {
		t.Fatalf("key 1 appears %d times in policyOrder, want 1", dupInOrder)
	}
	if n < policyCacheMax-1 {
		t.Fatalf("cache shrank to %d entries, want >= %d", n, policyCacheMax-1)
	}
	if orderLen != n {
		t.Fatalf("policyOrder has %d entries for %d cached keys", orderLen, n)
	}
}

// ListUsers returns exactly the rows GetUser returns, one per user, in id order.
func TestListUsersMatchesGetUser(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	for _, email := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		if _, err := s.CreateUser(ctx, email, "User "+email); err != nil {
			t.Fatal(err)
		}
	}
	users, err := s.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 3 {
		t.Fatalf("ListUsers = %d, want 3", len(users))
	}
	for i, u := range users {
		got, err := s.GetUser(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != u.ID || got.Email != u.Email || got.IsActive != u.IsActive ||
			!got.CreatedAt.Equal(u.CreatedAt) || !got.UpdatedAt.Equal(u.UpdatedAt) ||
			(got.Name == nil) != (u.Name == nil) {
			t.Fatalf("ListUsers[%d] = %+v, GetUser = %+v", i, u, got)
		}
		if i > 0 && users[i-1].ID >= u.ID {
			t.Fatalf("users not ordered by id: %+v", users)
		}
	}
}

// K12: insertGrants writes every row of a grant table in one statement, so a
// key with 20 grants costs two INSERTs, not twenty.
func TestInsertGrantsBatch(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	s := New(db)
	u := mustUser(t, s)
	ctx := context.Background()

	pmIDs := make([]int64, 20)
	for i := range pmIDs {
		pmIDs[i] = int64(i + 1)
	}
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID,
		Name:   "batch",
		Scope:  VirtualKeyScopeInput{ProviderModelIDs: pmIDs},
	})
	if err != nil {
		t.Fatalf("CreateVirtualKey: %v", err)
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_key_provider_models WHERE api_key_id = ?`, issued.ID); n != 20 {
		t.Fatalf("grant rows = %d, want 20", n)
	}

	// Two grant tables, two statements: a fresh key gets its rows back.
	fresh, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID, Name: "fresh",
		Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{1}},
	})
	if err != nil {
		t.Fatalf("CreateVirtualKey fresh: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM api_key_provider_models WHERE api_key_id = ?`, fresh.ID); err != nil {
		t.Fatal(err)
	}
	before := db.QueryCount()
	if err := insertGrants(ctx, func(ctx context.Context, q string, args ...any) error {
		_, err := s.db.ExecContext(ctx, q, args...)
		return err
	}, fresh.ID, VirtualKeyScopeInput{ProviderModelIDs: pmIDs, RuleIDs: []int64{1}}); err != nil {
		t.Fatalf("insertGrants: %v", err)
	}
	if used := db.QueryCount() - before; used != 2 {
		t.Fatalf("insertGrants for two tables ran %d statements, want 2", used)
	}
	if n := count2(t, s, `SELECT COUNT(*) FROM api_key_provider_models WHERE api_key_id = ?`, fresh.ID); n != 20 {
		t.Fatalf("fresh grant rows = %d, want 20", n)
	}
}

// K3: listing a page of keys costs a fixed number of statements, not one or
// two per key: count + page + one grant query per grant table.
// K12: creating a key costs a fixed number of statements and reads nothing
// back: the view is built from the input, so the response needs no SELECT
// after the INSERTs.
func TestVirtualKeyCreateQueryCount(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	s := New(db)
	u := mustUser(t, s)
	ctx := context.Background()

	before := db.QueryCount()
	issued, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
		UserID: u.ID,
		Name:   "counted",
		Scope:  VirtualKeyScopeInput{ProviderModelIDs: []int64{1, 2}, RuleIDs: []int64{3}},
	})
	if err != nil {
		t.Fatalf("CreateVirtualKey: %v", err)
	}
	if used := db.QueryCount() - before; used > 4 {
		t.Fatalf("CreateVirtualKey ran %d statements, want <= 4 (create + two grant batches)", used)
	}
	if issued.Name != "counted" || len(issued.Scope.ProviderModelIDs) != 2 || len(issued.Scope.RuleIDs) != 1 {
		t.Fatalf("issued = %+v", issued)
	}
	if issued.ExpiresAt != nil || issued.Status != "active" || issued.APIKeyPrefix == "" {
		t.Fatalf("issued = %+v", issued)
	}
}

func TestListVirtualKeysQueryCount(t *testing.T) {
	db := platformtest.OpenCountingDB(t)
	s := New(db)
	u := mustUser(t, s)
	ctx := context.Background()
	for i := range 10 {
		if _, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
			UserID: u.ID,
			Name:   "key-" + strconv.Itoa(i),
			Scope:  VirtualKeyScopeInput{ProviderModelIDs: []int64{1, 2}, RuleIDs: []int64{3}},
		}); err != nil {
			t.Fatalf("CreateVirtualKey: %v", err)
		}
	}

	before := db.QueryCount()
	page, err := s.ListVirtualKeys(ctx, 1, 10)
	if err != nil {
		t.Fatalf("ListVirtualKeys: %v", err)
	}
	used := db.QueryCount() - before
	if used > 4 {
		t.Fatalf("ListVirtualKeys ran %d statements for 10 keys, want <= 4", used)
	}
	if len(page.VirtualKeys) != 10 {
		t.Fatalf("keys = %d, want 10", len(page.VirtualKeys))
	}
	for _, kv := range page.VirtualKeys {
		if len(kv.Scope.ProviderModelIDs) != 2 || len(kv.Scope.RuleIDs) != 1 {
			t.Fatalf("key %d grants = %+v, want 2 models + 1 rule", kv.ID, kv.Scope)
		}
	}
}

// VirtualKeyNames resolves a batch of ids in one query: known ids map to their
// name, unknown ids are silently omitted.
func TestVirtualKeyNamesBatch(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	u := mustUser(t, s)
	mk := func(name string) IssuedVirtualKey {
		iv, err := s.CreateVirtualKey(ctx, VirtualKeyInput{
			UserID: u.ID, Name: name,
			Scope: VirtualKeyScopeInput{ProviderModelIDs: []int64{1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return iv
	}
	k1 := mk("first")
	k2 := mk("second")
	k3 := mk("third")

	names, err := s.VirtualKeyNames(ctx, []int64{k1.ID, k3.ID, 999999})
	if err != nil {
		t.Fatalf("VirtualKeyNames: %v", err)
	}
	if len(names) != 2 || names[k1.ID] != "first" || names[k3.ID] != "third" {
		t.Fatalf("names = %v, want {first, third}", names)
	}
	if _, ok := names[999999]; ok {
		t.Fatalf("unknown id must be omitted: %v", names)
	}
	if _, ok := names[k2.ID]; ok {
		t.Fatalf("unrequested id present: %v", names)
	}
	if empty, err := s.VirtualKeyNames(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("VirtualKeyNames(nil) = %v, %v; want empty map", empty, err)
	}
}
