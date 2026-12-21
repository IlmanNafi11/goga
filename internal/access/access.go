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

	"golang.org/x/crypto/bcrypt"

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

// CreateUser inserts a user (O11). Users are customer bookkeeping only: they
// never log in and carry no identity-provider identity (ADR-6). Email is
// lowercased (schema CHECK) and unique.
func (s *Store) CreateUser(ctx context.Context, email, name string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return User{}, fmt.Errorf("%w: email is required", ErrValidation)
	}
	ts := formatTS(now())
	var nameArg any
	if name = strings.TrimSpace(name); name != "" {
		nameArg = name
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users(email, name, created_at, updated_at) VALUES(?,?,?,?)`,
		email, nameArg, ts, ts)
	if err != nil {
		if isUniqueViolation(err) {
			return User{}, fmt.Errorf("%w: user email already exists", ErrConflict)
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

// Admin is a console operator row (ADR-6): seeded once at startup, sets a
// password at first login. PasswordHash is never returned over the wire.
type Admin struct {
	ID                 int64     `json:"id"`
	Email              string    `json:"email"`
	PasswordHash       *string   `json:"-"`
	MustChangePassword bool      `json:"must_change_password"`
	Auth0Sub           *string   `json:"-"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// Sentinel errors for the admin password flow (O9/O10): callers map them to
// invalid_credentials 401 / weak_password 422.
var (
	ErrInvalidCredentials = errors.New("access: invalid admin credentials")
	ErrWeakPassword       = errors.New("access: weak password")
)

// MinPasswordLen is the console password floor (contracts.md O10).
const MinPasswordLen = 12

// rowScanner matches *sql.Row; declared as an interface so access does not
// import database/sql (arch-check R2: database/sql stays in platform).
type rowScanner interface{ Scan(dest ...any) error }

func scanAdmin(row rowScanner) (Admin, error) {
	var a Admin
	var email, created, updated string
	var hash, sub *string
	var flag int
	if err := row.Scan(&a.ID, &email, &hash, &flag, &sub, &created, &updated); err != nil {
		return Admin{}, err
	}
	a.Email = email
	a.PasswordHash = hash
	a.MustChangePassword = flag == 1
	a.Auth0Sub = sub
	a.CreatedAt, _ = parseTS(created)
	a.UpdatedAt, _ = parseTS(updated)
	return a, nil
}

const adminCols = `id, email, password_hash, must_change_password, auth0_sub, created_at, updated_at`

// GetAdminByEmail reads one admin row (login).
func (s *Store) GetAdminByEmail(ctx context.Context, email string) (Admin, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	a, err := scanAdmin(s.db.QueryRowContext(ctx,
		`SELECT `+adminCols+` FROM admins WHERE email = ?`, email))
	if errors.Is(err, errNoRows) {
		return Admin{}, ErrUserNotFound
	}
	if err != nil {
		return Admin{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return a, nil
}

// GetAdmin reads one admin row by id.
func (s *Store) GetAdmin(ctx context.Context, id int64) (Admin, error) {
	a, err := scanAdmin(s.db.QueryRowContext(ctx,
		`SELECT `+adminCols+` FROM admins WHERE id = ?`, id))
	if errors.Is(err, errNoRows) {
		return Admin{}, ErrUserNotFound
	}
	if err != nil {
		return Admin{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return a, nil
}

// AuthenticateAdmin verifies email + password (bcrypt). A seeded admin with
// no password yet logs in with email only and gets a first-login session —
// the caller must gate it to auth/password (O9/O10, ADR-6). Unknown email
// and wrong password are the same 401 to the caller.
func (s *Store) AuthenticateAdmin(ctx context.Context, email, password string) (Admin, error) {
	a, err := s.GetAdminByEmail(ctx, email)
	if err != nil {
		return Admin{}, ErrInvalidCredentials
	}
	if a.PasswordHash == nil {
		return a, nil // first login; MustChangePassword decides the scope
	}
	if password == "" || bcrypt.CompareHashAndPassword([]byte(*a.PasswordHash), []byte(password)) != nil {
		return Admin{}, ErrInvalidCredentials
	}
	return a, nil
}

// LinkAuth0 records the optional Auth0 subject on an admin row (secondary
// login, ADR-6). Idempotent: only fills it when empty.
func (s *Store) LinkAuth0(ctx context.Context, adminID int64, auth0Sub string) error {
	auth0Sub = strings.TrimSpace(auth0Sub)
	if auth0Sub == "" {
		return fmt.Errorf("%w: auth0_sub is required", ErrValidation)
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE admins SET auth0_sub = ?, updated_at = ? WHERE id = ? AND auth0_sub IS NULL`,
		auth0Sub, formatTS(now()), adminID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return nil
}

// SetPassword stores the bcrypt hash and clears must_change_password (one
// way). Minimum length enforced here so every caller shares the policy.
func (s *Store) SetPassword(ctx context.Context, adminID int64, password string) error {
	if len(password) < MinPasswordLen {
		return fmt.Errorf("%w: password must be at least %d characters", ErrWeakPassword, MinPasswordLen)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE admins SET password_hash = ?, must_change_password = 0, updated_at = ? WHERE id = ?`,
		string(hash), formatTS(now()), adminID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUserNotFound
	}
	return nil
}
