// Package registry is the Provider Registry boundary: it owns providers and
// connections, encrypts connection secrets, and serves the proxy an in-memory
// snapshot invalidated by admin writes. Source of truth:
// docs/architecture/contracts.md (O3, O7) + building-blocks.md. Imports
// platform only; never fiber, never another core boundary.
package registry

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"goga/internal/platform"
)

var (
	ErrValidation       = errors.New("registry: validation failed")
	ErrConflict         = errors.New("registry: conflict")
	ErrNotFound         = errors.New("registry: not found")
	ErrStoreUnavailable = errors.New("registry: store unavailable")
)

// defaultReloadTimeout bounds a snapshot reload (O3: single-flight, 2 s).
const defaultReloadTimeout = 2 * time.Second

// Connection is one usable upstream credential in a snapshot (O3 output).
// Secret is for the upstream Authorization header only: never logged, never
// written to a response.
type Connection struct {
	ID         int64
	ProviderID int64
	BaseURL    string
	Secret     string
	Enabled    bool
	Weight     int
}

// ConnectionView is the console-facing connection: prefix only.
type ConnectionView struct {
	ID           int64  `json:"id"`
	APIKeyPrefix string `json:"api_key_prefix"`
	Enabled      bool   `json:"enabled"`
	Weight       int    `json:"weight"`
}

// ProviderView is the console-facing provider (O7 output).
type ProviderView struct {
	ID          int64            `json:"id"`
	Name        string           `json:"name"`
	BaseURL     string           `json:"base_url"`
	Enabled     bool             `json:"enabled"`
	Connections []ConnectionView `json:"connections"`
}

// ConnectionInput is one connection in an O7 PUT body. Empty APIKey on an
// existing ID means "unchanged" (the UI never pre-fills the secret).
type ConnectionInput struct {
	ID      int64
	APIKey  string
	Enabled bool
	Weight  *int // nil = omitted: default 10 on create, unchanged on update
}

// Store is the Provider Registry service.
type Store struct {
	db   *platform.DB
	aead *aead

	mu            sync.RWMutex
	generation    uint64
	conns         *snapshot[[]Connection]
	rules         *snapshot[[]RoutingRule]
	refs          *snapshot[map[int64]ModelRef]
	available     *snapshot[[]string]
	reloadTimeout time.Duration // read through the snapshots' timeout func

	probeTimeout time.Duration
	probeMu      sync.Mutex
	probeWeights map[int64]int
}

// New builds the Registry. key is GOGA_SECRET_KEY (32 bytes).
func New(db *platform.DB, key []byte) (*Store, error) {
	a, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, aead: a, reloadTimeout: defaultReloadTimeout, probeTimeout: defaultProbeTimeout}
	s.conns = &snapshot[[]Connection]{load: s.load, timeout: s.reloadTimeoutValue, failLog: "registry: snapshot reload failed, keeping last snapshot"}
	s.rules = &snapshot[[]RoutingRule]{load: s.loadRouting, timeout: s.reloadTimeoutValue}
	s.refs = &snapshot[map[int64]ModelRef]{load: s.loadModelRefs, timeout: s.reloadTimeoutValue}
	s.available = &snapshot[[]string]{load: s.loadAvailableModels, timeout: s.reloadTimeoutValue}
	return s, nil
}

// Invalidate marks the snapshot stale and bumps the generation. Called by the
// console after any provider/connection write (O7).
func (s *Store) Invalidate() {
	s.mu.Lock()
	s.generation++
	s.mu.Unlock()
}

// Snapshot is O3: a read-only copy of every enabled connection (provider and
// connection enabled) plus the cache generation. It never returns an error:
// on reload failure it serves the last valid snapshot and records the error.
func (s *Store) Snapshot() ([]Connection, uint64) {
	// Copy-on-write: the slice is shared and read-only; reload builds a new
	// one and swaps it (O3).
	gen := s.generationNow()
	return s.conns.get(gen), gen
}

// load reads enabled connections joined to enabled providers and decrypts
// each secret. Runs outside the store lock (DB I/O).
func (s *Store) load(ctx context.Context) ([]Connection, error) {
	return s.loadConnections(ctx, nil)
}

// loadConnections is the one query for usable connections: every enabled
// connection of an enabled provider, ordered by id, secrets decrypted. A nil
// providerID selects all providers (the snapshot); a non-nil id selects only
// that provider (probe, discover, rule probe). One SQL shape and one decrypt
// path, so a filter change lands in one place (#33).
func (s *Store) loadConnections(ctx context.Context, providerID *int64) ([]Connection, error) {
	query := `
		SELECT c.id, c.provider_id, p.base_url, c.secret_enc, c.enabled, c.weight
		FROM connections c JOIN providers p ON p.id = c.provider_id
		WHERE p.enabled = 1 AND c.enabled = 1`
	args := []any{}
	if providerID != nil {
		query += ` AND p.id = ?`
		args = append(args, *providerID)
	}
	query += ` ORDER BY c.id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		var c Connection
		var sealed []byte
		var enabled int
		if err := rows.Scan(&c.ID, &c.ProviderID, &c.BaseURL, &sealed, &enabled, &c.Weight); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		plain, err := s.aead.open(sealed, aad(c.ID, c.ProviderID))
		if err != nil {
			return nil, err
		}
		c.Secret = string(plain)
		c.Enabled = enabled == 1
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// aad binds ciphertext to its connection row, so a blob copied to another row
// does not decrypt.
func aad(connID, providerID int64) []byte {
	return []byte("connections:" + strconv.FormatInt(connID, 10) + ":" + strconv.FormatInt(providerID, 10))
}

// SaveProvider is O7: create (id=0) or fully update a provider and its
// connections, then Invalidate. It never returns a secret. enabled is
// optional (default true) and persisted on the provider row. conns may be
// empty: the console creates a provider first and adds keys afterwards
// (specs/providers.md); a provider without connections is skipped by routing.
func (s *Store) SaveProvider(ctx context.Context, id int64, name, baseURL string, conns []ConnectionInput, enabledArg ...bool) (ProviderView, error) {
	name = strings.TrimSpace(name)
	baseURL = strings.TrimSpace(baseURL)
	if name == "" {
		return ProviderView{}, fmt.Errorf("%w: name is required", ErrValidation)
	}
	if !(strings.HasPrefix(baseURL, "https://") || strings.HasPrefix(baseURL, "http://localhost:")) {
		return ProviderView{}, fmt.Errorf("%w: base_url must be https:// or http://localhost", ErrValidation)
	}
	enabled := 1
	if len(enabledArg) > 0 && !enabledArg[0] {
		enabled = 0
	}
	for _, in := range conns {
		if in.Weight != nil && (*in.Weight < 1 || *in.Weight > 100) {
			return ProviderView{}, fmt.Errorf("%w: weight must be an integer from 1 to 100", ErrValidation)
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	ts := platform.FormatTS(time.Now())
	if id == 0 {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO providers(name, base_url, enabled, created_at, updated_at) VALUES(?,?,?,?,?)`,
			name, baseURL, enabled, ts, ts)
		if err != nil {
			if platform.IsUniqueViolation(err) {
				return ProviderView{}, fmt.Errorf("%w: provider name already exists", ErrConflict)
			}
			return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	} else {
		res, err := tx.ExecContext(ctx,
			`UPDATE providers SET name = ?, base_url = ?, enabled = ?, updated_at = ? WHERE id = ?`, name, baseURL, enabled, ts, id)
		if err != nil {
			if platform.IsUniqueViolation(err) {
				return ProviderView{}, fmt.Errorf("%w: provider name already exists", ErrConflict)
			}
			return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ProviderView{}, ErrNotFound
		}
	}

	if err := s.saveConnections(ctx, tx, id, conns, ts); err != nil {
		return ProviderView{}, err
	}
	if err := tx.Commit(); err != nil {
		if platform.IsUniqueViolation(err) {
			return ProviderView{}, fmt.Errorf("%w: unique constraint", ErrConflict)
		}
		return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.Invalidate()
	return s.GetProvider(ctx, id)
}

// saveConnections applies a full-replace connection list inside the SaveProvider
// transaction: existing connections not mentioned are deleted, updated
// connections keep their id (and secret when APIKey is empty), and new
// connections get an id first then their sealed secret.
func (s *Store) saveConnections(ctx context.Context, tx *platform.Tx, providerID int64, conns []ConnectionInput, ts string) error {
	// Batch (R12-7): one SELECT of the provider's existing ids, validated
	// against the requested ids in Go, then one DELETE ... IN for the rest.
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM connections WHERE provider_id = ?`, providerID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	existing := make(map[int64]bool)
	for rows.Next() {
		var cid int64
		if err := rows.Scan(&cid); err != nil {
			rows.Close()
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		existing[cid] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rows.Close()
	keep := make(map[int64]bool, len(conns))
	for _, in := range conns {
		if in.ID == 0 {
			continue
		}
		if !existing[in.ID] {
			return fmt.Errorf("%w: connection %d not under provider %d", ErrValidation, in.ID, providerID)
		}
		keep[in.ID] = true
	}
	var drop []int64
	for cid := range existing {
		if !keep[cid] {
			drop = append(drop, cid)
		}
	}
	if len(drop) > 0 {
		in, args := platform.InClause(drop)
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM connections WHERE id IN (`+in+`)`, args...); err != nil {
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}

	for _, in := range conns {
		enabled := 0
		if in.Enabled {
			enabled = 1
		}
		if in.ID != 0 {
			if err := s.updateConnection(ctx, tx, providerID, in, enabled, ts); err != nil {
				return err
			}
			continue
		}
		if err := s.insertConnection(ctx, tx, providerID, in, enabled, ts); err != nil {
			return err
		}
	}
	return nil
}

// updateConnection updates one existing connection in place.
func (s *Store) updateConnection(ctx context.Context, tx *platform.Tx, providerID int64, in ConnectionInput, enabled int, ts string) error {
	sets := []string{"enabled = ?", "updated_at = ?"}
	args := []any{enabled, ts}
	if in.Weight != nil {
		sets = append(sets, "weight = ?")
		args = append(args, *in.Weight)
	}
	if in.APIKey != "" {
		sealed, err := s.aead.seal([]byte(in.APIKey), aad(in.ID, providerID))
		if err != nil {
			return err
		}
		sets = append(sets, "secret_enc = ?", "secret_fingerprint = ?", "api_key_prefix = ?")
		args = append(args, sealed, fingerprint(in.APIKey), prefixOf(in.APIKey))
	}
	args = append(args, in.ID)
	if _, err := tx.ExecContext(ctx,
		`UPDATE connections SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
		if platform.IsUniqueViolation(err) {
			return fmt.Errorf("%w: connection secret already exists for this provider", ErrConflict)
		}
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return nil
}

// insertConnection creates a new connection: id first (AAD binds to it), then
// encrypt and store the secret.
func (s *Store) insertConnection(ctx context.Context, tx *platform.Tx, providerID int64, in ConnectionInput, enabled int, ts string) error {
	weight := 10
	if in.Weight != nil {
		weight = *in.Weight
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO connections(provider_id, secret_enc, secret_fingerprint, api_key_prefix, enabled, weight, created_at, updated_at)
		 VALUES(?, X'', ?, ?, ?, ?, ?, ?)`,
		providerID, fingerprint(in.APIKey), prefixOf(in.APIKey), enabled, weight, ts, ts)
	if err != nil {
		if platform.IsUniqueViolation(err) {
			return fmt.Errorf("%w: connection secret already exists for this provider", ErrConflict)
		}
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	cid, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if in.APIKey == "" {
		return fmt.Errorf("%w: api_key required for new connection", ErrValidation)
	}
	sealed, err := s.aead.seal([]byte(in.APIKey), aad(cid, providerID))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE connections SET secret_enc = ? WHERE id = ?`, sealed, cid); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return nil
}

// DeleteProvider removes a provider and its connections (ON DELETE CASCADE)
// and invalidates the proxy snapshot. Unknown id is ErrNotFound.
func (s *Store) DeleteProvider(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM providers WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.Invalidate()
	return nil
}

// GetProvider reads one provider with prefix-only connections.
func (s *Store) GetProvider(ctx context.Context, id int64) (ProviderView, error) {
	var p ProviderView
	var enabled int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, base_url, enabled FROM providers WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.BaseURL, &enabled)
	if errors.Is(err, platform.ErrNoRows) {
		return ProviderView{}, ErrNotFound
	}
	if err != nil {
		return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	p.Enabled = enabled == 1
	p.Connections = []ConnectionView{}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, api_key_prefix, enabled, weight FROM connections WHERE provider_id = ? ORDER BY id`, id)
	if err != nil {
		return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	for rows.Next() {
		var c ConnectionView
		var ce int
		if err := rows.Scan(&c.ID, &c.APIKeyPrefix, &ce, &c.Weight); err != nil {
			return ProviderView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		c.Enabled = ce == 1
		p.Connections = append(p.Connections, c)
	}
	return p, rows.Err()
}

// ListProviders returns all providers (console) in two queries: the providers
// themselves, then every connection grouped by provider.
// GrantPair is one (provider_id, model) grant target validated in a batch.
type GrantPair struct {
	ProviderID int64
	Model      string
}

// GrantRefs is the outcome of one batched grant validation: the provider ids,
// (provider_id, lower(model)) pairs and rule ids that exist. Callers check
// their input against these sets in their own order, so a missing target is
// still reported for the first offending entry, as a per-item lookup would
// (plan v16 K4).
type GrantRefs struct {
	Providers map[int64]bool
	Models    map[GrantPair]int64 // key: ProviderID + strings.ToLower(Model)
	Rules     map[int64]bool
}

// ValidateGrants resolves every grant target of a virtual key in one
// transaction: at most one query per category (providers, provider models,
// routing rules), instead of two or more per grant.
func (s *Store) ValidateGrants(ctx context.Context, providerIDs []int64, pairs []GrantPair, ruleIDs []int64) (GrantRefs, error) {
	refs := GrantRefs{
		Providers: make(map[int64]bool, len(providerIDs)),
		Models:    make(map[GrantPair]int64, len(pairs)),
		Rules:     make(map[int64]bool, len(ruleIDs)),
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	if len(providerIDs) > 0 {
		in, args := platform.InClause(providerIDs)
		rows, err := tx.QueryContext(ctx, `SELECT id FROM providers WHERE id IN (`+in+`)`, args...)
		if err != nil {
			return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
			}
			refs.Providers[id] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		rows.Close()
	}
	if len(pairs) > 0 {
		placeholders := platform.InClauseRows(len(pairs), 2)
		args := make([]any, 0, 2*len(pairs))
		for _, pr := range pairs {
			args = append(args, pr.ProviderID, pr.Model)
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT id, provider_id, model FROM provider_models WHERE (provider_id, model) IN (`+placeholders+`)`, args...)
		if err != nil {
			return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		for rows.Next() {
			var id, pid int64
			var model string
			if err := rows.Scan(&id, &pid, &model); err != nil {
				rows.Close()
				return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
			}
			refs.Models[GrantPair{ProviderID: pid, Model: strings.ToLower(model)}] = id
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		rows.Close()
	}
	if len(ruleIDs) > 0 {
		in, args := platform.InClause(ruleIDs)
		rows, err := tx.QueryContext(ctx, `SELECT id FROM routing_rules WHERE id IN (`+in+`)`, args...)
		if err != nil {
			return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
			}
			refs.Rules[id] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		rows.Close()
	}
	if err := tx.Commit(); err != nil {
		return GrantRefs{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return refs, nil
}

// ProviderNames resolves a batch of provider ids to display names in one
// query (R12-9). Unknown ids are omitted.
func (s *Store) ProviderNames(ctx context.Context, ids []int64) (map[int64]string, error) {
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
		`SELECT id, name FROM providers WHERE id IN (`+in+`)`, args...)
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

func (s *Store) ListProviders(ctx context.Context) ([]ProviderView, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, base_url, enabled FROM providers ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	out := make([]ProviderView, 0)
	index := make(map[int64]int)
	for rows.Next() {
		var p ProviderView
		var enabled int
		if err := rows.Scan(&p.ID, &p.Name, &p.BaseURL, &enabled); err != nil {
			rows.Close()
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		p.Enabled = enabled == 1
		p.Connections = []ConnectionView{}
		index[p.ID] = len(out)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rows.Close()

	connRows, err := s.db.QueryContext(ctx,
		`SELECT id, provider_id, api_key_prefix, enabled, weight FROM connections ORDER BY provider_id, id`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer connRows.Close()
	for connRows.Next() {
		var cv ConnectionView
		var providerID int64
		var enabled int
		if err := connRows.Scan(&cv.ID, &providerID, &cv.APIKeyPrefix, &enabled, &cv.Weight); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		cv.Enabled = enabled == 1
		if i, ok := index[providerID]; ok {
			out[i].Connections = append(out[i].Connections, cv)
		}
	}
	if err := connRows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// prefixOf keeps at most 16 chars (schema CHECK) of a secret for display.
func prefixOf(secret string) string {
	const n = 12
	if len(secret) < n {
		return secret
	}
	return secret[:n]
}
