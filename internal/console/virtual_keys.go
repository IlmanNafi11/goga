package console

// Virtual keys admin API (ADR-10, contracts O26-O30): list, create, get,
// full-replace update and soft revoke under /admin/api/virtual-keys. The
// console is the only place that validates grant targets across Access and
// Registry before writing; the view joins Access grants with Registry
// provider/model/rule names.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/pkg/openaiapi"
)

type virtualKeyScopeProviderView struct {
	ProviderID      int64    `json:"provider_id"`
	ProviderName    string   `json:"provider_name"`
	ProviderMissing bool     `json:"provider_missing"`
	Models          []string `json:"models"`
}

type virtualKeyScopeModelView struct {
	ProviderID      int64  `json:"provider_id"`
	ProviderName    string `json:"provider_name"`
	ProviderMissing bool   `json:"provider_missing"`
	Model           string `json:"model"`
}

type virtualKeyScopeRuleView struct {
	ID         int64  `json:"id"`
	Identifier string `json:"identifier"`
}

type virtualKeyScopeView struct {
	Providers    []virtualKeyScopeProviderView `json:"providers"`
	Models       []virtualKeyScopeModelView    `json:"models"`
	RoutingRules []virtualKeyScopeRuleView     `json:"routing_rules"`
}

type virtualKeyLimitsView struct {
	MaxTokens         *int64  `json:"max_tokens"`
	MaxTokensPeriod   *string `json:"max_tokens_period"`
	MaxRequests       *int64  `json:"max_requests"`
	MaxRequestsPeriod *string `json:"max_requests_period"`
	MaxIPs            *int64  `json:"max_ips"`
	MaxIPsPeriod      *string `json:"max_ips_period"`
}

// virtualKeyView is O26/O28/O29's response shape.
type virtualKeyView struct {
	ID           int64                `json:"id"`
	UserID       int64                `json:"user_id"`
	Name         string               `json:"name"`
	APIKeyPrefix string               `json:"api_key_prefix"`
	Status       string               `json:"status"`
	ExpiresAt    *string              `json:"expires_at"`
	RevokedAt    *string              `json:"revoked_at"`
	Scope        virtualKeyScopeView  `json:"scope"`
	Limits       virtualKeyLimitsView `json:"limits"`
	AllowedIPs   []string             `json:"allowed_ips"`
	CreatedAt    string               `json:"created_at"`
	UpdatedAt    string               `json:"updated_at"`
}

// issuedVirtualKeyView is O27's 201 body: the plaintext key appears only here.
type issuedVirtualKeyView struct {
	ID           int64                `json:"id"`
	UserID       int64                `json:"user_id"`
	Name         string               `json:"name"`
	APIKey       string               `json:"api_key"`
	APIKeyPrefix string               `json:"api_key_prefix"`
	ExpiresAt    *string              `json:"expires_at"`
	Scope        virtualKeyScopeView  `json:"scope"`
	Limits       virtualKeyLimitsView `json:"limits"`
	AllowedIPs   []string             `json:"allowed_ips"`
	CreatedAt    string               `json:"created_at"`
}

// handleVirtualKeys serves O26-O30.
func (k *Console) handleVirtualKeys(c fiber.Ctx, rest string) error {
	trimmed := strings.Trim(rest, "/")
	if trimmed == "" {
		switch c.Method() {
		case fiber.MethodGet:
			return k.listVirtualKeys(c)
		case fiber.MethodPost:
			return k.createVirtualKey(c)
		default:
			return k.notFound(c)
		}
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) != 1 {
		return k.notFound(c)
	}
	id, ok, err := k.parseIDOrFail(c, parts[0], "id virtual key tidak valid", false)
	if !ok {
		return err
	}
	switch c.Method() {
	case fiber.MethodGet:
		view, err := k.getVirtualKey(c, id)
		if err != nil {
			return k.failAccess(c, err)
		}
		return c.JSON(view)
	case fiber.MethodPut:
		return k.updateVirtualKey(c, id)
	case fiber.MethodDelete:
		if err := k.deps.Access.RevokeVirtualKey(c.Context(), id); err != nil {
			return k.failAccess(c, err)
		}
		return c.SendStatus(204)
	default:
		return k.notFound(c)
	}
}

func (k *Console) listVirtualKeys(c fiber.Ctx) error {
	page, pageSize, msg := parsePageQuery(c)
	if msg != "" {
		return failCode(c, 422, openaiapi.CodeValidationFailed, msg)
	}
	keys, err := k.deps.Access.ListVirtualKeys(c.Context(), page, pageSize)
	if err != nil {
		return k.failAccess(c, err)
	}
	lookup := k.newVirtualKeyLookup(c)
	views := make([]virtualKeyView, 0, len(keys.VirtualKeys))
	for _, kv := range keys.VirtualKeys {
		views = append(views, k.buildVirtualKeyView(kv, lookup))
	}
	return c.JSON(fiber.Map{
		"virtual_keys": views,
		"total":        keys.Total,
		"page":         keys.Page,
		"page_size":    keys.PageSize,
	})
}

func (k *Console) createVirtualKey(c fiber.Ctx) error {
	body, ok, err := decodeBodyOrFail(k, c, "virtual key",
		func(raw []byte) (virtualKeyBody, error) { return decodeVirtualKeyBody(raw, true) }, k.failAccess)
	if !ok {
		return err
	}
	in, err := k.resolveVirtualKeyInput(c, body)
	if err != nil {
		return k.renderVirtualKeyError(c, err)
	}
	issued, err := k.deps.Access.CreateVirtualKey(c.Context(), in)
	if err != nil {
		return k.failAccess(c, err)
	}
	// CreateVirtualKey already returns the created row, so the response is
	// built from it: no second GetVirtualKey after the write (plan v16 K12).
	view := k.buildVirtualKeyView(access.VirtualKeyView{
		ID:           issued.ID,
		UserID:       issued.UserID,
		Name:         issued.Name,
		APIKeyPrefix: issued.APIKeyPrefix,
		Status:       issued.Status,
		ExpiresAt:    issued.ExpiresAt,
		Scope:        issued.Scope,
		Limits:       issued.Limits,
		AllowedIPs:   issued.AllowedIPs,
		CreatedAt:    issued.CreatedAt,
	}, k.newVirtualKeyLookup(c))
	c.Status(201)
	return c.JSON(issuedVirtualKeyView{
		ID:           view.ID,
		UserID:       view.UserID,
		Name:         view.Name,
		APIKey:       issued.APIKey,
		APIKeyPrefix: view.APIKeyPrefix,
		ExpiresAt:    view.ExpiresAt,
		Scope:        view.Scope,
		Limits:       view.Limits,
		AllowedIPs:   view.AllowedIPs,
		CreatedAt:    view.CreatedAt,
	})
}

func (k *Console) updateVirtualKey(c fiber.Ctx, id int64) error {
	body, ok, err := decodeBodyOrFail(k, c, "virtual key",
		func(raw []byte) (virtualKeyBody, error) { return decodeVirtualKeyBody(raw, false) }, k.failAccess)
	if !ok {
		return err
	}
	in, err := k.resolveVirtualKeyInput(c, body)
	if err != nil {
		return k.renderVirtualKeyError(c, err)
	}
	view, err := k.deps.Access.UpdateVirtualKey(c.Context(), id, in)
	if err != nil {
		return k.failAccess(c, err)
	}
	return c.JSON(k.buildVirtualKeyView(view, k.newVirtualKeyLookup(c)))
}

func (k *Console) getVirtualKey(c fiber.Ctx, id int64) (virtualKeyView, error) {
	kv, err := k.deps.Access.GetVirtualKey(c.Context(), id)
	if err != nil {
		return virtualKeyView{}, err
	}
	return k.buildVirtualKeyView(kv, k.newVirtualKeyLookup(c)), nil
}

// virtualKeyLookup is the Registry reference data needed to render virtual
// key views: provider names, provider model refs and routing rule ids. Each
// piece is loaded at most once per request and only when a view needs it, so
// a key with no model grants never lists providers and a key with no rule
// grants never snapshots rules (#34).
type virtualKeyLookup struct {
	ctx           context.Context
	registry      *registry.Store
	loaded        uint8
	providerNames map[int64]string
	refByID       map[int64]registry.ModelRef
	ruleNames     map[int64]string
}

const (
	lookupLoadedRefs uint8 = 1 << iota
	lookupLoadedRules
)

func (k *Console) newVirtualKeyLookup(c fiber.Ctx) *virtualKeyLookup {
	return &virtualKeyLookup{ctx: c.Context(), registry: k.deps.Registry}
}

// providers returns the provider id -> name map for the given provider ids.
// Only ids not resolved yet are queried (one batched query per call), so a
// page whose keys reference different providers still resolves all of them
// while a key with no model grants never queries providers at all (#34).
func (l *virtualKeyLookup) providers(providerIDs []int64) map[int64]string {
	missing := make([]int64, 0, len(providerIDs))
	for _, id := range providerIDs {
		if _, ok := l.providerNames[id]; !ok {
			missing = appendUniqueInt64(missing, id)
		}
	}
	if len(missing) > 0 {
		if names, err := l.registry.ProviderNames(l.ctx, missing); err == nil {
			if l.providerNames == nil {
				l.providerNames = make(map[int64]string, len(names))
			}
			for id, name := range names {
				l.providerNames[id] = name
			}
		}
	}
	return l.providerNames
}

// refs returns the provider_models.id -> ref map from the registry's cached
// by-id index, loaded on first use. A failed load is remembered as an empty
// map for this request only (every grant then reads as dangling); the console
// is a read path and has no 503 envelope to return here.
func (l *virtualKeyLookup) refs() map[int64]registry.ModelRef {
	if l.loaded&lookupLoadedRefs == 0 {
		l.loaded |= lookupLoadedRefs
		refs, _ := l.registry.ProviderModelRefsByID()
		l.refByID = refs
	}
	return l.refByID
}

// rules returns the routing rule id -> identifier map from the in-memory
// routing snapshot once per request (R12-9), loading it on first use.
func (l *virtualKeyLookup) rules() map[int64]string {
	if l.loaded&lookupLoadedRules == 0 {
		l.loaded |= lookupLoadedRules
		rules, _ := l.registry.RoutingSnapshot()
		if len(rules) > 0 {
			l.ruleNames = make(map[int64]string, len(rules))
			for _, r := range rules {
				l.ruleNames[r.ID] = r.Identifier
			}
		}
	}
	return l.ruleNames
}

// buildVirtualKeyView joins Access grants with Registry provider/model/rule
// names from the request's lookup. A provider_model_id that no longer resolves
// (provider/model deleted) stays listed with provider_missing: true and is
// excluded from the grouped providers view; a deleted rule grant is omitted
// from routing_rules.
func (k *Console) buildVirtualKeyView(kv access.VirtualKeyView, lookup *virtualKeyLookup) virtualKeyView {
	var providerNames map[int64]string
	var refByID map[int64]registry.ModelRef
	var ruleNames map[int64]string
	if len(kv.Scope.ProviderModelIDs) > 0 {
		refByID = lookup.refs()
	}
	if len(kv.Scope.RuleIDs) > 0 {
		ruleNames = lookup.rules()
	}

	scope := virtualKeyScopeView{
		Providers:    make([]virtualKeyScopeProviderView, 0),
		Models:       make([]virtualKeyScopeModelView, 0, len(kv.Scope.ProviderModelIDs)),
		RoutingRules: make([]virtualKeyScopeRuleView, 0, len(kv.Scope.RuleIDs)),
	}
	groupIndex := make(map[int64]int)
	for _, id := range kv.Scope.ProviderModelIDs {
		ref, ok := refByID[id]
		if !ok {
			scope.Models = append(scope.Models, virtualKeyScopeModelView{
				ProviderID: 0, ProviderName: "", ProviderMissing: true, Model: "",
			})
			continue
		}
		if providerNames == nil {
			providerIDs := make([]int64, 0, len(kv.Scope.ProviderModelIDs))
			for _, id := range kv.Scope.ProviderModelIDs {
				if r, ok := refByID[id]; ok {
					providerIDs = appendUniqueInt64(providerIDs, r.ProviderID)
				}
			}
			providerNames = lookup.providers(providerIDs)
		}
		name, exists := providerNames[ref.ProviderID]
		scope.Models = append(scope.Models, virtualKeyScopeModelView{
			ProviderID:      ref.ProviderID,
			ProviderName:    name,
			ProviderMissing: !exists,
			Model:           ref.Model,
		})
		idx, seen := groupIndex[ref.ProviderID]
		if !seen {
			scope.Providers = append(scope.Providers, virtualKeyScopeProviderView{
				ProviderID: ref.ProviderID, ProviderName: name, ProviderMissing: !exists,
				Models: make([]string, 0),
			})
			idx = len(scope.Providers) - 1
			groupIndex[ref.ProviderID] = idx
		}
		scope.Providers[idx].Models = append(scope.Providers[idx].Models, ref.Model)
	}
	for _, id := range kv.Scope.RuleIDs {
		if ident, ok := ruleNames[id]; ok {
			scope.RoutingRules = append(scope.RoutingRules, virtualKeyScopeRuleView{ID: id, Identifier: ident})
		}
	}

	allowed := kv.AllowedIPs
	if allowed == nil {
		allowed = make([]string, 0)
	}
	return virtualKeyView{
		ID:           kv.ID,
		UserID:       kv.UserID,
		Name:         kv.Name,
		APIKeyPrefix: kv.APIKeyPrefix,
		Status:       kv.Status,
		ExpiresAt:    formatTimePtr(kv.ExpiresAt),
		RevokedAt:    formatTimePtr(kv.RevokedAt),
		Scope:        scope,
		Limits: virtualKeyLimitsView{
			MaxTokens: kv.Limits.MaxTokens, MaxTokensPeriod: kv.Limits.MaxTokensPeriod,
			MaxRequests: kv.Limits.MaxRequests, MaxRequestsPeriod: kv.Limits.MaxRequestsPeriod,
			MaxIPs: kv.Limits.MaxIPs, MaxIPsPeriod: kv.Limits.MaxIPsPeriod,
		},
		AllowedIPs: allowed,
		CreatedAt:  kv.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:  kv.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// appendUniqueInt64 appends id unless already present. Call lists are small
// (grant lists, one log page), so a linear scan beats a set allocation.
func appendUniqueInt64(list []int64, id int64) []int64 {
	for _, v := range list {
		if v == id {
			return list
		}
	}
	return append(list, id)
}

func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

// virtualKeyBody is the decoded O27/O29 request body.
type virtualKeyBody struct {
	name      string
	expiresAt *time.Time
	userID    *int64
	pmPairs   []virtualKeyPMPair
	ruleIDs   []int64
	limits    access.VirtualKeyLimitsInput
	allowedIP []string
}

type virtualKeyPMPair struct {
	ProviderID int64  `json:"provider_id"`
	Model      string `json:"model"`
}

var errInvalidBody = errors.New("console: invalid virtual key body")

func decodeVirtualKeyBody(raw []byte, allowUser bool) (virtualKeyBody, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '{' {
		return virtualKeyBody{}, errInvalidBody
	}
	var v struct {
		Name      string  `json:"name"`
		ExpiresAt *string `json:"expires_at"`
		UserID    *int64  `json:"user_id"`
		Scope     struct {
			ProviderModels []virtualKeyPMPair `json:"provider_models"`
			RoutingRules   []int64            `json:"routing_rules"`
		} `json:"scope"`
		Limits struct {
			MaxTokens         *int64  `json:"max_tokens"`
			MaxTokensPeriod   *string `json:"max_tokens_period"`
			MaxRequests       *int64  `json:"max_requests"`
			MaxRequestsPeriod *string `json:"max_requests_period"`
			MaxIPs            *int64  `json:"max_ips"`
			MaxIPsPeriod      *string `json:"max_ips_period"`
		} `json:"limits"`
		AllowedIPs []string `json:"allowed_ips"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return virtualKeyBody{}, errInvalidBody
	}
	out := virtualKeyBody{
		name:      v.Name,
		pmPairs:   v.Scope.ProviderModels,
		ruleIDs:   v.Scope.RoutingRules,
		allowedIP: v.AllowedIPs,
		limits: access.VirtualKeyLimitsInput{
			MaxTokens: v.Limits.MaxTokens, MaxTokensPeriod: v.Limits.MaxTokensPeriod,
			MaxRequests: v.Limits.MaxRequests, MaxRequestsPeriod: v.Limits.MaxRequestsPeriod,
			MaxIPs: v.Limits.MaxIPs, MaxIPsPeriod: v.Limits.MaxIPsPeriod,
		},
	}
	if allowUser && v.UserID != nil {
		out.userID = v.UserID
	}
	if v.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *v.ExpiresAt)
		if err != nil {
			return virtualKeyBody{}, fmt.Errorf("%w: expires_at harus RFC3339", access.ErrValidation)
		}
		t = t.UTC()
		out.expiresAt = &t
	}
	return out, nil
}

// resolveVirtualKeyInput validates the grant targets against Registry and
// resolves (provider_id, model) pairs to provider_models ids before calling
// Access. Grant resolution errors are typed via registryError so the handler
// maps them to provider_not_found / not_found / validation_failed.
func (k *Console) resolveVirtualKeyInput(c fiber.Ctx, body virtualKeyBody) (access.VirtualKeyInput, error) {
	ctx := c.Context()
	scope := access.VirtualKeyScopeInput{}

	// Shape errors first, in input order, before any query: the same answer a
	// per-item lookup would give.
	for _, pair := range body.pmPairs {
		if pair.ProviderID <= 0 {
			return access.VirtualKeyInput{}, fmt.Errorf("%w: provider_id wajib diisi", access.ErrValidation)
		}
	}
	for _, id := range body.ruleIDs {
		if id <= 0 {
			return access.VirtualKeyInput{}, fmt.Errorf("%w: routing rule id tidak valid", access.ErrValidation)
		}
	}

	// One batched validation for every target: at most one query per category
	// instead of two or more per grant (plan v16 K4).
	providerIDs := make([]int64, 0, len(body.pmPairs))
	pairs := make([]registry.GrantPair, 0, len(body.pmPairs))
	for _, pair := range body.pmPairs {
		providerIDs = appendUniqueInt64(providerIDs, pair.ProviderID)
		pairs = append(pairs, registry.GrantPair{ProviderID: pair.ProviderID, Model: strings.TrimSpace(pair.Model)})
	}
	ruleIDs := make([]int64, 0, len(body.ruleIDs))
	for _, id := range body.ruleIDs {
		ruleIDs = appendUniqueInt64(ruleIDs, id)
	}
	refs, err := k.deps.Registry.ValidateGrants(ctx, providerIDs, pairs, ruleIDs)
	if err != nil {
		return access.VirtualKeyInput{}, err
	}

	// The answer for a missing target still names the first offending entry,
	// in the same order the per-item lookups reported them.
	seenPM := make(map[int64]struct{})
	for _, pair := range body.pmPairs {
		if !refs.Providers[pair.ProviderID] {
			return access.VirtualKeyInput{}, registryError{err: registry.ErrNotFound}
		}
		model := strings.TrimSpace(pair.Model)
		if model == "" {
			return access.VirtualKeyInput{}, fmt.Errorf("%w: Model not found for this provider.", access.ErrValidation)
		}
		modelID, ok := refs.Models[registry.GrantPair{ProviderID: pair.ProviderID, Model: strings.ToLower(model)}]
		if !ok {
			return access.VirtualKeyInput{}, fmt.Errorf("%w: Model not found for this provider.", access.ErrValidation)
		}
		if _, dup := seenPM[modelID]; dup {
			continue
		}
		seenPM[modelID] = struct{}{}
		scope.ProviderModelIDs = append(scope.ProviderModelIDs, modelID)
	}
	seenRule := make(map[int64]struct{})
	for _, id := range body.ruleIDs {
		if !refs.Rules[id] {
			return access.VirtualKeyInput{}, registryError{err: registry.ErrRuleNotFound}
		}
		if _, dup := seenRule[id]; dup {
			continue
		}
		seenRule[id] = struct{}{}
		scope.RuleIDs = append(scope.RuleIDs, id)
	}

	in := access.VirtualKeyInput{
		Name:       body.name,
		ExpiresAt:  body.expiresAt,
		Scope:      scope,
		Limits:     body.limits,
		AllowedIPs: body.allowedIP,
	}
	if body.userID != nil {
		in.UserID = *body.userID
	}
	return in, nil
}

// registryError carries a Registry sentinel so renderVirtualKeyError maps it
// with failRegistry (provider_not_found / not_found) rather than Access codes.
type registryError struct{ err error }

func (e registryError) Error() string { return e.err.Error() }

func (k *Console) renderVirtualKeyError(c fiber.Ctx, err error) error {
	var re registryError
	if errors.As(err, &re) {
		return k.failRegistry(c, re.err)
	}
	if errors.Is(err, registry.ErrNotFound) || errors.Is(err, registry.ErrRuleNotFound) {
		return k.failRegistry(c, err)
	}
	return k.failAccess(c, err)
}
