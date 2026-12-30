package console

// #34: the virtual key lookup loads Registry reference data lazily: a key
// with no model grants never lists providers and a key with no rule grants
// never snapshots rules.

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/internal/usagelog"
)

// seedProviderModel creates one provider with one model and returns the
// provider view and the provider_models id.
func seedProviderModel(t *testing.T, e *env) (registry.ProviderView, int64) {
	t.Helper()
	ctx := context.Background()
	p, err := e.reg.SaveProvider(ctx, 0, "lazy-provider", "https://lazy.example.com/v1",
		[]registry.ConnectionInput{{APIKey: "sk-lazy-123456789", Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.reg.AddModel(ctx, p.ID, registry.ModelInput{Model: "gpt-4o"})
	if err != nil {
		t.Fatal(err)
	}
	return p, m.ID
}

func TestVirtualKeyLookupIsLazy(t *testing.T) {
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Session: e.sess, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	var lookup *virtualKeyLookup
	app.Get("/lookup", func(c fiber.Ctx) error {
		lookup = k.newVirtualKeyLookup(c)
		return c.SendStatus(204)
	})
	if resp, err := app.Test(httptest.NewRequest("GET", "/lookup", nil), fiber.TestConfig{Timeout: 5000}); err != nil || resp.StatusCode != 204 {
		t.Fatalf("lookup request: %v %v", err, resp)
	}
	if lookup.loaded != 0 {
		t.Fatalf("new lookup loaded something eagerly: %d", lookup.loaded)
	}

	// A key with no grants: rendering it must not load anything.
	kv := access.VirtualKeyView{ID: 1, Name: "k", UserID: 1}
	view := k.buildVirtualKeyView(kv, lookup)
	if len(view.Scope.Providers) != 0 || len(view.Scope.Models) != 0 || len(view.Scope.RoutingRules) != 0 {
		t.Fatalf("unexpected scope: %+v", view.Scope)
	}
	if lookup.loaded != 0 {
		t.Fatalf("lookup loaded %d for a key with no grants", lookup.loaded)
	}

	// A key with a model grant loads refs; providers load only once a ref
	// resolves (nothing to resolve in an empty registry), rules never.
	kv.Scope.ProviderModelIDs = []int64{7}
	_ = k.buildVirtualKeyView(kv, lookup)
	if lookup.loaded&lookupLoadedRefs == 0 {
		t.Fatalf("refs not loaded for a model grant: %d", lookup.loaded)
	}
	if lookup.loaded&lookupLoadedRules != 0 {
		t.Fatalf("rules loaded for a key with no rule grants: %d", lookup.loaded)
	}

	// With a real provider + model, a granted model resolves its provider
	// name and loads providers then, but still not rules.
	p, modelID := seedProviderModel(t, e)
	lookup3 := &virtualKeyLookup{ctx: context.Background(), registry: e.reg}
	kv3 := access.VirtualKeyView{ID: 3, Scope: access.VirtualKeyScopeView{ProviderModelIDs: []int64{modelID}}}
	view3 := k.buildVirtualKeyView(kv3, lookup3)
	if len(view3.Scope.Providers) != 1 || view3.Scope.Providers[0].ProviderName != p.Name {
		t.Fatalf("resolved scope = %+v, want provider %s", view3.Scope, p.Name)
	}
	if len(lookup3.providerNames) == 0 {
		t.Fatalf("providers not loaded for a resolved model grant: %d", lookup3.loaded)
	}
	if lookup3.loaded&lookupLoadedRules != 0 {
		t.Fatalf("rules loaded for a key with no rule grants: %d", lookup3.loaded)
	}

	// A key with only a rule grant loads rules only.
	lookup2 := &virtualKeyLookup{ctx: context.Background(), registry: e.reg}
	kv2 := access.VirtualKeyView{ID: 2, Scope: access.VirtualKeyScopeView{RuleIDs: []int64{1}}}
	_ = k.buildVirtualKeyView(kv2, lookup2)
	if lookup2.loaded&lookupLoadedRules == 0 || lookup2.loaded&lookupLoadedRefs != 0 {
		t.Fatalf("rule grant loaded %d, want rules only", lookup2.loaded)
	}
}

// #34: a page of rows builds only the name maps it needs.
func TestLogNameResolverBuildsOnlyNeededMaps(t *testing.T) {
	e := newEnv(t)
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Session: e.sess, Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if r := k.newLogNameResolver(ctx, nil); r.providers != nil || r.rules != nil || r.keys != nil {
		t.Fatalf("empty rows built maps: %+v", r)
	}
	rows := []usagelog.LogRow{{RequestID: "req_1"}, {RequestID: "req_2"}}
	if r := k.newLogNameResolver(ctx, rows); r.providers != nil || r.rules != nil || r.keys != nil {
		t.Fatalf("rows with no references built maps: %+v", r)
	}
	// Duplicate api key ids are looked up once.
	p, _ := seedProviderModel(t, e)
	pid := p.ID
	rows = []usagelog.LogRow{
		{RequestID: "req_3", ProviderID: &pid},
		{RequestID: "req_4", ProviderID: &pid},
	}
	r := k.newLogNameResolver(ctx, rows)
	if r.providers[pid] != p.Name {
		t.Fatalf("providers = %v, want %s", r.providers, p.Name)
	}
	if r.rules != nil || r.keys != nil {
		t.Fatalf("rules/keys loaded without rule or key references: %+v", r)
	}
}
