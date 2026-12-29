package proxy

// Virtual key enforcement (ADR-10): allowed IPs, in-memory fixed-window rate
// limits (requests / distinct IPs / tokens) and scope checks. State is per
// process and per api_key_id: a restart resets the windows (accepted in
// ADR-10, the limits are a console gate, not billing).

import (
	"context"
	"errors"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/pkg/openaiapi"
)

// periodDuration maps the nine contract period codes to a duration.
func periodDuration(code string) time.Duration {
	switch code {
	case "1m":
		return time.Minute
	case "5m":
		return 5 * time.Minute
	case "15m":
		return 15 * time.Minute
	case "30m":
		return 30 * time.Minute
	case "1h":
		return time.Hour
	case "6h":
		return 6 * time.Hour
	case "1d":
		return 24 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	case "30d":
		return 30 * 24 * time.Hour
	default:
		return 0
	}
}

// windowStart is the fixed-window bucket start: floor(now/period) in UTC epoch
// time.
func windowStart(now time.Time, period time.Duration) int64 {
	if period <= 0 {
		return 0
	}
	return now.UnixNano() / int64(period)
}

// rateLimiterIdleTTL is the longest rate-limit window (30d): an entry not
// touched for longer than this can no longer affect any window and is dropped
// on the next sweep.
const rateLimiterIdleTTL = 30 * 24 * time.Hour

// rateLimiterPruneInterval bounds how often the idle sweep scans the window
// map: at most once a minute instead of on every take, so per-request cost no
// longer grows with the number of keys (the sweep itself stays O(n)).
const rateLimiterPruneInterval = time.Minute

type limitWindow struct {
	lastUsed  time.Time
	reqBucket int64
	requests  int64
	ipsBucket int64
	ips       map[string]struct{}
	tokBucket int64
	tokens    int64
}

type rateLimiter struct {
	mu        sync.Mutex
	windows   map[int64]*limitWindow // api_key_id -> state
	lastPrune time.Time
	prunes    int // completed sweeps (test observability)
	now       func() time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{windows: make(map[int64]*limitWindow), now: time.Now}
}

// pruneLocked drops entries idle for longer than rateLimiterIdleTTL, at most
// once per rateLimiterPruneInterval. Caller holds rl.mu.
func (rl *rateLimiter) pruneLocked(now time.Time) {
	if !rl.lastPrune.IsZero() && now.Sub(rl.lastPrune) < rateLimiterPruneInterval {
		return
	}
	rl.lastPrune = now
	rl.prunes++
	for id, w := range rl.windows {
		if now.Sub(w.lastUsed) > rateLimiterIdleTTL {
			delete(rl.windows, id)
		}
	}
}

// take evaluates the three limits for one incoming request and reserves the
// request + peer IP when allowed. Token spend is added later by addTokens once
// the provider reports usage (the in-flight request is never cut).
func (rl *rateLimiter) take(keyID int64, ip string, lim access.VirtualKeyLimitsView) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	rl.pruneLocked(now)
	if lim.MaxRequests == nil && lim.MaxIPs == nil && lim.MaxTokens == nil {
		// Unlimited now: a window left from an earlier policy is dead state.
		delete(rl.windows, keyID)
		return true
	}
	w := rl.windows[keyID]
	if w == nil {
		w = &limitWindow{ips: make(map[string]struct{})}
		rl.windows[keyID] = w
	}
	if w.ips == nil {
		w.ips = make(map[string]struct{})
	}
	w.lastUsed = now
	if lim.MaxRequests != nil {
		b := windowStart(now, periodDuration(*lim.MaxRequestsPeriod))
		if w.reqBucket != b || w.requests == 0 {
			w.reqBucket, w.requests = b, 0
		}
	}
	if lim.MaxIPs != nil {
		b := windowStart(now, periodDuration(*lim.MaxIPsPeriod))
		if w.ipsBucket != b {
			w.ipsBucket, w.ips = b, make(map[string]struct{})
		}
	}
	if lim.MaxTokens != nil {
		b := windowStart(now, periodDuration(*lim.MaxTokensPeriod))
		if w.tokBucket != b {
			w.tokBucket, w.tokens = b, 0
		}
	}

	if lim.MaxTokens != nil && w.tokens >= *lim.MaxTokens {
		return false
	}
	if lim.MaxRequests != nil && w.requests >= *lim.MaxRequests {
		return false
	}
	if lim.MaxIPs != nil {
		if _, seen := w.ips[ip]; !seen && int64(len(w.ips)) >= *lim.MaxIPs {
			return false
		}
	}
	if lim.MaxRequests != nil {
		w.requests++
	}
	if lim.MaxIPs != nil {
		w.ips[ip] = struct{}{}
	}
	w.lastUsed = now
	return true
}

// addTokens records provider-reported token usage after a completed request.
func (rl *rateLimiter) addTokens(keyID int64, lim access.VirtualKeyLimitsView, tokens int) {
	if lim.MaxTokens == nil || tokens <= 0 {
		return
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	rl.pruneLocked(now)
	w := rl.windows[keyID]
	if w == nil {
		w = &limitWindow{ips: make(map[string]struct{})}
		rl.windows[keyID] = w
	}
	b := windowStart(now, periodDuration(*lim.MaxTokensPeriod))
	if w.tokBucket != b {
		w.tokBucket, w.tokens = b, 0
	}
	w.tokens += int64(tokens)
	w.lastUsed = now
}

// ipAllowed checks the peer socket IP against the policy's allowed IP/CIDR
// list. An empty list allows every IP. X-Forwarded-For is never consulted:
// the single-binary deployment has no proxy chain in front (ADR-10).
func ipAllowed(peerIP string, allowed []netip.Prefix) bool {
	if len(allowed) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(peerIP))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range allowed {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// peerIP returns the socket peer IP, ignoring any forwarding header.
func peerIP(c fiber.Ctx) string {
	if rc := c.RequestCtx(); rc != nil {
		if ip := rc.RemoteIP(); ip != nil {
			return ip.String()
		}
	}
	return c.IP()
}

// checkVirtualKey enforces allowed IPs and the three rate limits, in contract
// order, before any upstream attempt. It returns (status, code, message);
// status 0 means allowed.
func (p *Proxy) checkVirtualKey(c fiber.Ctx, apiKeyID int64, policy access.VirtualKeyPolicy) (int, openaiapi.Code, string) {
	ip := peerIP(c)
	if !ipAllowed(ip, policy.AllowedIPs) {
		return 403, openaiapi.CodeIPNotAllowed, "IP client tidak diizinkan untuk API key ini"
	}
	if !p.limiter.take(apiKeyID, ip, policy.Limits) {
		return 429, openaiapi.CodeRateLimited, "rate limit API key terlampaui; coba lagi nanti"
	}
	return 0, "", ""
}

// modelPair binds a provider model to its provider and model name. It is the
// resolved form of a provider_models grant.
type modelPair struct {
	ProviderID int64
	Model      string
}

// grantedProviderModels resolves the policy's provider_model_id grants through
// the registry's current provider model list (read once per request by the
// caller). Dangling grants are dropped.
func (p *Proxy) grantedProviderModels(policy access.VirtualKeyPolicy, refs []registry.ModelRef) []modelPair {
	if len(policy.Scope.ProviderModelIDs) == 0 {
		return nil
	}
	byID := make(map[int64]modelPair, len(refs))
	for _, r := range refs {
		byID[r.ID] = modelPair{ProviderID: r.ProviderID, Model: r.Model}
	}
	out := make([]modelPair, 0, len(policy.Scope.ProviderModelIDs))
	for _, id := range policy.Scope.ProviderModelIDs {
		if pair, ok := byID[id]; ok {
			out = append(out, pair)
		}
	}
	return out
}

// scopeDecision evaluates the requested model against a restricted policy.
// It returns the granted provider ids for a raw model (empty when the request
// is a granted rule identifier, in which case the rule's hops are used) and
// whether the request is allowed.
func (p *Proxy) scopeDecision(policy access.VirtualKeyPolicy, model string, refs []registry.ModelRef, rules []registry.RoutingRule) (allowed bool, matchedRule bool, providers map[int64]struct{}) {
	want := strings.ToLower(strings.TrimSpace(model))

	// A granted rule identifier is allowed and uses the rule's hops.
	grantedRules := make(map[int64]struct{}, len(policy.Scope.RuleIDs))
	for _, id := range policy.Scope.RuleIDs {
		grantedRules[id] = struct{}{}
	}
	foundRule := false
	for _, r := range rules {
		if strings.ToLower(r.Identifier) != want {
			continue
		}
		foundRule = true
		if _, ok := grantedRules[r.ID]; ok {
			return true, true, nil
		}
		break
	}
	if foundRule {
		// It is a rule identifier, but not granted: do not fall back to a raw model.
		return false, false, nil
	}

	providers = make(map[int64]struct{})
	for _, pair := range p.grantedProviderModels(policy, refs) {
		if strings.ToLower(pair.Model) == want {
			providers[pair.ProviderID] = struct{}{}
		}
	}
	if len(providers) == 0 {
		return false, false, nil
	}
	return true, false, providers
}

// loadPolicy fetches the key policy; on error the request is rejected (never
// treated as unrestricted).
func (p *Proxy) loadPolicy(ctx context.Context, apiKeyID int64) (access.VirtualKeyPolicy, error) {
	pol, err := p.access.VirtualKeyPolicy(ctx, apiKeyID)
	if err != nil {
		if errors.Is(err, access.ErrNotFound) {
			return access.VirtualKeyPolicy{}, access.ErrInvalidKey
		}
		return access.VirtualKeyPolicy{}, err
	}
	return pol, nil
}

// scopedModelIDs filters O25's list for a restricted key: granted rule
// identifiers (sorted) followed by granted provider model names (sorted,
// deduplicated). Dangling grants (deleted rule/model) are dropped.
func (p *Proxy) scopedModelIDs(policy access.VirtualKeyPolicy, refs []registry.ModelRef, rules []registry.RoutingRule) []string {
	seen := make(map[string]struct{})
	ruleIDs := make(map[int64]struct{}, len(policy.Scope.RuleIDs))
	for _, id := range policy.Scope.RuleIDs {
		ruleIDs[id] = struct{}{}
	}
	ruleNames := make([]string, 0)
	for _, r := range rules {
		if _, ok := ruleIDs[r.ID]; !ok {
			continue
		}
		if _, dup := seen[r.Identifier]; dup {
			continue
		}
		seen[r.Identifier] = struct{}{}
		ruleNames = append(ruleNames, r.Identifier)
	}
	sort.Strings(ruleNames)

	modelNames := make([]string, 0)
	for _, pair := range p.grantedProviderModels(policy, refs) {
		if _, dup := seen[pair.Model]; dup {
			continue
		}
		seen[pair.Model] = struct{}{}
		modelNames = append(modelNames, pair.Model)
	}
	sort.Strings(modelNames)
	return append(ruleNames, modelNames...)
}
