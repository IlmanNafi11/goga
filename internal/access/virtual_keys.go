package access

// Virtual keys (ADR-10, schema v6): extended api_keys rows with a name, a
// nullable expiry (NULL = Never), three rate-limit pairs, allowed IPs and two
// grant tables (api_key_provider_models, api_key_routing_rules). Owned by
// Access: it is the only writer of these tables. The proxy reads a cached
// VirtualKeyPolicy; the console uses the CRUD methods below.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"goga/internal/platform"
	"goga/pkg/paging"
	"goga/pkg/periods"
)

// ValidPeriods is derived from pkg/periods, the single source of truth for
// the nine reset-period codes, labels and window lengths (schema CHECK +
// contracts O26-O29).

var ValidPeriods = func() map[string]bool {
	out := make(map[string]bool, len(periods.All))
	for _, p := range periods.All {
		out[p.Code] = true
	}
	return out
}()

const (
	virtualKeyNameMax            = 64
	virtualKeyIPsMax             = 256
	virtualKeyInternalUserSuffix = "@goga.local"
	virtualKeyInternalUserPrefix = "virtual-key+"
)

// VirtualKeyScopeView is the stored grant set of one virtual key: ids from
// api_key_provider_models (provider_models.id) and api_key_routing_rules.
type VirtualKeyScopeView struct {
	ProviderModelIDs []int64 `json:"provider_model_ids"`
	RuleIDs          []int64 `json:"routing_rules"`
}

// VirtualKeyLimitsView is the three limit + reset-period pairs. Nil = unlimited.
type VirtualKeyLimitsView struct {
	MaxTokens         *int64  `json:"max_tokens"`
	MaxTokensPeriod   *string `json:"max_tokens_period"`
	MaxRequests       *int64  `json:"max_requests"`
	MaxRequestsPeriod *string `json:"max_requests_period"`
	MaxIPs            *int64  `json:"max_ips"`
	MaxIPsPeriod      *string `json:"max_ips_period"`
}

// VirtualKeyView is a console-facing virtual key: metadata and grants, never
// the plaintext secret.
type VirtualKeyView struct {
	ID           int64                `json:"id"`
	UserID       int64                `json:"user_id"`
	Name         string               `json:"name"`
	APIKeyPrefix string               `json:"api_key_prefix"`
	Status       string               `json:"status"`
	ExpiresAt    *time.Time           `json:"expires_at"`
	RevokedAt    *time.Time           `json:"revoked_at"`
	Scope        VirtualKeyScopeView  `json:"scope"`
	Limits       VirtualKeyLimitsView `json:"limits"`
	AllowedIPs   []string             `json:"allowed_ips"`
	CreatedAt    time.Time            `json:"created_at"`
	UpdatedAt    time.Time            `json:"updated_at"`
}

// IssuedVirtualKey is the one-time result of O27: the plaintext key exists
// only here.
type IssuedVirtualKey struct {
	ID           int64                `json:"id"`
	UserID       int64                `json:"user_id"`
	Name         string               `json:"name"`
	APIKey       string               `json:"api_key"`
	APIKeyPrefix string               `json:"api_key_prefix"`
	Status       string               `json:"status"`
	ExpiresAt    *time.Time           `json:"expires_at"`
	Scope        VirtualKeyScopeView  `json:"scope"`
	Limits       VirtualKeyLimitsView `json:"limits"`
	AllowedIPs   []string             `json:"allowed_ips"`
	CreatedAt    time.Time            `json:"created_at"`
}

// VirtualKeysPage is O26's output shape.
type VirtualKeysPage struct {
	VirtualKeys []VirtualKeyView `json:"virtual_keys"`
	Total       int64            `json:"total"`
	Page        int              `json:"page"`
	PageSize    int              `json:"page_size"`
}

// VirtualKeyScopeInput is the write-side grant set.
type VirtualKeyScopeInput struct {
	ProviderModelIDs []int64
	RuleIDs          []int64
}

// VirtualKeyLimitsInput is the write-side limit set. Each pair must be both
// nil or both set (limit > 0, period in ValidPeriods).
type VirtualKeyLimitsInput struct {
	MaxTokens         *int64
	MaxTokensPeriod   *string
	MaxRequests       *int64
	MaxRequestsPeriod *string
	MaxIPs            *int64
	MaxIPsPeriod      *string
}

// VirtualKeyInput is the write body of CreateVirtualKey/UpdateVirtualKey.
// UserID is ignored on update; 0 on create asks Access to create an internal
// user row (virtual-key+<uuid>@goga.local).
type VirtualKeyInput struct {
	UserID     int64
	Name       string
	ExpiresAt  *time.Time
	Scope      VirtualKeyScopeInput
	Limits     VirtualKeyLimitsInput
	AllowedIPs []string
}

// VirtualKeyScope is the scope part of the policy snapshot the proxy checks
// per request. Restricted is true when at least one grant exists; otherwise
// the key is an unrestricted legacy key.
type VirtualKeyScope struct {
	Restricted       bool
	ProviderModelIDs []int64
	RuleIDs          []int64
}

// VirtualKeyPolicy is the cached per-key policy the proxy reads (O2).
type VirtualKeyPolicy struct {
	Name       string
	Scope      VirtualKeyScope
	Limits     VirtualKeyLimitsView
	AllowedIPs []netip.Prefix
}

// CreateVirtualKey inserts a virtual key (and an internal user when UserID is
// 0), stores only the sha-256 hash, writes its grants in the same
// transaction, invalidates the policy cache and returns the plaintext once.
func (s *Store) CreateVirtualKey(ctx context.Context, in VirtualKeyInput) (IssuedVirtualKey, error) {
	valid, err := validateVirtualKeyInput(in, true)
	if err != nil {
		return IssuedVirtualKey{}, err
	}
	raw, err := newRawKey()
	if err != nil {
		return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	ts := platform.FormatTS(now())
	allowedJSON, err := encodeAllowedIPs(valid.AllowedIPs)
	if err != nil {
		return IssuedVirtualKey{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	userID := valid.UserID
	if userID == 0 {
		email, err := newInternalUserEmail()
		if err != nil {
			return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO users(email, is_active, created_at, updated_at) VALUES(?,1,?,?)`,
			email, ts, ts)
		if err != nil {
			return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if userID, err = res.LastInsertId(); err != nil {
			return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	} else {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ?`, userID).Scan(&n); err != nil {
			return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if n == 0 {
			return IssuedVirtualKey{}, ErrUserNotFound
		}
	}

	var expArg any
	if valid.ExpiresAt != nil {
		expArg = platform.FormatTS(*valid.ExpiresAt)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO api_keys(user_id, name, key_hash, key_prefix, status, expires_at,
			max_tokens, max_tokens_period, max_requests, max_requests_period,
			max_ips, max_ips_period, allowed_ips_json, created_at, updated_at)
		VALUES(?,?,?,?,'active',?,?,?,?,?,?,?,?,?,?)`,
		userID, valid.Name, hashKey(raw), raw[:prefixLen], expArg,
		valid.Limits.MaxTokens, valid.Limits.MaxTokensPeriod,
		valid.Limits.MaxRequests, valid.Limits.MaxRequestsPeriod,
		valid.Limits.MaxIPs, valid.Limits.MaxIPsPeriod,
		allowedJSON, ts, ts)
	if err != nil {
		if platform.IsUniqueViolation(err) {
			return IssuedVirtualKey{}, fmt.Errorf("%w: key collision, retry", ErrConflict)
		}
		return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if err := insertGrants(ctx, func(ctx context.Context, q string, args ...any) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	}, id, valid.Scope); err != nil {
		return IssuedVirtualKey{}, err
	}
	if err := tx.Commit(); err != nil {
		return IssuedVirtualKey{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.InvalidatePolicies()
	s.InvalidateKeyCache()

	view := createdVirtualKeyView(id, userID, valid, raw[:prefixLen], ts)
	return IssuedVirtualKey{
		ID:           view.ID,
		UserID:       view.UserID,
		Name:         view.Name,
		APIKey:       raw,
		APIKeyPrefix: view.APIKeyPrefix,
		Status:       view.Status,
		ExpiresAt:    view.ExpiresAt,
		Scope:        view.Scope,
		Limits:       view.Limits,
		AllowedIPs:   view.AllowedIPs,
		CreatedAt:    view.CreatedAt,
	}, nil
}

// ListVirtualKeys is O26: paginated keys ordered by id ASC with their grants.
func (s *Store) ListVirtualKeys(ctx context.Context, page, pageSize int) (VirtualKeysPage, error) {
	if _, _, err := paging.Normalize(page, pageSize, 100); err != nil {
		return VirtualKeysPage{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys`).Scan(&total); err != nil {
		return VirtualKeysPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	offset := paging.Offset(page, pageSize)
	rows, err := s.db.QueryContext(ctx, `SELECT `+virtualKeyCols+` FROM api_keys ORDER BY id LIMIT ? OFFSET ?`, pageSize, offset)
	if err != nil {
		return VirtualKeysPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	keys := make([]VirtualKeyView, 0)
	for rows.Next() {
		view, err := scanVirtualKey(rows)
		if err != nil {
			rows.Close()
			return VirtualKeysPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		keys = append(keys, view)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return VirtualKeysPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rows.Close()

	pmGrants, err := grantMap(ctx, s.db, `api_key_provider_models`, `provider_model_id`, page, pageSize)
	if err != nil {
		return VirtualKeysPage{}, err
	}
	ruleGrants, err := grantMap(ctx, s.db, `api_key_routing_rules`, `rule_id`, page, pageSize)
	if err != nil {
		return VirtualKeysPage{}, err
	}
	for i := range keys {
		keys[i].Scope.ProviderModelIDs = nonNilIDs(pmGrants[keys[i].ID])
		keys[i].Scope.RuleIDs = nonNilIDs(ruleGrants[keys[i].ID])
	}
	return VirtualKeysPage{VirtualKeys: keys, Total: total, Page: page, PageSize: pageSize}, nil
}

// VirtualKeyNames resolves a batch of api_key ids to their display names in
// one query. Unknown ids are omitted from the returned map.
func (s *Store) VirtualKeyNames(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	seen := make(map[int64]struct{}, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	in, args := platform.InClause(unique)
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name FROM api_keys WHERE id IN (`+in+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		out[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// GetVirtualKey is O28: one key with its grants, never the plaintext.
func (s *Store) GetVirtualKey(ctx context.Context, id int64) (VirtualKeyView, error) {
	view, err := scanVirtualKey(s.db.QueryRowContext(ctx, `SELECT `+virtualKeyCols+` FROM api_keys WHERE id = ?`, id))
	if errors.Is(err, errNoRows) {
		return VirtualKeyView{}, ErrNotFound
	}
	if err != nil {
		return VirtualKeyView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if view.Scope.ProviderModelIDs, err = s.grantIDs(ctx, `api_key_provider_models`, `provider_model_id`, id); err != nil {
		return VirtualKeyView{}, err
	}
	if view.Scope.RuleIDs, err = s.grantIDs(ctx, `api_key_routing_rules`, `rule_id`, id); err != nil {
		return VirtualKeyView{}, err
	}
	return view, nil
}

// UpdateVirtualKey is O29: full replace of name/expiry/limits/allowed IPs and
// grants in one transaction. A revoked key cannot be changed; the secret is
// never returned and never changes.
func (s *Store) UpdateVirtualKey(ctx context.Context, id int64, in VirtualKeyInput) (VirtualKeyView, error) {
	valid, err := validateVirtualKeyInput(in, false)
	if err != nil {
		return VirtualKeyView{}, err
	}
	allowedJSON, err := encodeAllowedIPs(valid.AllowedIPs)
	if err != nil {
		return VirtualKeyView{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return VirtualKeyView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	var status, keyPrefix, created string
	var userID int64
	err = tx.QueryRowContext(ctx,
		`SELECT status, user_id, key_prefix, created_at FROM api_keys WHERE id = ?`, id,
	).Scan(&status, &userID, &keyPrefix, &created)
	if errors.Is(err, errNoRows) {
		return VirtualKeyView{}, ErrNotFound
	}
	if err != nil {
		return VirtualKeyView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if status == "revoked" {
		return VirtualKeyView{}, fmt.Errorf("%w: Revoked keys cannot be changed.", ErrValidation)
	}

	ts := platform.FormatTS(now())
	var expArg any
	if valid.ExpiresAt != nil {
		expArg = platform.FormatTS(*valid.ExpiresAt)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE api_keys SET name = ?, expires_at = ?,
			max_tokens = ?, max_tokens_period = ?,
			max_requests = ?, max_requests_period = ?,
			max_ips = ?, max_ips_period = ?,
			allowed_ips_json = ?, updated_at = ?
		WHERE id = ?`,
		valid.Name, expArg,
		valid.Limits.MaxTokens, valid.Limits.MaxTokensPeriod,
		valid.Limits.MaxRequests, valid.Limits.MaxRequestsPeriod,
		valid.Limits.MaxIPs, valid.Limits.MaxIPsPeriod,
		allowedJSON, ts, id); err != nil {
		return VirtualKeyView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	for _, table := range []string{"api_key_provider_models", "api_key_routing_rules"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE api_key_id = ?`, id); err != nil {
			return VirtualKeyView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}
	if err := insertGrants(ctx, func(ctx context.Context, q string, args ...any) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	}, id, valid.Scope); err != nil {
		return VirtualKeyView{}, err
	}
	if err := tx.Commit(); err != nil {
		return VirtualKeyView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.InvalidatePolicies()
	s.InvalidateKeyCache()
	// The updated row is rebuilt from the input the UPDATE just wrote, so an
	// update runs no SELECT after its writes (plan v16 K12).
	view := createdVirtualKeyView(id, userID, valid, keyPrefix, ts)
	if created != "" {
		if t, err := platform.ParseTS(created); err == nil {
			view.CreatedAt = t
		}
	}
	return view, nil
}

// RevokeVirtualKey is O30: soft revoke, idempotent, grants stay.
func (s *Store) RevokeVirtualKey(ctx context.Context, id int64) error {
	if err := s.RevokeAPIKey(ctx, id); err != nil {
		return err
	}
	s.InvalidatePolicies()
	s.InvalidateKeyCache()
	return nil
}

// policyCacheMax bounds the in-memory policy cache; when full the lowest key
// id is evicted (plan P4).
const policyCacheMax = 1024

// VirtualKeyPolicy returns the proxy policy for one key, cached in memory and
// invalidated on every write (InvalidatePolicies). Unknown id is ErrNotFound.
// The returned policy is shared read-only (copy-on-write like the registry
// snapshots): callers must not mutate its slices or limit pointers; a write
// swaps in a freshly loaded policy, so an old value keeps its contents
// (plan v14 G9).
func (s *Store) VirtualKeyPolicy(ctx context.Context, apiKeyID int64) (VirtualKeyPolicy, error) {
	s.polMu.RLock()
	cached, ok := s.policies[apiKeyID]
	gen := s.polGen
	mostRecent := len(s.policyOrder) > 0 && s.policyOrder[len(s.policyOrder)-1] == apiKeyID
	s.polMu.RUnlock()
	if ok {
		// A hit that is already the most recent needs no write lock; only a
		// reorder takes it (plan v15 H12).
		if !mostRecent {
			s.polMu.Lock()
			if s.polGen == gen {
				s.touchPolicyLocked(apiKeyID)
			}
			s.polMu.Unlock()
		}
		return cached, nil
	}

	loaded, err := s.loadVirtualKeyPolicy(ctx, apiKeyID)
	if err != nil {
		return VirtualKeyPolicy{}, err
	}

	s.polMu.Lock()
	s.putPolicyLocked(gen, apiKeyID, loaded)
	s.polMu.Unlock()
	return loaded, nil
}

// putPolicyLocked inserts a freshly loaded policy when the cache generation
// has not changed. Caller holds s.polMu.
func (s *Store) putPolicyLocked(gen uint64, apiKeyID int64, loaded VirtualKeyPolicy) {
	if s.polGen != gen {
		return
	}
	if s.policies == nil {
		s.policies = make(map[int64]VirtualKeyPolicy)
	}
	// A concurrent miss on the same key may already have inserted it; keep
	// one LRU entry per id so one eviction never wipes the cache.
	if _, ok := s.policies[apiKeyID]; ok {
		s.touchPolicyLocked(apiKeyID)
		return
	}
	for len(s.policies) >= policyCacheMax && len(s.policyOrder) > 0 {
		oldest := s.policyOrder[0]
		s.policyOrder = s.policyOrder[1:]
		delete(s.policies, oldest)
	}
	s.policies[apiKeyID] = loaded
	s.policyOrder = append(s.policyOrder, apiKeyID)
}

// touchPolicyLocked moves id to the most-recent end of the LRU order. Caller
// holds s.polMu.
func (s *Store) touchPolicyLocked(id int64) {
	for i, v := range s.policyOrder {
		if v == id {
			copy(s.policyOrder[i:], s.policyOrder[i+1:])
			s.policyOrder[len(s.policyOrder)-1] = id
			return
		}
	}
}

// InvalidatePolicies clears the in-memory policy cache; every key write calls it.
func (s *Store) InvalidatePolicies() {
	s.polMu.Lock()
	s.polGen++
	s.policies = make(map[int64]VirtualKeyPolicy)
	s.policyOrder = nil
	s.polMu.Unlock()
}

func (s *Store) loadVirtualKeyPolicy(ctx context.Context, apiKeyID int64) (VirtualKeyPolicy, error) {
	var name string
	var maxT, maxR, maxI *int64
	var perT, perR, perI *string
	var allowedJSON *string
	err := s.db.QueryRowContext(ctx, `
		SELECT name, max_tokens, max_tokens_period, max_requests, max_requests_period,
		       max_ips, max_ips_period, allowed_ips_json
		FROM api_keys WHERE id = ?`, apiKeyID).
		Scan(&name, &maxT, &perT, &maxR, &perR, &maxI, &perI, &allowedJSON)
	if errors.Is(err, errNoRows) {
		return VirtualKeyPolicy{}, ErrNotFound
	}
	if err != nil {
		return VirtualKeyPolicy{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	pmIDs, err := s.grantIDs(ctx, `api_key_provider_models`, `provider_model_id`, apiKeyID)
	if err != nil {
		return VirtualKeyPolicy{}, err
	}
	ruleIDs, err := s.grantIDs(ctx, `api_key_routing_rules`, `rule_id`, apiKeyID)
	if err != nil {
		return VirtualKeyPolicy{}, err
	}
	prefixes, err := decodeAllowedIPs(allowedJSON)
	if err != nil {
		return VirtualKeyPolicy{}, err
	}

	return VirtualKeyPolicy{
		Name: name,
		Scope: VirtualKeyScope{
			Restricted:       len(pmIDs) > 0 || len(ruleIDs) > 0,
			ProviderModelIDs: pmIDs,
			RuleIDs:          ruleIDs,
		},
		Limits: VirtualKeyLimitsView{
			MaxTokens: maxT, MaxTokensPeriod: perT,
			MaxRequests: maxR, MaxRequestsPeriod: perR,
			MaxIPs: maxI, MaxIPsPeriod: perI,
		},
		AllowedIPs: prefixes,
	}, nil
}

func validateVirtualKeyInput(in VirtualKeyInput, allowUser bool) (VirtualKeyInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	if out.Name == "" {
		return VirtualKeyInput{}, fmt.Errorf("%w: Name is required.", ErrValidation)
	}
	if n := len([]rune(out.Name)); n > virtualKeyNameMax {
		return VirtualKeyInput{}, fmt.Errorf("%w: name must be at most %d characters", ErrValidation, virtualKeyNameMax)
	}
	if out.ExpiresAt != nil {
		exp := out.ExpiresAt.UTC()
		if !exp.After(now()) {
			return VirtualKeyInput{}, fmt.Errorf("%w: expires_at must be in the future", ErrValidation)
		}
		out.ExpiresAt = &exp
	}
	if !allowUser {
		out.UserID = 0
	}
	if out.UserID < 0 {
		return VirtualKeyInput{}, fmt.Errorf("%w: user_id must be positive", ErrValidation)
	}

	scope, err := validateScope(in.Scope)
	if err != nil {
		return VirtualKeyInput{}, err
	}
	out.Scope = scope

	limits, err := validateLimits(in.Limits)
	if err != nil {
		return VirtualKeyInput{}, err
	}
	out.Limits = limits

	if len(in.AllowedIPs) > virtualKeyIPsMax {
		return VirtualKeyInput{}, fmt.Errorf("%w: allowed_ips allows at most %d entries", ErrValidation, virtualKeyIPsMax)
	}
	ips := make([]string, 0, len(in.AllowedIPs))
	for _, raw := range in.AllowedIPs {
		ip := strings.TrimSpace(raw)
		if _, err := parseIPOrCIDR(ip); err != nil {
			return VirtualKeyInput{}, fmt.Errorf("%w: %q is not a valid IP or CIDR range", ErrValidation, ip)
		}
		ips = append(ips, ip)
	}
	out.AllowedIPs = ips
	return out, nil
}

func validateScope(in VirtualKeyScopeInput) (VirtualKeyScopeInput, error) {
	pmIDs, ok := dedupePositive(in.ProviderModelIDs)
	if !ok {
		return VirtualKeyScopeInput{}, fmt.Errorf("%w: scope ids must be positive integers", ErrValidation)
	}
	ruleIDs, ok := dedupePositive(in.RuleIDs)
	if !ok {
		return VirtualKeyScopeInput{}, fmt.Errorf("%w: scope ids must be positive integers", ErrValidation)
	}
	if len(pmIDs) == 0 && len(ruleIDs) == 0 {
		return VirtualKeyScopeInput{}, fmt.Errorf("%w: Choose at least one model or routing rule.", ErrValidation)
	}
	return VirtualKeyScopeInput{ProviderModelIDs: pmIDs, RuleIDs: ruleIDs}, nil
}

// dedupePositive returns unique positive ids in input order; ok=false when an
// id is <= 0.
func dedupePositive(ids []int64) ([]int64, bool) {
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, false
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, true
}

func validateLimits(in VirtualKeyLimitsInput) (VirtualKeyLimitsInput, error) {
	out := VirtualKeyLimitsInput{}
	if err := validateLimitPair("max_tokens", in.MaxTokens, in.MaxTokensPeriod, &out.MaxTokens, &out.MaxTokensPeriod); err != nil {
		return VirtualKeyLimitsInput{}, err
	}
	if err := validateLimitPair("max_requests", in.MaxRequests, in.MaxRequestsPeriod, &out.MaxRequests, &out.MaxRequestsPeriod); err != nil {
		return VirtualKeyLimitsInput{}, err
	}
	if err := validateLimitPair("max_ips", in.MaxIPs, in.MaxIPsPeriod, &out.MaxIPs, &out.MaxIPsPeriod); err != nil {
		return VirtualKeyLimitsInput{}, err
	}
	return out, nil
}

func validateLimitPair(name string, limit *int64, period *string, outLimit **int64, outPeriod **string) error {
	if limit == nil && period == nil {
		return nil
	}
	if limit == nil {
		return fmt.Errorf("%w: %s period requires a limit", ErrValidation, name)
	}
	if *limit <= 0 {
		return fmt.Errorf("%w: %s must be greater than 0", ErrValidation, name)
	}
	if period == nil {
		return fmt.Errorf("%w: %s period is required when a limit is set", ErrValidation, name)
	}
	if !ValidPeriods[*period] {
		return fmt.Errorf("%w: %s period is not a known reset period", ErrValidation, name)
	}
	v := *limit
	per := *period
	*outLimit = &v
	*outPeriod = &per
	return nil
}

func parseIPOrCIDR(s string) (netip.Prefix, error) {
	if s == "" {
		return netip.Prefix{}, errors.New("empty IP")
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
}

func encodeAllowedIPs(ips []string) (*string, error) {
	if len(ips) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(ips)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	out := string(b)
	return &out, nil
}

func decodeAllowedIPs(raw *string) ([]netip.Prefix, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	_, prefixes, err := parseAllowedIPsJSON(*raw)
	return prefixes, err
}

// parseAllowedIPsJSON decodes the stored allowed_ips_json column and validates
// every entry with the same parser the write path uses (plan v14 G11), so a
// hand-edited or corrupted row is rejected at load instead of reaching the
// proxy as a policy that silently matches nothing.
func parseAllowedIPsJSON(raw string) ([]string, []netip.Prefix, error) {
	var ips []string
	if err := json.Unmarshal([]byte(raw), &ips); err != nil {
		return nil, nil, fmt.Errorf("%w: stored allowed_ips_json is invalid", ErrStoreUnavailable)
	}
	prefixes := make([]netip.Prefix, 0, len(ips))
	for _, s := range ips {
		p, err := parseIPOrCIDR(s)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: stored allowed IP %q is invalid", ErrStoreUnavailable, s)
		}
		prefixes = append(prefixes, p)
	}
	return ips, prefixes, nil
}

func newInternalUserEmail() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	uuid := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	return virtualKeyInternalUserPrefix + uuid + virtualKeyInternalUserSuffix, nil
}

type grantExec func(ctx context.Context, query string, args ...any) error

// insertGrants writes the grant rows for a key inside an open transaction.
// One INSERT per grant table carries every row (plan v16 K12): a key with 20
// grants costs two statements, not twenty.
func insertGrants(ctx context.Context, exec grantExec, keyID int64, scope VirtualKeyScopeInput) error {
	for _, g := range []struct {
		table string
		col   string
		ids   []int64
	}{
		{"api_key_provider_models", "provider_model_id", scope.ProviderModelIDs},
		{"api_key_routing_rules", "rule_id", scope.RuleIDs},
	} {
		if len(g.ids) == 0 {
			continue
		}
		var sb strings.Builder
		sb.WriteString(`INSERT INTO ` + g.table + `(api_key_id, ` + g.col + `) VALUES `)
		args := make([]any, 0, len(g.ids)*2)
		for i, id := range g.ids {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString("(?,?)")
			args = append(args, keyID, id)
		}
		if err := exec(ctx, sb.String(), args...); err != nil {
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}
	return nil
}

// createdVirtualKeyView builds the view of a key that was just inserted from
// the validated input, so a create runs no SELECT after its writes (plan v16
// K12). Grant ids are sorted like the table's ORDER BY col read.
func createdVirtualKeyView(id, userID int64, valid VirtualKeyInput, prefix, ts string) VirtualKeyView {
	createdAt, _ := platform.ParseTS(ts)
	scope := VirtualKeyScopeView{
		ProviderModelIDs: append([]int64(nil), valid.Scope.ProviderModelIDs...),
		RuleIDs:          append([]int64(nil), valid.Scope.RuleIDs...),
	}
	slices.Sort(scope.ProviderModelIDs)
	slices.Sort(scope.RuleIDs)
	allowed := valid.AllowedIPs
	if allowed == nil {
		allowed = make([]string, 0)
	}
	return VirtualKeyView{
		ID:           id,
		UserID:       userID,
		Name:         valid.Name,
		APIKeyPrefix: prefix,
		Status:       "active",
		ExpiresAt:    valid.ExpiresAt,
		Scope:        scope,
		Limits: VirtualKeyLimitsView{
			MaxTokens: valid.Limits.MaxTokens, MaxTokensPeriod: valid.Limits.MaxTokensPeriod,
			MaxRequests: valid.Limits.MaxRequests, MaxRequestsPeriod: valid.Limits.MaxRequestsPeriod,
			MaxIPs: valid.Limits.MaxIPs, MaxIPsPeriod: valid.Limits.MaxIPsPeriod,
		},
		AllowedIPs: append([]string(nil), allowed...),
		CreatedAt:  createdAt,
		UpdatedAt:  createdAt,
	}
}

func (s *Store) grantIDs(ctx context.Context, table, col string, keyID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+col+` FROM `+table+` WHERE api_key_id = ? ORDER BY `+col, keyID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	out := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

func grantMap(ctx context.Context, db *platform.DB, table, col string, page, pageSize int) (map[int64][]int64, error) {
	offset := paging.Offset(page, pageSize)
	rows, err := db.QueryContext(ctx, `SELECT g.api_key_id, g.`+col+`
		FROM `+table+` g
		JOIN (SELECT id FROM api_keys ORDER BY id LIMIT ? OFFSET ?) k ON k.id = g.api_key_id
		ORDER BY g.api_key_id, g.`+col, pageSize, offset)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	out := make(map[int64][]int64)
	for rows.Next() {
		var keyID, id int64
		if err := rows.Scan(&keyID, &id); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		out[keyID] = append(out[keyID], id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

func nonNilIDs(ids []int64) []int64 {
	if ids == nil {
		return make([]int64, 0)
	}
	return ids
}

const virtualKeyCols = `id, user_id, name, key_prefix, status, expires_at, revoked_at,
	max_tokens, max_tokens_period, max_requests, max_requests_period,
	max_ips, max_ips_period, allowed_ips_json, created_at, updated_at`

type vkScanner interface{ Scan(dest ...any) error }

func scanVirtualKey(row vkScanner) (VirtualKeyView, error) {
	var v VirtualKeyView
	var exp, revoked, updated *string
	var allowedJSON *string
	var created string
	if err := row.Scan(&v.ID, &v.UserID, &v.Name, &v.APIKeyPrefix, &v.Status,
		&exp, &revoked,
		&v.Limits.MaxTokens, &v.Limits.MaxTokensPeriod,
		&v.Limits.MaxRequests, &v.Limits.MaxRequestsPeriod,
		&v.Limits.MaxIPs, &v.Limits.MaxIPsPeriod,
		&allowedJSON, &created, &updated); err != nil {
		return VirtualKeyView{}, err
	}
	if exp != nil {
		if t, err := platform.ParseTS(*exp); err == nil {
			v.ExpiresAt = &t
		}
	}
	if revoked != nil {
		if t, err := platform.ParseTS(*revoked); err == nil {
			v.RevokedAt = &t
		}
	}
	v.CreatedAt, _ = platform.ParseTS(created)
	if updated != nil {
		v.UpdatedAt, _ = platform.ParseTS(*updated)
	} else {
		v.UpdatedAt = v.CreatedAt
	}
	if allowedJSON != nil && *allowedJSON != "" {
		raw, _, err := parseAllowedIPsJSON(*allowedJSON)
		if err != nil {
			return VirtualKeyView{}, err
		}
		v.AllowedIPs = raw
	}
	if v.AllowedIPs == nil {
		v.AllowedIPs = make([]string, 0)
	}
	v.Scope.ProviderModelIDs = make([]int64, 0)
	v.Scope.RuleIDs = make([]int64, 0)
	return v, nil
}
