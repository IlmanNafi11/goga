package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goga/internal/platform"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	db, err := platform.Open(platform.Config{Path: filepath.Join(t.TempDir(), "goga.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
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
	db, err := platform.Open(platform.Config{Path: filepath.Join(t.TempDir(), "goga.db")})
	if err != nil {
		t.Fatal(err)
	}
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
