// Package access is the Access boundary: it owns users, admins and API keys,
// the hash policy and the expiry/revocation policy. Source of truth:
// docs/architecture/domain.md + contracts.md (O2, O5, O6). It imports
// platform only (arch-check R3), never fiber.
package access

import (
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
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
	ExpiresAt    *time.Time `json:"expires_at"`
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

	// keyCache holds validated principals keyed by the raw key's hash for a
	// short TTL (plan v14 G5): authentication is the proxy's hottest DB read
	// and a key's row changes only through console writes, which invalidate
	// the cache explicitly. A revocation done by hand in SQL is seen within
	// the TTL (P2).
	keyMu    sync.RWMutex
	keyCache map[[sha256.Size]byte]*list.Element // value: keyCacheEntry
	keyOrder *list.List                          // LRU order, most recent first

	polMu       sync.RWMutex
	polGen      uint64
	policies    map[int64]VirtualKeyPolicy
	policyOrder []int64 // LRU order, oldest first
}

// keyCacheMax bounds the validated-principal cache; when full the least
// recently used entry is evicted (plan v15 H8).
const keyCacheMax = 1024

// New builds the Access service. The database already carries the schema.
func New(db *platform.DB) *Store { return &Store{db: db} }

// now is a variable so tests can freeze time if needed.
var now = func() time.Time { return time.Now().UTC() }

var errNoRows = platform.ErrNoRows

// CreateUser inserts a user (O11). Users are customer bookkeeping only: they
// never log in and carry no identity-provider identity (ADR-6). Email is
// lowercased (schema CHECK) and unique.
func (s *Store) CreateUser(ctx context.Context, email, name string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return User{}, fmt.Errorf("%w: email is required", ErrValidation)
	}
	ts := platform.FormatTS(now())
	var nameArg any
	if name = strings.TrimSpace(name); name != "" {
		nameArg = name
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users(email, name, created_at, updated_at) VALUES(?,?,?,?)`,
		email, nameArg, ts, ts)
	if err != nil {
		if platform.IsUniqueViolation(err) {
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
	u.CreatedAt, _ = platform.ParseTS(created)
	u.UpdatedAt, _ = platform.ParseTS(updated)
	return u, nil
}

// ListUsers returns all users (console). Soft-deleted users stay visible.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, name, is_active, created_at, updated_at FROM users ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	out := make([]User, 0)
	for rows.Next() {
		var u User
		var name *string
		var active int
		var created, updated string
		if err := rows.Scan(&u.ID, &u.Email, &name, &active, &created, &updated); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		u.Name = name
		u.IsActive = active == 1
		u.CreatedAt, _ = platform.ParseTS(created)
		u.UpdatedAt, _ = platform.ParseTS(updated)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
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
	ts := platform.FormatTS(now())
	exp := platform.FormatTS(expiresAt)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO api_keys(user_id, key_hash, key_prefix, expires_at, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
		userID, hashKey(raw), raw[:prefixLen], exp, ts, ts)
	if err != nil {
		if platform.IsUniqueViolation(err) {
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

// keyCacheTTL is how long a validated principal stays cached without a write
// (plan v14 G5, assumption P2).
const keyCacheTTL = 30 * time.Second

type keyCacheEntry struct {
	hash      [sha256.Size]byte
	principal Principal
	expires   time.Time
}

// ValidateAPIKey is O2: hash lookup, then active-status and expiry policy.
// Every runtime query filters the soft-delete columns (status, is_active).
// A successful validation is cached by key hash for keyCacheTTL; RevokeAPIKey,
// RevokeVirtualKey and UpdateVirtualKey invalidate the cache explicitly.
func (s *Store) ValidateAPIKey(ctx context.Context, rawKey string) (Principal, error) {
	if rawKey == "" || len(rawKey) < 20 || len(rawKey) > 128 || !strings.HasPrefix(rawKey, KeyPrefix) {
		return Principal{}, ErrInvalidKey
	}
	sum := sha256.Sum256([]byte(rawKey))
	at := now()
	s.keyMu.RLock()
	el, cached := s.keyCache[sum]
	var entry keyCacheEntry
	if cached {
		entry = el.Value.(keyCacheEntry)
		fresh := entry.expires.After(at) &&
			(entry.principal.ExpiresAt.IsZero() || entry.principal.ExpiresAt.After(at))
		if !fresh {
			cached = false
		}
	}
	atFront := cached && s.keyOrder.Front() == el
	s.keyMu.RUnlock()
	if cached {
		// Refresh the LRU position; the common case (already the newest) needs
		// no write lock.
		if !atFront {
			s.keyMu.Lock()
			if s.keyCache[sum] == el {
				s.keyOrder.MoveToFront(el)
			}
			s.keyMu.Unlock()
		}
		return entry.principal, nil
	}

	var p Principal
	var status string
	var expires *string
	var revokedAt *string
	var userActive int
	err := s.db.QueryRowContext(ctx, `
		SELECT k.id, k.user_id, k.status, k.expires_at, k.revoked_at, u.is_active
		FROM api_keys k JOIN users u ON u.id = k.user_id
		WHERE k.key_hash = ?`, hex.EncodeToString(sum[:])).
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
	if expires != nil {
		exp, err := platform.ParseTS(*expires)
		if err != nil {
			return Principal{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if !exp.After(now()) {
			return Principal{}, ErrKeyExpired
		}
		p.ExpiresAt = exp
	}
	s.cacheKey(sum, p)
	return p, nil
}

// cacheKey stores a validated principal until its TTL; expired keys are never
// cached (they must keep failing with ErrKeyExpired).
func (s *Store) cacheKey(hash [sha256.Size]byte, p Principal) {
	at := now()
	ttl := at.Add(keyCacheTTL)
	if !p.ExpiresAt.IsZero() && p.ExpiresAt.Before(ttl) {
		ttl = p.ExpiresAt
	}
	if !ttl.After(at) {
		return
	}
	s.keyMu.Lock()
	if s.keyCache == nil {
		s.keyCache = make(map[[sha256.Size]byte]*list.Element)
		s.keyOrder = list.New()
	}
	entry := keyCacheEntry{hash: hash, principal: p, expires: ttl}
	if el, ok := s.keyCache[hash]; ok {
		el.Value = entry
		s.keyOrder.MoveToFront(el)
	} else {
		for len(s.keyCache) >= keyCacheMax && s.keyOrder.Len() > 0 {
			oldest := s.keyOrder.Back()
			s.keyOrder.Remove(oldest)
			delete(s.keyCache, oldest.Value.(keyCacheEntry).hash)
		}
		s.keyCache[hash] = s.keyOrder.PushFront(entry)
	}
	s.keyMu.Unlock()
}

// InvalidateKeyCache drops every cached principal; called by every key write.
func (s *Store) InvalidateKeyCache() {
	s.keyMu.Lock()
	s.keyCache = make(map[[sha256.Size]byte]*list.Element)
	s.keyOrder = list.New()
	s.keyMu.Unlock()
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
		platform.FormatTS(now()), id); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.InvalidateKeyCache()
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
		var exp *string
		var created string
		var revoked *string
		if err := rows.Scan(&k.ID, &k.UserID, &k.APIKeyPrefix, &k.Status, &exp, &revoked, &created); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if exp != nil {
			if t, err := platform.ParseTS(*exp); err == nil {
				k.ExpiresAt = &t
			}
		}
		k.CreatedAt, _ = platform.ParseTS(created)
		if revoked != nil {
			if t, err := platform.ParseTS(*revoked); err == nil {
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

// Admin is a console operator row (ADR-7): an allowlisted email, optionally
// bound to a Google subject after the first successful Google sign-in.
// GoogleSub is never returned over the wire.
type Admin struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	GoogleSub *string   `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// rowScanner matches *sql.Row; declared as an interface so access does not
// import database/sql (arch-check R2: database/sql stays in platform).
type rowScanner interface{ Scan(dest ...any) error }

func scanAdmin(row rowScanner) (Admin, error) {
	var a Admin
	var email, created, updated string
	var sub *string
	if err := row.Scan(&a.ID, &email, &sub, &created, &updated); err != nil {
		return Admin{}, err
	}
	a.Email = email
	a.GoogleSub = sub
	a.CreatedAt, _ = platform.ParseTS(created)
	a.UpdatedAt, _ = platform.ParseTS(updated)
	return a, nil
}

const adminCols = `id, email, google_sub, created_at, updated_at`

// GetAdminByEmail reads one admin row (allowlist check).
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

// GetAdminByGoogleSub reads one admin row by its bound Google subject.
func (s *Store) GetAdminByGoogleSub(ctx context.Context, sub string) (Admin, error) {
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return Admin{}, ErrUserNotFound
	}
	a, err := scanAdmin(s.db.QueryRowContext(ctx,
		`SELECT `+adminCols+` FROM admins WHERE google_sub = ?`, sub))
	if errors.Is(err, errNoRows) {
		return Admin{}, ErrUserNotFound
	}
	if err != nil {
		return Admin{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return a, nil
}

// BindGoogleSub records the Google subject on an admin row (ADR-7).
// Idempotent when the same sub is already bound; a different sub already
// bound to another admin is a conflict (ErrConflict), and an admin already
// bound to a different sub is a conflict too.
func (s *Store) BindGoogleSub(ctx context.Context, adminID int64, sub string) error {
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return fmt.Errorf("%w: google_sub is required", ErrValidation)
	}
	a, err := s.GetAdmin(ctx, adminID)
	if err != nil {
		return err
	}
	if a.GoogleSub != nil {
		if *a.GoogleSub == sub {
			return nil // idempotent
		}
		return fmt.Errorf("%w: admin already bound to another google_sub", ErrConflict)
	}
	if other, err := s.GetAdminByGoogleSub(ctx, sub); err == nil && other.ID != adminID {
		return fmt.Errorf("%w: google_sub already bound to another admin", ErrConflict)
	} else if err != nil && !errors.Is(err, ErrUserNotFound) {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE admins SET google_sub = ?, updated_at = ? WHERE id = ? AND google_sub IS NULL`,
		sub, platform.FormatTS(now()), adminID)
	if err != nil {
		if platform.IsUniqueViolation(err) {
			return fmt.Errorf("%w: google_sub already bound to another admin", ErrConflict)
		}
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return nil
}
