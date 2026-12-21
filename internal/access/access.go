// Package access is the Access boundary: it owns users, admins and API keys,
// the hash policy and the expiry/revocation policy. Source of truth:
// docs/architecture/domain.md + contracts.md (O2, O5, O6). It imports
// platform only (arch-check R3), never fiber.
package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"goga/internal/platform"
)

// Sentinel errors are the contract (O2): callers map them to machine codes
// and never retry the ones marked "no retry".
var (
	ErrInvalidKey       = errors.New("access: invalid api key")   // -> invalid_api_key 401
	ErrKeyExpired       = errors.New("access: api key expired")   // -> api_key_expired 401
	ErrKeyRevoked       = errors.New("access: api key revoked")   // -> api_key_expired 401
	ErrStoreUnavailable = errors.New("access: store unavailable") // -> apikey_store_unavailable 503
	ErrUserNotFound     = errors.New("access: user not found")    // -> user_not_found 404
	ErrNotFound         = errors.New("access: not found")         // -> not_found 404
	ErrConflict         = errors.New("access: conflict")          // -> conflict 409
	ErrValidation       = errors.New("access: validation failed") // -> validation_failed 422
)

// KeyPrefix is the Goga api key prefix; keys are sk-goga-<base62>.
const KeyPrefix = "sk-goga-"

// prefixLen is how many leading characters the console may display.
const prefixLen = 12

// Principal is who a validated key belongs to (O2 output).
type Principal struct {
	UserID    int64
	APIKeyID  int64
	ExpiresAt time.Time
}

// User is a console-facing user row.
type User struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	Name      *string   `json:"name"`
	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// APIKeyView is a console-facing key row: metadata and prefix, never the key.
type APIKeyView struct {
	ID           int64      `json:"id"`
	UserID       int64      `json:"user_id"`
	APIKeyPrefix string     `json:"api_key_prefix"`
	Status       string     `json:"status"`
	ExpiresAt    time.Time  `json:"expires_at"`
	RevokedAt    *time.Time `json:"revoked_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

// IssuedAPIKey is the one-time result of O5: the plaintext key exists only here.
type IssuedAPIKey struct {
	ID           int64
	UserID       int64
	APIKey       string
	APIKeyPrefix string
	ExpiresAt    time.Time
}

// Store is the Access service over the shared database.
type Store struct {
	db *platform.DB
}

// New builds the Access service. The database already carries the schema.
func New(db *platform.DB) *Store { return &Store{db: db} }

// now is a variable so tests can freeze time if needed.
var now = func() time.Time { return time.Now().UTC() }

const tsLayout = "2006-01-02T15:04:05.000Z"

var errNoRows = platform.ErrNoRows

func formatTS(t time.Time) string { return t.UTC().Format(tsLayout) }

func parseTS(s string) (time.Time, error) {
	for _, layout := range []string{tsLayout, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("access: bad timestamp %q", s)
}

// CreateUser inserts a user. Email is lowercased (schema CHECK) and unique.
func (s *Store) CreateUser(ctx context.Context, email, name, auth0Sub string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	auth0Sub = strings.TrimSpace(auth0Sub)
	if email == "" || auth0Sub == "" {
		return User{}, fmt.Errorf("%w: email and auth0_sub are required", ErrValidation)
	}
	ts := formatTS(now())
	var nameArg any
	if name = strings.TrimSpace(name); name != "" {
		nameArg = name
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users(email, name, auth0_sub, created_at, updated_at) VALUES(?,?,?,?,?)`,
		email, nameArg, auth0Sub, ts, ts)
	if err != nil {
		if isUniqueViolation(err) {
			return User{}, fmt.Errorf("%w: user email or auth0_sub already exists", ErrConflict)
		}
		return User{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return User{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return s.GetUser(ctx, id)
}

// GetUser reads one user by id.
func (s *Store) GetUser(ctx context.Context, id int64) (User, error) {
	var u User
	var name *string
	var active int
	var created, updated string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, email, name, is_active, created_at, updated_at FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Email, &name, &active, &created, &updated)
	if errors.Is(err, errNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	u.Name = name
	u.IsActive = active == 1
	u.CreatedAt, _ = parseTS(created)
	u.UpdatedAt, _ = parseTS(updated)
	return u, nil
}

// ListUsers returns all users (console). Soft-deleted users stay visible.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM users ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	out := make([]User, 0, len(ids))
	for _, id := range ids {
		u, err := s.GetUser(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

// IssueAPIKey generates a key, stores only its sha-256, and returns the
// plaintext once (O5). expiresAt is required and must be in the future.
func (s *Store) IssueAPIKey(ctx context.Context, userID int64, expiresAt time.Time) (IssuedAPIKey, error) {
	if expiresAt.IsZero() {
		return IssuedAPIKey{}, fmt.Errorf("%w: expires_at is required", ErrValidation)
	}
	if !expiresAt.After(now()) {
		return IssuedAPIKey{}, fmt.Errorf("%w: expires_at must be in the future", ErrValidation)
	}
	if _, err := s.GetUser(ctx, userID); err != nil {
		return IssuedAPIKey{}, err
	}

	raw, err := newRawKey()
	if err != nil {
		return IssuedAPIKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	ts := formatTS(now())
	exp := formatTS(expiresAt)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO api_keys(user_id, key_hash, key_prefix, expires_at, created_at) VALUES(?,?,?,?,?)`,
		userID, hashKey(raw), raw[:prefixLen], exp, ts)
	if err != nil {
		if isUniqueViolation(err) {
			return IssuedAPIKey{}, fmt.Errorf("%w: key collision, retry", ErrConflict)
		}
		return IssuedAPIKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return IssuedAPIKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return IssuedAPIKey{ID: id, UserID: userID, APIKey: raw, APIKeyPrefix: raw[:prefixLen], ExpiresAt: expiresAt.UTC()}, nil
}

// ValidateAPIKey is O2: hash lookup, then active-status and expiry policy.
// Every runtime query filters the soft-delete columns (status, is_active).
func (s *Store) ValidateAPIKey(ctx context.Context, rawKey string) (Principal, error) {
	if rawKey == "" || len(rawKey) < 20 || len(rawKey) > 128 || !strings.HasPrefix(rawKey, KeyPrefix) {
		return Principal{}, ErrInvalidKey
	}
	var p Principal
	var status, expires string
	var revokedAt *string
	var userActive int
	err := s.db.QueryRowContext(ctx, `
		SELECT k.id, k.user_id, k.status, k.expires_at, k.revoked_at, u.is_active
		FROM api_keys k JOIN users u ON u.id = k.user_id
		WHERE k.key_hash = ?`, hashKey(rawKey)).
		Scan(&p.APIKeyID, &p.UserID, &status, &expires, &revokedAt, &userActive)
	if errors.Is(err, errNoRows) {
		return Principal{}, ErrInvalidKey
	}
	if err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if userActive != 1 {
		return Principal{}, ErrInvalidKey
	}
	if status != "active" || revokedAt != nil {
		return Principal{}, ErrKeyRevoked
	}
	exp, err := parseTS(expires)
	if err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if !exp.After(now()) {
		return Principal{}, ErrKeyExpired
	}
	p.ExpiresAt = exp
	return p, nil
}

// RevokeAPIKey is O6: one-way active -> revoked, idempotent (204 on repeat).
func (s *Store) RevokeAPIKey(ctx context.Context, id int64) error {
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM api_keys WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, errNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if status == "revoked" {
		return nil
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE api_keys SET status = 'revoked', revoked_at = ? WHERE id = ? AND status = 'active'`,
		formatTS(now()), id); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return nil
}

// ListAPIKeys returns a user's keys as views (prefix only).
func (s *Store) ListAPIKeys(ctx context.Context, userID int64) ([]APIKeyView, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, key_prefix, status, expires_at, revoked_at, created_at
		 FROM api_keys WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	var out []APIKeyView
	for rows.Next() {
		var k APIKeyView
		var exp, created string
		var revoked *string
		if err := rows.Scan(&k.ID, &k.UserID, &k.APIKeyPrefix, &k.Status, &exp, &revoked, &created); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		k.ExpiresAt, _ = parseTS(exp)
		k.CreatedAt, _ = parseTS(created)
		if revoked != nil {
			if t, err := parseTS(*revoked); err == nil {
				k.RevokedAt = &t
			}
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// newRawKey returns sk-goga- + 26 chars of crypto-random base62.
func newRawKey() (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var buf [26]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return KeyPrefix + string(buf[:]), nil
}

func hashKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}

// EnsureAdmin upserts an admin row for an Auth0 subject. Auth0 owns the
// identity (ADR-2); this table only records who may operate the console.
func (s *Store) EnsureAdmin(ctx context.Context, auth0Sub, email string) error {
	auth0Sub = strings.TrimSpace(auth0Sub)
	email = strings.ToLower(strings.TrimSpace(email))
	if auth0Sub == "" || email == "" {
		return fmt.Errorf("%w: auth0_sub and email are required", ErrValidation)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO admins(auth0_sub, email, created_at) VALUES(?,?,?)
		 ON CONFLICT(auth0_sub) DO UPDATE SET email = excluded.email`,
		auth0Sub, email, formatTS(now()))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return nil
}

// IsAdmin reports whether the subject may operate the console.
func (s *Store) IsAdmin(ctx context.Context, auth0Sub string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM admins WHERE auth0_sub = ?`, auth0Sub).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return n > 0, nil
}
