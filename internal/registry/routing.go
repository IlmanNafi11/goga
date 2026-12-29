package registry

// Routing rules (ADR-9): a client-facing alias `identifier` with one target hop
// (position 0) and ordered fallback hops (position 1..N). Owned by Provider
// Registry (O19-O23). The proxy reads them through RoutingSnapshot and never
// touches the database (arch-check R2).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"time"

	"goga/internal/platform"
)

// ErrRuleNotFound is returned when a routing rule id does not exist
// (O21-O24 -> 404 not_found).
var ErrRuleNotFound = errors.New("registry: routing rule not found")

// maxFallbacks bounds a rule at 10 hops total: 1 target + 9 fallbacks.
const maxFallbacks = 9

// identifierPattern is the allowed rule identifier: lowercase letters, digits,
// hyphens and dots, 1..48 chars, starting with a letter or digit. SQLite has no
// regex CHECK, so this is enforced in Go (ErrValidation -> 422).
var identifierPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,47}$`)

// ValidateIdentifier checks the O20/O22 identifier format.
func ValidateIdentifier(identifier string) error {
	if !identifierPattern.MatchString(identifier) {
		return fmt.Errorf("%w: Use lowercase letters, digits, hyphens and dots (max 48).", ErrValidation)
	}
	return nil
}

// RoutingHopInput is one hop in an O20/O22 body.
type RoutingHopInput struct {
	ProviderID int64
	Model      string
}

// RoutingRuleInput is the O20/O22 write body: full replace of identifier,
// target and the ordered fallbacks.
type RoutingRuleInput struct {
	Identifier string
	Target     RoutingHopInput
	Fallbacks  []RoutingHopInput
}

// RoutingHopView is a hop in O19-O22 output. ProviderName is "" and
// ProviderMissing is true when the provider no longer exists (ADR-9: deleting
// a provider never deletes a rule; the hop stays displayed as missing).
type RoutingHopView struct {
	ProviderID      int64  `json:"provider_id"`
	ProviderName    string `json:"provider_name"`
	ProviderMissing bool   `json:"provider_missing"`
	Model           string `json:"model"`
}

// RoutingRuleView is O19-O22's output for one rule.
type RoutingRuleView struct {
	ID         int64            `json:"id"`
	Identifier string           `json:"identifier"`
	Target     RoutingHopView   `json:"target"`
	Fallbacks  []RoutingHopView `json:"fallbacks"`
	CreatedAt  string           `json:"created_at"`
	UpdatedAt  string           `json:"updated_at"`
}

// RoutingRulesPage is O19's output.
type RoutingRulesPage struct {
	Rules    []RoutingRuleView `json:"rules"`
	Total    int64             `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

// RouteHop is one hop in the proxy's routing snapshot.
type RouteHop struct {
	ProviderID   int64
	ProviderName string
	Model        string
}

// RoutingRule is one rule in the proxy's routing snapshot, hops ordered by
// position (0 = target, 1..N = fallbacks).
type RoutingRule struct {
	ID         int64
	Identifier string
	Hops       []RouteHop
}

// validateRuleInput validates identifier + every hop in order (target
// first). Provider existence and model registration are preloaded in two
// batch queries (R12-5), but error precedence is evaluated hop by hop in
// Go exactly as before: provider id, then model shape, then provider
// existence, then model registration — target before fallbacks in order.
func (s *Store) validateRuleInput(ctx context.Context, in RoutingRuleInput) (RoutingRuleInput, error) {
	identifier := strings.TrimSpace(in.Identifier)
	if err := ValidateIdentifier(identifier); err != nil {
		return RoutingRuleInput{}, err
	}
	if len(in.Fallbacks) > maxFallbacks {
		return RoutingRuleInput{}, fmt.Errorf("%w: A rule allows at most %d fallbacks.", ErrValidation, maxFallbacks)
	}
	hops := make([]RoutingHopInput, 0, len(in.Fallbacks)+1)
	hops = append(hops, in.Target)
	hops = append(hops, in.Fallbacks...)

	// Batch preload: existing providers and registered (provider, model)
	// pairs. Only hops with a parseable model contribute to the pair set;
	// shape errors are still reported in hop order below.
	ids := make([]int64, 0, len(hops))
	seen := make(map[int64]bool, len(hops))
	for _, hop := range hops {
		if hop.ProviderID > 0 && !seen[hop.ProviderID] {
			seen[hop.ProviderID] = true
			ids = append(ids, hop.ProviderID)
		}
	}
	exists, err := s.existingProviderIDs(ctx, ids)
	if err != nil {
		return RoutingRuleInput{}, err
	}
	pairs := make([]modelPair, 0, len(hops))
	pairSeen := make(map[modelPair]bool, len(hops))
	for _, hop := range hops {
		if hop.ProviderID <= 0 {
			continue
		}
		model, err := normalizeModelName(hop.Model)
		if err != nil {
			continue
		}
		key := modelPair{hop.ProviderID, model}
		if !pairSeen[key] {
			pairSeen[key] = true
			pairs = append(pairs, key)
		}
	}
	registered, err := s.registeredModelPairs(ctx, pairs)
	if err != nil {
		return RoutingRuleInput{}, err
	}

	out := RoutingRuleInput{Identifier: identifier, Fallbacks: make([]RoutingHopInput, 0, len(in.Fallbacks))}
	for i, hop := range hops {
		role := hopRole(i)
		if hop.ProviderID <= 0 {
			return RoutingRuleInput{}, fmt.Errorf("%w: %s provider is required", ErrValidation, role)
		}
		model, err := normalizeModelName(hop.Model)
		if err != nil {
			return RoutingRuleInput{}, fmt.Errorf("%w: %s %v", ErrValidation, role, err)
		}
		if !exists[hop.ProviderID] {
			return RoutingRuleInput{}, ErrNotFound
		}
		if !registered[modelPair{hop.ProviderID, model}] && !registeredCaseInsensitive(registered, hop.ProviderID, model) {
			return RoutingRuleInput{}, fmt.Errorf("%w: Model not found for this provider.", ErrValidation)
		}
		normHop := RoutingHopInput{ProviderID: hop.ProviderID, Model: model}
		if i == 0 {
			out.Target = normHop
		} else {
			out.Fallbacks = append(out.Fallbacks, normHop)
		}
	}
	return out, nil
}

func hopRole(i int) string {
	if i == 0 {
		return "target"
	}
	return fmt.Sprintf("fallback %d", i)
}

// existingProviderIDs loads the subset of ids present in providers in one
// query (R12-5). Empty input short-circuits with no query.
func (s *Store) existingProviderIDs(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM providers WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// modelPair is one (provider_id, model) lookup key for batch validation.
type modelPair struct {
	providerID int64
	model      string
}

// registeredModelPairs loads the subset of (provider_id, model) pairs that
// exist in provider_models in one query (R12-5). Matching is case
// insensitive on the model (COLLATE NOCASE), preserved by the caller via
// registeredCaseInsensitive when the exact-case pair is absent.
func (s *Store) registeredModelPairs(ctx context.Context, pairs []modelPair) (map[modelPair]bool, error) {
	out := make(map[modelPair]bool, len(pairs))
	if len(pairs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(pairs))
	args := make([]any, 0, 2*len(pairs))
	for i, pr := range pairs {
		placeholders[i] = "(?, ?)"
		args = append(args, pr.providerID, pr.model)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT provider_id, model FROM provider_models WHERE (provider_id, model) IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	for rows.Next() {
		var pid int64
		var m string
		if err := rows.Scan(&pid, &m); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		out[modelPair{pid, m}] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

func registeredCaseInsensitive(registered map[modelPair]bool, providerID int64, model string) bool {
	for k := range registered {
		if k.providerID == providerID && strings.EqualFold(k.model, model) {
			return true
		}
	}
	return false
}

func (s *Store) ruleExists(ctx context.Context, id int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM routing_rules WHERE id = ?`, id).Scan(&n); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n == 0 {
		return ErrRuleNotFound
	}
	return nil
}

// ListRules is O19: paginated routing rules ORDER BY id ASC, each with its
// target hop and ordered fallbacks.
func (s *Store) ListRules(ctx context.Context, page, pageSize int) (RoutingRulesPage, error) {
	if page < 1 {
		return RoutingRulesPage{}, fmt.Errorf("%w: page must be >= 1", ErrValidation)
	}
	if pageSize < 1 || pageSize > 100 {
		return RoutingRulesPage{}, fmt.Errorf("%w: page_size must be 1-100", ErrValidation)
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM routing_rules`).Scan(&total); err != nil {
		return RoutingRulesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	offset := (page - 1) * pageSize
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, identifier, created_at, updated_at FROM routing_rules ORDER BY id LIMIT ? OFFSET ?`, pageSize, offset)
	if err != nil {
		return RoutingRulesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rules := make([]RoutingRuleView, 0, pageSize)
	for rows.Next() {
		var rule RoutingRuleView
		if err := rows.Scan(&rule.ID, &rule.Identifier, &rule.CreatedAt, &rule.UpdatedAt); err != nil {
			rows.Close()
			return RoutingRulesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return RoutingRulesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rows.Close()

	if len(rules) > 0 {
		placeholders := make([]string, len(rules))
		args := make([]any, len(rules))
		index := make(map[int64]int, len(rules))
		for i, rule := range rules {
			placeholders[i] = "?"
			args[i] = rule.ID
			index[rule.ID] = i
			rules[i].Fallbacks = make([]RoutingHopView, 0)
		}
		hopRows, err := s.db.QueryContext(ctx, `
			SELECT h.rule_id, h.provider_id, COALESCE(p.name, ''), p.id IS NULL, h.model
			FROM routing_rule_hops h
			LEFT JOIN providers p ON p.id = h.provider_id
			WHERE h.rule_id IN (`+strings.Join(placeholders, ",")+`)
			ORDER BY h.rule_id, h.position`, args...)
		if err != nil {
			return RoutingRulesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		hasTarget := make(map[int64]bool, len(rules))
		for hopRows.Next() {
			var ruleID int64
			var hop RoutingHopView
			if err := hopRows.Scan(&ruleID, &hop.ProviderID, &hop.ProviderName, &hop.ProviderMissing, &hop.Model); err != nil {
				hopRows.Close()
				return RoutingRulesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
			}
			i, ok := index[ruleID]
			if !ok {
				continue
			}
			if !hasTarget[ruleID] {
				rules[i].Target = hop
				hasTarget[ruleID] = true
				continue
			}
			rules[i].Fallbacks = append(rules[i].Fallbacks, hop)
		}
		if err := hopRows.Err(); err != nil {
			hopRows.Close()
			return RoutingRulesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		hopRows.Close()
		for _, rule := range rules {
			if !hasTarget[rule.ID] {
				return RoutingRulesPage{}, fmt.Errorf("%w: routing rule %d has no target hop", ErrStoreUnavailable, rule.ID)
			}
		}
	}
	return RoutingRulesPage{Rules: rules, Total: total, Page: page, PageSize: pageSize}, nil
}

// GetRule is O21: reads one rule with its hops joined to provider names.
func (s *Store) GetRule(ctx context.Context, id int64) (RoutingRuleView, error) {
	var rule RoutingRuleView
	err := s.db.QueryRowContext(ctx,
		`SELECT id, identifier, created_at, updated_at FROM routing_rules WHERE id = ?`, id).
		Scan(&rule.ID, &rule.Identifier, &rule.CreatedAt, &rule.UpdatedAt)
	if errors.Is(err, platform.ErrNoRows) {
		return RoutingRuleView{}, ErrRuleNotFound
	}
	if err != nil {
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT h.provider_id, COALESCE(p.name, ''), p.id IS NULL, h.model
		FROM routing_rule_hops h
		LEFT JOIN providers p ON p.id = h.provider_id
		WHERE h.rule_id = ?
		ORDER BY h.position`, id)
	if err != nil {
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()

	rule.Fallbacks = make([]RoutingHopView, 0)
	first := true
	for rows.Next() {
		var hop RoutingHopView
		if err := rows.Scan(&hop.ProviderID, &hop.ProviderName, &hop.ProviderMissing, &hop.Model); err != nil {
			return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if first {
			rule.Target = hop
			first = false
			continue
		}
		rule.Fallbacks = append(rule.Fallbacks, hop)
	}
	if err := rows.Err(); err != nil {
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if first {
		return RoutingRuleView{}, fmt.Errorf("%w: routing rule %d has no target hop", ErrStoreUnavailable, id)
	}
	return rule, nil
}

// CreateRule is O20: inserts the rule at position 0 (target) and its fallbacks
// at 1..N, invalidates the proxy snapshot and returns the rule view.
func (s *Store) CreateRule(ctx context.Context, in RoutingRuleInput) (RoutingRuleView, error) {
	valid, err := s.validateRuleInput(ctx, in)
	if err != nil {
		return RoutingRuleView{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	ts := platform.FormatTS(time.Now())
	res, err := tx.ExecContext(ctx,
		`INSERT INTO routing_rules(identifier, created_at, updated_at) VALUES(?,?,?)`,
		valid.Identifier, ts, ts)
	if err != nil {
		if platform.IsUniqueViolation(err) {
			return RoutingRuleView{}, fmt.Errorf("%w: routing rule identifier already exists", ErrConflict)
		}
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	hops := append([]RoutingHopInput{valid.Target}, valid.Fallbacks...)
	for pos, hop := range hops {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO routing_rule_hops(rule_id, position, provider_id, model, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
			id, pos, hop.ProviderID, hop.Model, ts, ts); err != nil {
			return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}
	if err := tx.Commit(); err != nil {
		if platform.IsUniqueViolation(err) {
			return RoutingRuleView{}, fmt.Errorf("%w: routing rule identifier already exists", ErrConflict)
		}
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.Invalidate()
	return s.GetRule(ctx, id)
}

// UpdateRule is O22: full replace of identifier, target and fallbacks, then
// invalidate and return the final view.
func (s *Store) UpdateRule(ctx context.Context, id int64, in RoutingRuleInput) (RoutingRuleView, error) {
	if err := s.ruleExists(ctx, id); err != nil {
		return RoutingRuleView{}, err
	}
	valid, err := s.validateRuleInput(ctx, in)
	if err != nil {
		return RoutingRuleView{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	ts := platform.FormatTS(time.Now())
	res, err := tx.ExecContext(ctx,
		`UPDATE routing_rules SET identifier = ?, updated_at = ? WHERE id = ?`, valid.Identifier, ts, id)
	if err != nil {
		if platform.IsUniqueViolation(err) {
			return RoutingRuleView{}, fmt.Errorf("%w: routing rule identifier already exists", ErrConflict)
		}
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return RoutingRuleView{}, ErrRuleNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM routing_rule_hops WHERE rule_id = ?`, id); err != nil {
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	hops := append([]RoutingHopInput{valid.Target}, valid.Fallbacks...)
	for pos, hop := range hops {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO routing_rule_hops(rule_id, position, provider_id, model, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
			id, pos, hop.ProviderID, hop.Model, ts, ts); err != nil {
			return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}
	if err := tx.Commit(); err != nil {
		if platform.IsUniqueViolation(err) {
			return RoutingRuleView{}, fmt.Errorf("%w: routing rule identifier already exists", ErrConflict)
		}
		return RoutingRuleView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.Invalidate()
	return s.GetRule(ctx, id)
}

// DeleteRule is O23: deletes the rule (hops cascade) and invalidates the proxy
// snapshot. Unknown id is ErrRuleNotFound (not idempotent, like O17).
func (s *Store) DeleteRule(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM routing_rules WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRuleNotFound
	}
	s.Invalidate()
	return nil
}

// RoutingSnapshot returns every routing rule with its hops in position order,
// plus the shared cache generation (any provider, model or rule write bumps
// it). It never returns an error: on reload failure it keeps the last valid
// snapshot and records the error.
// RuleIdentifiers resolves a batch of rule ids to identifiers from the
// in-memory routing snapshot in one pass (R12-9). Unknown ids are omitted.
func (s *Store) RuleIdentifiers(ids []int64) map[int64]string {
	rules, _ := s.RoutingSnapshot()
	out := make(map[int64]string, len(ids))
	want := make(map[int64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	for _, rule := range rules {
		if want[rule.ID] {
			out[rule.ID] = rule.Identifier
		}
	}
	return out
}

func (s *Store) RoutingSnapshot() ([]RoutingRule, uint64) {
	s.mu.RLock()
	fresh, gen, snap := !s.routingDirty, s.generation, s.routingSnapshot
	s.mu.RUnlock()
	if !fresh {
		s.reloadRoutingOnce()
		s.mu.RLock()
		gen, snap = s.generation, s.routingSnapshot
		s.mu.RUnlock()
	}
	// Copy-on-write: rules and their hop slices are shared and read-only;
	// reload builds new slices and swaps them under the lock (O3).
	return snap, gen
}

// reloadRoutingOnce is the single-flight routing snapshot reload.
func (s *Store) reloadRoutingOnce() {
	s.routingReload.Lock()
	defer s.routingReload.Unlock()

	s.mu.RLock()
	stillDirty := s.routingDirty
	s.mu.RUnlock()
	if !stillDirty {
		return // someone reloaded while we waited
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.reloadTimeout)
	defer cancel()
	rules, err := s.loadRouting(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.routingDirty = false // keep the last valid snapshot; next Invalidate retries
		return
	}
	s.routingSnapshot = rules
	s.routingDirty = false
}

// loadRouting reads all rules and their hops joined to provider names. A hop
// whose provider was deleted keeps its provider_id with ProviderName "".
func (s *Store) loadRouting(ctx context.Context) ([]RoutingRule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.identifier, h.provider_id, COALESCE(p.name, ''), h.model
		FROM routing_rules r
		JOIN routing_rule_hops h ON h.rule_id = r.id
		LEFT JOIN providers p ON p.id = h.provider_id
		ORDER BY r.id, h.position`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	var out []RoutingRule
	for rows.Next() {
		var ruleID, providerID int64
		var identifier, providerName, model string
		if err := rows.Scan(&ruleID, &identifier, &providerID, &providerName, &model); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if len(out) == 0 || out[len(out)-1].ID != ruleID {
			out = append(out, RoutingRule{ID: ruleID, Identifier: identifier})
		}
		last := &out[len(out)-1]
		last.Hops = append(last.Hops, RouteHop{ProviderID: providerID, ProviderName: providerName, Model: model})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// ListAvailableModels is O25's data source: every routing rule identifier
// (ascending) followed by every provider_models model id (ascending),
// deduplicated (a rule identifier equal to a model id appears once).
func (s *Store) ListAvailableModels() ([]string, error) {
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	rows, err := s.db.Query(`SELECT identifier FROM routing_rules ORDER BY identifier`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rows.Close()
	sort.Strings(ids)

	modelIDs := make([]string, 0)
	rows, err = s.db.Query(`SELECT model FROM provider_models ORDER BY model`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		modelIDs = append(modelIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rows.Close()
	sort.Strings(modelIDs)
	return append(ids, modelIDs...), nil
}

// DecodeRoutingRuleInput parses an O20/O22 JSON body. A body that is not a
// JSON object at all is ErrInvalidBody (console answers 400 invalid_request);
// missing/invalid fields are left for validateRuleInput (422).
func DecodeRoutingRuleInput(body []byte) (RoutingRuleInput, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || trimmed[0] != '{' {
		return RoutingRuleInput{}, ErrInvalidBody
	}
	var raw struct {
		Identifier string `json:"identifier"`
		Target     *struct {
			ProviderID int64  `json:"provider_id"`
			Model      string `json:"model"`
		} `json:"target"`
		Fallbacks []struct {
			ProviderID int64  `json:"provider_id"`
			Model      string `json:"model"`
		} `json:"fallbacks"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return RoutingRuleInput{}, ErrInvalidBody
	}
	in := RoutingRuleInput{Identifier: raw.Identifier}
	if raw.Target != nil {
		in.Target = RoutingHopInput{ProviderID: raw.Target.ProviderID, Model: raw.Target.Model}
	}
	for _, fb := range raw.Fallbacks {
		in.Fallbacks = append(in.Fallbacks, RoutingHopInput{ProviderID: fb.ProviderID, Model: fb.Model})
	}
	return in, nil
}
