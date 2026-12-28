package registry

// Routing rule probe (O24, ADR-9): operator-triggered, synchronous probe of
// every hop of a rule in order (target then fallbacks) until one hop answers
// HTTP 200. Reuses probeOnce (O18) with a 30 s timeout per hop; never writes
// request_log and never touches the proxy's cooldown state.

import (
	"context"
	"errors"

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

// probeHop probes one hop. A missing provider, a model no longer registered
// for that provider, or a provider with no enabled connection is a failed hop
// with http_status 0 and no upstream call.
func (s *Store) probeHop(ctx context.Context, index int, role string, hop RoutingHopView) RuleProbeHop {
	base := RuleProbeHop{
		Hop: index, Role: role,
		ProviderID: hop.ProviderID, ProviderName: hop.ProviderName, Model: hop.Model,
	}
	// Provider still exists?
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

	// Model still registered for that provider?
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM provider_models WHERE provider_id = ? AND model = ? COLLATE NOCASE`,
		hop.ProviderID, hop.Model).Scan(&n); err != nil {
		base.ErrorCode = "provider_unavailable"
		base.Message = "Could not read model."
		return base
	}
	if n == 0 {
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
