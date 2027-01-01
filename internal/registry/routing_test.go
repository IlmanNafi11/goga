package registry

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
)

// newRoutingStore returns a store with two providers, each with two models.
func newRoutingStore(t *testing.T) (*Store, ProviderView, ProviderView, func() context.Context) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	p1 := mustProvider(t, s, "openai-prod", conn("sk-openai-123456789"))
	p2 := mustProvider(t, s, "azure-east", conn("sk-azure-123456789"))
	for _, name := range []string{"gpt-4o", "gpt-4o-mini"} {
		if _, err := s.AddModel(ctx, p1.ID, ModelInput{Model: name}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddModel(ctx, p2.ID, ModelInput{Model: name}); err != nil {
			t.Fatal(err)
		}
	}
	return s, p1, p2, func() context.Context { return ctx }
}

func sampleRuleInput(p1, p2 ProviderView) RoutingRuleInput {
	return RoutingRuleInput{
		Identifier: "fast-chat",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		Fallbacks: []RoutingHopInput{
			{ProviderID: p2.ID, Model: "gpt-4o-mini"},
			{ProviderID: p1.ID, Model: "gpt-4o-mini"},
		},
	}
}

// O20/O21/O19/O22/O23: create, get, list with pagination, update, delete, and
// hops ordered target first then fallbacks.
func TestRoutingRuleCRUD(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()

	created, err := s.CreateRule(ctx, sampleRuleInput(p1, p2))
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	if created.ID == 0 || created.Identifier != "fast-chat" {
		t.Fatalf("created = %+v", created)
	}
	if created.Target.ProviderID != p1.ID || created.Target.ProviderName != "openai-prod" ||
		created.Target.Model != "gpt-4o" || created.Target.ProviderMissing {
		t.Fatalf("target = %+v", created.Target)
	}
	if len(created.Fallbacks) != 2 ||
		created.Fallbacks[0].ProviderID != p2.ID || created.Fallbacks[0].Model != "gpt-4o-mini" ||
		created.Fallbacks[1].ProviderID != p1.ID || created.Fallbacks[1].Model != "gpt-4o-mini" {
		t.Fatalf("fallbacks = %+v", created.Fallbacks)
	}
	if created.CreatedAt == "" || created.UpdatedAt == "" {
		t.Fatalf("timestamps missing: %+v", created)
	}

	// Hops are stored ordered by position: 0 target, 1..N fallbacks.
	rows, err := s.db.Query(`SELECT position, provider_id, model FROM routing_rule_hops WHERE rule_id = ? ORDER BY position`, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	type hopRow struct {
		pos  int
		pid  int64
		name string
	}
	var stored []hopRow
	for rows.Next() {
		var h hopRow
		if err := rows.Scan(&h.pos, &h.pid, &h.name); err != nil {
			t.Fatal(err)
		}
		stored = append(stored, h)
	}
	rows.Close()
	if len(stored) != 3 ||
		stored[0] != (hopRow{0, p1.ID, "gpt-4o"}) ||
		stored[1] != (hopRow{1, p2.ID, "gpt-4o-mini"}) ||
		stored[2] != (hopRow{2, p1.ID, "gpt-4o-mini"}) {
		t.Fatalf("stored hops = %+v", stored)
	}

	got, err := s.GetRule(ctx, created.ID)
	if err != nil || got.Identifier != "fast-chat" || len(got.Fallbacks) != 2 {
		t.Fatalf("GetRule = %+v, %v", got, err)
	}
	if _, err := s.GetRule(ctx, 99999); !errors.Is(err, ErrRuleNotFound) {
		t.Fatalf("unknown GetRule = %v, want ErrRuleNotFound", err)
	}

	// A second rule for pagination.
	second, err := s.CreateRule(ctx, RoutingRuleInput{
		Identifier: "smart-code",
		Target:     RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o"},
	})
	if err != nil {
		t.Fatalf("CreateRule second: %v", err)
	}
	if second.Fallbacks == nil || len(second.Fallbacks) != 0 {
		t.Fatalf("empty fallbacks = %v, want non-nil empty slice", second.Fallbacks)
	}

	page, err := s.ListRules(ctx, 1, 1)
	if err != nil {
		t.Fatalf("ListRules: %v", err)
	}
	if page.Total != 2 || page.Page != 1 || page.PageSize != 1 || len(page.Rules) != 1 || page.Rules[0].ID != created.ID {
		t.Fatalf("page 1 = %+v", page)
	}
	page2, err := s.ListRules(ctx, 2, 1)
	if err != nil || page2.Total != 2 || len(page2.Rules) != 1 || page2.Rules[0].ID != second.ID {
		t.Fatalf("page 2 = %+v, %v", page2, err)
	}

	// Update is a full replace: identifier, target and fallbacks (order).
	upd, err := s.UpdateRule(ctx, created.ID, RoutingRuleInput{
		Identifier: "fast-chat-v2",
		Target:     RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o"},
		Fallbacks:  []RoutingHopInput{{ProviderID: p1.ID, Model: "gpt-4o"}},
	})
	if err != nil {
		t.Fatalf("UpdateRule: %v", err)
	}
	if upd.Identifier != "fast-chat-v2" || upd.Target.ProviderID != p2.ID || len(upd.Fallbacks) != 1 ||
		upd.Fallbacks[0].ProviderID != p1.ID {
		t.Fatalf("updated = %+v", upd)
	}
	if n := lenHops(t, s, created.ID); n != 2 {
		t.Fatalf("hops after update = %d, want 2", n)
	}
	if _, err := s.UpdateRule(ctx, 99999, sampleRuleInput(p1, p2)); !errors.Is(err, ErrRuleNotFound) {
		t.Fatalf("update unknown = %v, want ErrRuleNotFound", err)
	}

	// Delete cascades hops; a second delete is ErrRuleNotFound (not idempotent).
	if err := s.DeleteRule(ctx, created.ID); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}
	if n := lenHops(t, s, created.ID); n != 0 {
		t.Fatalf("hops after delete = %d, want 0 (cascade)", n)
	}
	if err := s.DeleteRule(ctx, created.ID); !errors.Is(err, ErrRuleNotFound) {
		t.Fatalf("second delete = %v, want ErrRuleNotFound", err)
	}
}

func lenHops(t *testing.T, s *Store, ruleID int64) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM routing_rule_hops WHERE rule_id = ?`, ruleID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// R12-0 characterization: hop validation errors surface in declaration
// order — target before fallbacks, and fallbacks in slice order — even when
// several hops are invalid. R12-5 batches the lookups but must keep this order.
// R12-5: model lookup stays case-insensitive after batching (the IN query
// uses binary collation, so the case fold happens in Go).
func TestRoutingRuleValidationModelCaseInsensitive(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()
	in := sampleRuleInput(p1, p2)
	in.Identifier = "case-insensitive-model"
	in.Target = RoutingHopInput{ProviderID: p1.ID, Model: "GPT-4O"}
	created, err := s.CreateRule(ctx, in)
	if err != nil {
		t.Fatalf("CreateRule with upper-case model: %v", err)
	}
	if created.Target.Model != "GPT-4O" {
		t.Fatalf("target model = %q, want case preserved", created.Target.Model)
	}
}

func TestRoutingRuleValidationTargetBeforeFallbacks(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()

	bothBad := RoutingRuleInput{
		Identifier: "order-both-bad",
		Target:     RoutingHopInput{ProviderID: 99999, Model: "gpt-4o"},
		Fallbacks:  []RoutingHopInput{{ProviderID: 88888, Model: "gpt-4o"}},
	}
	if _, err := s.CreateRule(ctx, bothBad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("both bad providers = %v, want ErrNotFound (target checked first)", err)
	}

	// Target model missing (422) must win over a fallback provider missing (404).
	targetModelBad := RoutingRuleInput{
		Identifier: "order-target-model",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "no-such-model"},
		Fallbacks:  []RoutingHopInput{{ProviderID: 99999, Model: "gpt-4o"}},
	}
	if _, err := s.CreateRule(ctx, targetModelBad); !errors.Is(err, ErrValidation) {
		t.Fatalf("target model bad + fallback provider bad = %v, want ErrValidation", err)
	}

	// First fallback error wins over the second.
	twoBadFb := RoutingRuleInput{
		Identifier: "order-two-fallbacks",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		Fallbacks: []RoutingHopInput{
			{ProviderID: p2.ID, Model: "no-such-model"},
			{ProviderID: 99999, Model: "gpt-4o"},
		},
	}
	if _, err := s.CreateRule(ctx, twoBadFb); !errors.Is(err, ErrValidation) {
		t.Fatalf("two bad fallbacks = %v, want ErrValidation (first fallback first)", err)
	}
}

// Validation: identifier format, uniqueness (case-insensitive), provider
// existence (404 ErrNotFound), model existence per provider (422), incomplete
// hops, and >9 fallbacks.
func TestRoutingRuleValidation(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()
	base := sampleRuleInput(p1, p2)

	if _, err := s.CreateRule(ctx, base); err != nil {
		t.Fatalf("seed rule: %v", err)
	}

	// Duplicate identifier -> ErrConflict. Uppercase variants are rejected by
	// format validation (ErrValidation) before uniqueness is checked: the
	// identifier format is lowercase-only.
	if _, err := s.CreateRule(ctx, base); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate identifier = %v, want ErrConflict", err)
	}
	for _, upper := range []string{"FAST-CHAT", "Fast-Chat"} {
		in := base
		in.Identifier = upper
		if _, err := s.CreateRule(ctx, in); !errors.Is(err, ErrValidation) {
			t.Fatalf("uppercase identifier %q = %v, want ErrValidation", upper, err)
		}
	}
	// Update to an identifier used by another rule -> ErrConflict.
	other, err := s.CreateRule(ctx, RoutingRuleInput{
		Identifier: "other-rule",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
	})
	if err != nil {
		t.Fatal(err)
	}
	updIn := base
	updIn.Identifier = "fast-chat"
	if _, err := s.UpdateRule(ctx, other.ID, updIn); !errors.Is(err, ErrConflict) {
		t.Fatalf("update to duplicate identifier = %v, want ErrConflict", err)
	}

	badIdentifiers := []string{"", " ", "UPPER", "Fast-Chat", "-start", ".start", "has space", "under_score", "slash/name", strings.Repeat("a", 49)}
	for _, id := range badIdentifiers {
		in := base
		in.Identifier = id
		if _, err := s.CreateRule(ctx, in); !errors.Is(err, ErrValidation) {
			t.Fatalf("identifier %q = %v, want ErrValidation", id, err)
		}
	}
	// Boundary: 48 chars is accepted.
	ok48 := base
	ok48.Identifier = strings.Repeat("a", 48)
	if _, err := s.CreateRule(ctx, ok48); err != nil {
		t.Fatalf("48-char identifier rejected: %v", err)
	}

	// Provider does not exist -> ErrNotFound (404 provider_not_found).
	missingProvider := base
	missingProvider.Identifier = "missing-provider"
	missingProvider.Target = RoutingHopInput{ProviderID: 99999, Model: "gpt-4o"}
	if _, err := s.CreateRule(ctx, missingProvider); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing target provider = %v, want ErrNotFound", err)
	}
	missingProviderFallback := base
	missingProviderFallback.Identifier = "missing-fallback-provider"
	missingProviderFallback.Fallbacks = []RoutingHopInput{{ProviderID: 99999, Model: "gpt-4o"}}
	if _, err := s.CreateRule(ctx, missingProviderFallback); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing fallback provider = %v, want ErrNotFound", err)
	}

	// Model not registered for that provider -> ErrValidation (422).
	badModel := base
	badModel.Identifier = "bad-model"
	badModel.Target = RoutingHopInput{ProviderID: p1.ID, Model: "no-such-model"}
	if _, err := s.CreateRule(ctx, badModel); !errors.Is(err, ErrValidation) {
		t.Fatalf("unknown target model = %v, want ErrValidation", err)
	}
	badModelFb := base
	badModelFb.Identifier = "bad-fallback-model"
	badModelFb.Fallbacks = []RoutingHopInput{{ProviderID: p2.ID, Model: "no-such-model"}}
	if _, err := s.CreateRule(ctx, badModelFb); !errors.Is(err, ErrValidation) {
		t.Fatalf("unknown fallback model = %v, want ErrValidation", err)
	}
	// Model exists on p1 but not on p2? Both have the same models; delete one on p2 to check per-provider scoping.
	if err := s.DeleteModel(ctx, p2.ID, mustModelID(t, s, p2.ID, "gpt-4o-mini")); err != nil {
		t.Fatal(err)
	}
	scoped := base
	scoped.Identifier = "scoped-model"
	scoped.Target = RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"}
	if _, err := s.CreateRule(ctx, scoped); !errors.Is(err, ErrValidation) {
		t.Fatalf("model existing only on another provider = %v, want ErrValidation", err)
	}

	// Empty model / provider 0 / incomplete fallback -> ErrValidation.
	incomplete := []RoutingRuleInput{
		{Identifier: "no-model", Target: RoutingHopInput{ProviderID: p1.ID, Model: ""}},
		{Identifier: "no-provider", Target: RoutingHopInput{ProviderID: 0, Model: "gpt-4o"}},
		{Identifier: "incomplete-fb", Target: RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
			Fallbacks: []RoutingHopInput{{ProviderID: p2.ID, Model: "  "}}},
		{Identifier: "incomplete-fb-provider", Target: RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
			Fallbacks: []RoutingHopInput{{ProviderID: 0, Model: "gpt-4o"}}},
	}
	for _, in := range incomplete {
		if _, err := s.CreateRule(ctx, in); !errors.Is(err, ErrValidation) {
			t.Fatalf("%s = %v, want ErrValidation", in.Identifier, err)
		}
	}

	// >9 fallbacks -> ErrValidation; 9 fallbacks (10 hops) is accepted.
	tenFb := base
	tenFb.Identifier = "too-many"
	tenFb.Fallbacks = make([]RoutingHopInput, 10)
	for i := range tenFb.Fallbacks {
		tenFb.Fallbacks[i] = RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"}
	}
	if _, err := s.CreateRule(ctx, tenFb); !errors.Is(err, ErrValidation) {
		t.Fatalf("10 fallbacks = %v, want ErrValidation", err)
	}
	nineFb := base
	nineFb.Identifier = "nine-fallbacks"
	nineFb.Fallbacks = make([]RoutingHopInput, 9)
	for i := range nineFb.Fallbacks {
		nineFb.Fallbacks[i] = RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"}
	}
	if _, err := s.CreateRule(ctx, nineFb); err != nil {
		t.Fatalf("9 fallbacks rejected: %v", err)
	}

	// List pagination bounds.
	for _, tc := range []struct{ page, size int }{{0, 10}, {-1, 10}, {1, 0}, {1, 101}} {
		if _, err := s.ListRules(ctx, tc.page, tc.size); !errors.Is(err, ErrValidation) {
			t.Fatalf("ListRules(%d,%d) = %v, want ErrValidation", tc.page, tc.size, err)
		}
	}
}

func mustModelID(t *testing.T, s *Store, providerID int64, model string) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM provider_models WHERE provider_id = ? AND model = ?`, providerID, model).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Deleting a provider never deletes a rule: the hop stays with provider_missing
// and the routing snapshot still carries the rule with an unresolvable hop.
func TestRoutingRuleSurvivesProviderDelete(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()
	created, err := s.CreateRule(ctx, sampleRuleInput(p1, p2))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProvider(ctx, p1.ID); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	got, err := s.GetRule(ctx, created.ID)
	if err != nil {
		t.Fatalf("rule gone after provider delete: %v", err)
	}
	if got.Target.ProviderID != p1.ID || got.Target.ProviderName != "" || !got.Target.ProviderMissing {
		t.Fatalf("target after provider delete = %+v, want missing", got.Target)
	}
	if got.Fallbacks[0].ProviderID != p2.ID || got.Fallbacks[0].ProviderMissing || got.Fallbacks[0].ProviderName != "azure-east" {
		t.Fatalf("fallback 1 after provider delete = %+v", got.Fallbacks[0])
	}
	if got.Fallbacks[1].ProviderID != p1.ID || !got.Fallbacks[1].ProviderMissing {
		t.Fatalf("fallback 2 after provider delete = %+v, want missing", got.Fallbacks[1])
	}

	snap, _ := s.RoutingSnapshot()
	if len(snap) != 1 || snap[0].Identifier != "fast-chat" || len(snap[0].Hops) != 3 {
		t.Fatalf("RoutingSnapshot = %+v", snap)
	}
	if snap[0].Hops[0].ProviderID != p1.ID || snap[0].Hops[0].ProviderName != "" || snap[0].Hops[0].Model != "gpt-4o" {
		t.Fatalf("snapshot target hop = %+v, want orphan hop", snap[0].Hops[0])
	}
}

// RoutingSnapshot returns rules with hops in position order and is invalidated
// by any rule write and any provider/model write (shared generation).
func TestRoutingSnapshotInvalidation(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()

	snap, gen0 := s.RoutingSnapshot()
	if len(snap) != 0 {
		t.Fatalf("initial RoutingSnapshot = %+v, want empty", snap)
	}

	created, err := s.CreateRule(ctx, sampleRuleInput(p1, p2))
	if err != nil {
		t.Fatal(err)
	}
	snap, gen1 := s.RoutingSnapshot()
	if len(snap) != 1 || snap[0].Identifier != "fast-chat" || len(snap[0].Hops) != 3 {
		t.Fatalf("snapshot after create = %+v", snap)
	}
	if gen1 == gen0 {
		t.Fatalf("generation did not rise on rule create")
	}
	if snap[0].Hops[0] != (RouteHop{ProviderID: p1.ID, ProviderName: "openai-prod", Model: "gpt-4o"}) ||
		snap[0].Hops[1] != (RouteHop{ProviderID: p2.ID, ProviderName: "azure-east", Model: "gpt-4o-mini"}) {
		t.Fatalf("snapshot hops = %+v", snap[0].Hops)
	}

	if _, err := s.UpdateRule(ctx, created.ID, RoutingRuleInput{
		Identifier: "fast-chat",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o-mini"},
	}); err != nil {
		t.Fatal(err)
	}
	snap, gen2 := s.RoutingSnapshot()
	if len(snap) != 1 || len(snap[0].Hops) != 1 || snap[0].Hops[0].Model != "gpt-4o-mini" {
		t.Fatalf("snapshot after update = %+v", snap)
	}
	if gen2 == gen1 {
		t.Fatalf("generation did not rise on rule update")
	}

	// A provider write (rename) invalidates the routing snapshot, so the
	// hop's provider name refreshes.
	if _, err := s.SaveProvider(ctx, p1.ID, "openai-renamed", "https://api.example.com/v1", []ConnectionInput{
		{ID: p1.Connections[0].ID, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	snap, gen3 := s.RoutingSnapshot()
	if gen3 == gen2 {
		t.Fatalf("generation did not rise on provider write")
	}
	if snap[0].Hops[0].ProviderName != "openai-renamed" {
		t.Fatalf("snapshot provider name = %q, want openai-renamed", snap[0].Hops[0].ProviderName)
	}

	// A model write also invalidates the routing snapshot.
	if _, err := s.AddModel(ctx, p1.ID, ModelInput{Model: "o3-mini"}); err != nil {
		t.Fatal(err)
	}
	_, gen4 := s.RoutingSnapshot()
	if gen4 == gen3 {
		t.Fatalf("generation did not rise on model write")
	}

	if err := s.DeleteRule(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	snap, gen5 := s.RoutingSnapshot()
	if len(snap) != 0 || gen5 == gen4 {
		t.Fatalf("snapshot after delete = %+v (gen %d -> %d)", snap, gen4, gen5)
	}
}

// ListAvailableModels: rule identifiers sorted ascending, then registered
// provider model ids sorted ascending, deduplicated.
func TestListAvailableModels(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()

	// Add a model whose id equals a rule identifier to check dedup.
	if _, err := s.AddModel(ctx, p1.ID, ModelInput{Model: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddModel(ctx, p2.ID, ModelInput{Model: "zeta"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"zeta-rule", "alpha"} {
		if _, err := s.CreateRule(ctx, RoutingRuleInput{
			Identifier: id,
			Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.ListAvailableModels()
	if err != nil {
		t.Fatalf("ListAvailableModels: %v", err)
	}
	want := []string{"alpha", "zeta-rule", "gpt-4o", "gpt-4o-mini", "zeta"}
	if len(got) != len(want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("models = %v, want %v", got, want)
		}
	}
}

// ListAvailableModels is cached per generation: a second call in the same
// generation returns the same backing array without a query, and Invalidate
// makes the next call reload (plan v14 G6).
func TestListAvailableModelsCache(t *testing.T) {
	s, p1, _, ctxFn := newRoutingStore(t)
	ctx := ctxFn()
	if _, err := s.AddModel(ctx, p1.ID, ModelInput{Model: "cache-model"}); err != nil {
		t.Fatal(err)
	}
	first, err := s.ListAvailableModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) == 0 {
		t.Fatal("ListAvailableModels empty")
	}
	second, err := s.ListAvailableModels()
	if err != nil {
		t.Fatal(err)
	}
	if &first[0] != &second[0] {
		t.Fatal("ListAvailableModels copied the slice on a cache hit")
	}
	if _, err := s.AddModel(ctx, p1.ID, ModelInput{Model: "claude-3"}); err != nil {
		t.Fatal(err)
	}
	third, err := s.ListAvailableModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(third) != len(first)+1 {
		t.Fatalf("models after Invalidate = %v, want %v plus claude-3", third, first)
	}
}

// DecodeRoutingInput: non-object body is ErrInvalidBody; missing fields become
// zero values so validation reports 422; fallbacks decode in order.
func TestDecodeRoutingRuleInput(t *testing.T) {
	for _, bad := range []string{"", "   ", "[]", "null", `"x"`, "{bad"} {
		if _, err := DecodeRoutingRuleInput([]byte(bad)); !errors.Is(err, ErrInvalidBody) {
			t.Fatalf("DecodeRoutingRuleInput(%q) = %v, want ErrInvalidBody", bad, err)
		}
	}
	in, err := DecodeRoutingRuleInput([]byte(`{"identifier":"fast-chat","target":{"provider_id":2,"model":"gpt-4o"},"fallbacks":[{"provider_id":3,"model":"m1"},{"provider_id":4,"model":"m2"}]}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if in.Identifier != "fast-chat" || in.Target.ProviderID != 2 || in.Target.Model != "gpt-4o" ||
		len(in.Fallbacks) != 2 || in.Fallbacks[0].ProviderID != 3 || in.Fallbacks[1].Model != "m2" {
		t.Fatalf("decoded = %+v", in)
	}
	empty, err := DecodeRoutingRuleInput([]byte(`{}`))
	if err != nil {
		t.Fatalf("decode {}: %v", err)
	}
	if empty.Target.ProviderID != 0 || empty.Target.Model != "" || len(empty.Fallbacks) != 0 {
		t.Fatalf("empty decoded = %+v", empty)
	}
}

// ListRules returns exactly the rows GetRule returns, one per rule on the
// page, in id order, with hops preserved.
func TestListRulesMatchesGetRule(t *testing.T) {
	s, p1, p2, ctxFn := newRoutingStore(t)
	ctx := ctxFn()
	for _, id := range []string{"rule-a", "rule-b", "rule-c"} {
		in := sampleRuleInput(p1, p2)
		in.Identifier = id
		if _, err := s.CreateRule(ctx, in); err != nil {
			t.Fatalf("CreateRule(%s): %v", id, err)
		}
	}
	page, err := s.ListRules(ctx, 1, 10)
	if err != nil {
		t.Fatalf("ListRules: %v", err)
	}
	if len(page.Rules) != 3 || page.Total != 3 {
		t.Fatalf("page = %d rules, total %d, want 3/3", len(page.Rules), page.Total)
	}
	for i, r := range page.Rules {
		got, err := s.GetRule(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Identifier != r.Identifier || got.Target != r.Target ||
			len(got.Fallbacks) != len(r.Fallbacks) {
			t.Fatalf("ListRules[%d] = %+v, GetRule = %+v", i, r, got)
		}
		if i > 0 && page.Rules[i-1].ID >= r.ID {
			t.Fatalf("rules not ordered by id: %+v", page.Rules)
		}
	}
}

// BenchmarkListAvailableModels measures a cache hit: two SQL scans are gone
// (plan v14 G6: 0.58 ms and 193 KB before the cache).
func BenchmarkListAvailableModels(b *testing.B) {
	t := &testing.T{}
	s, p1, _, ctxFn := newRoutingStore(t)
	ctx := ctxFn()
	for i := 0; i < 1000; i++ {
		if _, err := s.AddModel(ctx, p1.ID, ModelInput{Model: "model-" + strconv.Itoa(i)}); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := s.ListAvailableModels(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.ListAvailableModels(); err != nil {
			b.Fatal(err)
		}
	}
}
