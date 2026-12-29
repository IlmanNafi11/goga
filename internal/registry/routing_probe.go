package registry

// Routing rule probe (O24, ADR-9): operator-triggered, synchronous probe of
// every hop of a rule in order (target then fallbacks) until one hop answers
// HTTP 200. Reuses probeOnce (O18) with a 30 s timeout per hop; never writes
// request_log and never touches the proxy's cooldown state.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"goga/internal/platform"
)

// RuleProbeHop is one hop's outcome inside an O24 response.
type RuleProbeHop struct {
	Hop          int    `json:"hop"`
	Role         string `json:"role"`
	ProviderID   int64  `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	Model        string `json:"model"`
	OK           bool   `json:"ok"`
	TTFTMS       int    `json:"ttft_ms"`
	LatencyMS    int    `json:"latency_ms"`
	HTTPStatus   int    `json:"http_status"`
	ErrorCode    string `json:"error_code"`
	Message      string `json:"message"`
}

// RuleProbeAnswered identifies the hop that answered HTTP 200.
type RuleProbeAnswered struct {
	Hop          int    `json:"hop"`
	Role         string `json:"role"`
	ProviderID   int64  `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	Model        string `json:"model"`
}

// RuleProbeResult is O24's output. OK is true only when some hop answered 200,
// in which case Answered is that hop; otherwise Answered is nil and every hop
// result is reported.
type RuleProbeResult struct {
	OK         bool               `json:"ok"`
	RuleID     int64              `json:"rule_id"`
	Identifier string             `json:"identifier"`
	Answered   *RuleProbeAnswered `json:"answered"`
	Hops       []RuleProbeHop     `json:"hops"`
}

// ProbeRule is O24: probe the rule's hops in position order until one answers
// HTTP 200. Unknown rule id -> ErrRuleNotFound. Operational failures per hop
// are reported inside the 200 result, never as an error.
func (s *Store) ProbeRule(ctx context.Context, ruleID int64) (RuleProbeResult, error) {
	view, err := s.GetRule(ctx, ruleID)
	if err != nil {
		return RuleProbeResult{}, err
	}
	hops := make([]RoutingHopView, 0, 1+len(view.Fallbacks))
	hops = append(hops, view.Target)
	hops = append(hops, view.Fallbacks...)

	// Preload provider names, registered models, connections and the live
	// set once (R12-6); hops still probe sequentially in order. A preload
	// failure must not abort the whole request: fall back to per-hop
	// lookups (the pre-R12-6 probeHop) so each hop still reports its own
	// outcome instead of a whole-request ErrStoreUnavailable.
	state, preloadErr := s.preloadProbeState(ctx, hops)
	if preloadErr != nil {
		return s.probeRulePerHop(ctx, view, hops)
	}

	out := RuleProbeResult{
		RuleID:     view.ID,
		Identifier: view.Identifier,
		Hops:       make([]RuleProbeHop, 0, len(hops)),
	}
	for i, hop := range hops {
		role := "fallback"
		if i == 0 {
			role = "target"
		}
		res := s.probeHopWithState(ctx, i, role, hop, state)
		out.Hops = append(out.Hops, res)
		if res.OK {
			out.OK = true
			out.Answered = &RuleProbeAnswered{
				Hop:          res.Hop,
				Role:         res.Role,
				ProviderID:   res.ProviderID,
				ProviderName: res.ProviderName,
				Model:        res.Model,
			}
			break
		}
	}
	return out, nil
}

// preloadProbeState loads provider names, registered models, connections
// and the live set in one batch per category (R12-6). Any failure returns
// an error so ProbeRule falls back to per-hop lookups instead of aborting.
func (s *Store) preloadProbeState(ctx context.Context, hops []RoutingHopView) (probeHopState, error) {
	providers, err := s.probeProviderNames(ctx, hops)
	if err != nil {
		return probeHopState{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	registered, err := s.registeredModelPairs(ctx, probeModelPairs(hops))
	if err != nil {
		return probeHopState{}, err
	}
	conns, err := s.probeConnectionsByProvider(ctx, hops)
	if err != nil {
		return probeHopState{}, err
	}
	live, err := s.probeLiveConnections(ctx)
	if err != nil {
		return probeHopState{}, err
	}
	return probeHopState{providers: providers, registered: registered, conns: conns, live: live}, nil
}

// probeRulePerHop is the pre-R12-6 path, used only when the preload fails:
// each hop does its own lookups and reports DB failures as per-hop
// provider_unavailable outcomes, never as a whole-request error.
func (s *Store) probeRulePerHop(ctx context.Context, view RoutingRuleView, hops []RoutingHopView) (RuleProbeResult, error) {
	out := RuleProbeResult{
		RuleID:     view.ID,
		Identifier: view.Identifier,
		Hops:       make([]RuleProbeHop, 0, len(hops)),
	}
	for i, hop := range hops {
		role := "fallback"
		if i == 0 {
			role = "target"
		}
		res := s.probeHop(ctx, i, role, hop)
		out.Hops = append(out.Hops, res)
		if res.OK {
			out.OK = true
			out.Answered = &RuleProbeAnswered{
				Hop:          res.Hop,
				Role:         res.Role,
				ProviderID:   res.ProviderID,
				ProviderName: res.ProviderName,
				Model:        res.Model,
			}
			break
		}
	}
	return out, nil
}

// probeHopState is the once-per-probe preload (R12-6): provider names,
// registered model pairs, enabled connections per provider, and the live
// set. Hops still run sequentially in order.
type probeHopState struct {
	providers  map[int64]string
	registered map[modelPair]bool
	conns      map[int64][]Connection
	live       []Connection
}

func probeModelPairs(hops []RoutingHopView) []modelPair {
	pairs := make([]modelPair, 0, len(hops))
	seen := make(map[modelPair]bool, len(hops))
	for _, hop := range hops {
		key := modelPair{hop.ProviderID, hop.Model}
		if !seen[key] {
			seen[key] = true
			pairs = append(pairs, key)
		}
	}
	return pairs
}

func (s *Store) probeProviderNames(ctx context.Context, hops []RoutingHopView) (map[int64]string, error) {
	ids := make([]int64, 0, len(hops))
	seen := make(map[int64]bool, len(hops))
	for _, hop := range hops {
		if !seen[hop.ProviderID] {
			seen[hop.ProviderID] = true
			ids = append(ids, hop.ProviderID)
		}
	}
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM providers WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// probeConnectionsByProvider loads enabled connections for all distinct
// providers in one query, decrypting secrets per row as before.
func (s *Store) probeConnectionsByProvider(ctx context.Context, hops []RoutingHopView) (map[int64][]Connection, error) {
	ids := make([]int64, 0, len(hops))
	seen := make(map[int64]bool, len(hops))
	for _, hop := range hops {
		if !seen[hop.ProviderID] {
			seen[hop.ProviderID] = true
			ids = append(ids, hop.ProviderID)
		}
	}
	out := make(map[int64][]Connection, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.provider_id, p.base_url, c.secret_enc, c.enabled, c.weight
		FROM connections c JOIN providers p ON p.id = c.provider_id
		WHERE p.id IN (`+strings.Join(placeholders, ",")+`) AND p.enabled = 1 AND c.enabled = 1
		ORDER BY c.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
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
		out[c.ProviderID] = append(out[c.ProviderID], c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// probeHop probes one hop with its own lookups (pre-R12-6 behaviour).
// A missing provider, an unregistered model, or a DB failure is a failed
// hop with http_status 0 and no upstream call; DB failures report
// provider_unavailable, never a whole-request error.
func (s *Store) probeHop(ctx context.Context, index int, role string, hop RoutingHopView) RuleProbeHop {
	base := RuleProbeHop{
		Hop: index, Role: role,
		ProviderID: hop.ProviderID, ProviderName: hop.ProviderName, Model: hop.Model,
	}
	var providerName string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM providers WHERE id = ?`, hop.ProviderID).Scan(&providerName)
	if errors.Is(err, platform.ErrNoRows) {
		base.ErrorCode = "provider_not_found"
		base.Message = "Provider not found."
		return base
	}
	if err != nil {
		base.ErrorCode = "provider_unavailable"
		base.Message = "Could not read provider."
		return base
	}
	base.ProviderName = providerName

	ok, err := s.modelRegistered(ctx, hop.ProviderID, hop.Model)
	if err != nil {
		base.ErrorCode = "provider_unavailable"
		base.Message = "Could not read model."
		return base
	}
	if !ok {
		base.ErrorCode = "not_found"
		base.Message = "Model not found at this provider."
		return base
	}

	conns, err := s.probeConnections(ctx, hop.ProviderID)
	if err != nil {
		base.ErrorCode = "provider_unavailable"
		base.Message = "Could not read connections."
		return base
	}
	if len(conns) == 0 {
		base.ErrorCode = "no_provider_configured"
		base.Message = "No enabled connection on this provider."
		return base
	}
	live, err := s.probeLiveConnections(ctx)
	if err != nil {
		base.ErrorCode = "provider_unavailable"
		base.Message = "Could not read connections."
		return base
	}
	picked := s.pickWeighted(conns, live)
	pr := s.probeOnce(ctx, hop.Model, picked)
	base.OK = pr.OK
	base.TTFTMS = pr.TTFTMS
	base.LatencyMS = pr.LatencyMS
	base.HTTPStatus = pr.HTTPStatus
	base.ErrorCode = pr.ErrorCode
	base.Message = pr.Message
	return base
}

// probeHopWithState runs one hop against the preloaded state. Errors
// preserve the old probeHop codes/messages and short-circuit the probe
// loop in the caller.
func (s *Store) probeHopWithState(ctx context.Context, index int, role string, hop RoutingHopView, st probeHopState) RuleProbeHop {
	base := RuleProbeHop{
		Hop: index, Role: role,
		ProviderID: hop.ProviderID, ProviderName: hop.ProviderName, Model: hop.Model,
	}
	providerName, ok := st.providers[hop.ProviderID]
	if !ok {
		base.ErrorCode = "provider_not_found"
		base.Message = "Provider not found."
		return base
	}
	base.ProviderName = providerName

	// Model still registered for that provider? Case-insensitive match,
	// as the old per-hop COLLATE NOCASE lookup.
	if !st.registered[modelPair{hop.ProviderID, hop.Model}] && !registeredCaseInsensitive(st.registered, hop.ProviderID, hop.Model) {
		base.ErrorCode = "not_found"
		base.Message = "Model not found at this provider."
		return base
	}

	conns := st.conns[hop.ProviderID]
	if len(conns) == 0 {
		base.ErrorCode = "no_provider_configured"
		base.Message = "No enabled connection on this provider."
		return base
	}
	picked := s.pickWeighted(conns, st.live)
	pr := s.probeOnce(ctx, hop.Model, picked)
	base.OK = pr.OK
	base.TTFTMS = pr.TTFTMS
	base.LatencyMS = pr.LatencyMS
	base.HTTPStatus = pr.HTTPStatus
	base.ErrorCode = pr.ErrorCode
	base.Message = pr.Message
	return base
}
