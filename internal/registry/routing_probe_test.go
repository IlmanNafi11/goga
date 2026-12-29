package registry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// ProbeRule (O24): target 200 -> 1 hop ok, no fallback called.
func TestProbeRuleTargetOK(t *testing.T) {
	target, targetSrv := newProbeRecorder(t, 200)
	fallback, fallbackSrv := newProbeRecorder(t, 200)
	s, p1, p2 := newProbeRoutingStore(t, targetSrv, fallbackSrv)
	rule, err := s.CreateRule(context.Background(), RoutingRuleInput{
		Identifier: "rule-ok",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		Fallbacks:  []RoutingHopInput{{ProviderID: p2.ID, Model: "gpt-4o-mini"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.ProbeRule(context.Background(), rule.ID)
	if err != nil {
		t.Fatalf("ProbeRule: %v", err)
	}
	if !res.OK || res.RuleID != rule.ID || res.Identifier != "rule-ok" {
		t.Fatalf("result = %+v", res)
	}
	if res.Answered == nil || res.Answered.Hop != 0 || res.Answered.Role != "target" ||
		res.Answered.ProviderID != p1.ID || res.Answered.ProviderName != "probe-target" || res.Answered.Model != "gpt-4o" {
		t.Fatalf("answered = %+v", res.Answered)
	}
	if len(res.Hops) != 1 || !res.Hops[0].OK || res.Hops[0].HTTPStatus != 200 || res.Hops[0].ErrorCode != "" {
		t.Fatalf("hops = %+v", res.Hops)
	}
	if target.calls() != 1 || fallback.calls() != 0 {
		t.Fatalf("calls target=%d fallback=%d, want 1/0", target.calls(), fallback.calls())
	}
}

// ProbeRule (O24): target 502 -> fallback 1 200: ok true, 2 hop results,
// answered = hop 1 fallback.
func TestProbeRuleFailsOverToFallback(t *testing.T) {
	target, targetSrv := newProbeRecorder(t, 502)
	fallback, fallbackSrv := newProbeRecorder(t, 200)
	s, p1, p2 := newProbeRoutingStore(t, targetSrv, fallbackSrv)
	rule, err := s.CreateRule(context.Background(), RoutingRuleInput{
		Identifier: "rule-fb",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		Fallbacks:  []RoutingHopInput{{ProviderID: p2.ID, Model: "gpt-4o-mini"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.ProbeRule(context.Background(), rule.ID)
	if err != nil {
		t.Fatalf("ProbeRule: %v", err)
	}
	if !res.OK || res.Answered == nil || res.Answered.Hop != 1 || res.Answered.Role != "fallback" ||
		res.Answered.ProviderID != p2.ID || res.Answered.Model != "gpt-4o-mini" {
		t.Fatalf("result = %+v (answered %+v)", res, res.Answered)
	}
	if len(res.Hops) != 2 {
		t.Fatalf("hops = %d, want 2", len(res.Hops))
	}
	if res.Hops[0].OK || res.Hops[0].Hop != 0 || res.Hops[0].Role != "target" || res.Hops[0].HTTPStatus != 502 ||
		res.Hops[0].ErrorCode != "provider_unavailable" {
		t.Fatalf("hop 0 = %+v", res.Hops[0])
	}
	if !res.Hops[1].OK || res.Hops[1].Hop != 1 || res.Hops[1].Role != "fallback" || res.Hops[1].HTTPStatus != 200 ||
		res.Hops[1].ErrorCode != "" || res.Hops[1].Message != "OK" {
		t.Fatalf("hop 1 = %+v", res.Hops[1])
	}
	if target.calls() != 1 || fallback.calls() != 1 {
		t.Fatalf("calls target=%d fallback=%d, want 1/1", target.calls(), fallback.calls())
	}
	if got := target.modelsList(); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("target models = %v", got)
	}
	if got := fallback.modelsList(); len(got) != 1 || got[0] != "gpt-4o-mini" {
		t.Fatalf("fallback models = %v", got)
	}
}

// ProbeRule (O24): all hops fail -> ok false, answered null, all hop results.
func TestProbeRuleAllFail(t *testing.T) {
	_, targetSrv := newProbeRecorder(t, 401)
	_, fallbackSrv := newProbeRecorder(t, 429)
	s, p1, p2 := newProbeRoutingStore(t, targetSrv, fallbackSrv)
	rule, err := s.CreateRule(context.Background(), RoutingRuleInput{
		Identifier: "rule-allfail",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		Fallbacks:  []RoutingHopInput{{ProviderID: p2.ID, Model: "gpt-4o-mini"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.ProbeRule(context.Background(), rule.ID)
	if err != nil {
		t.Fatalf("ProbeRule: %v", err)
	}
	if res.OK || res.Answered != nil {
		t.Fatalf("result = %+v, want ok false and answered null", res)
	}
	if len(res.Hops) != 2 || res.Hops[0].ErrorCode != "invalid_api_key" || res.Hops[1].ErrorCode != "rate_limited" {
		t.Fatalf("hops = %+v", res.Hops)
	}
}

// ProbeRule (O24): missing provider / model / no enabled connection are
// failed hops with http_status 0 and no upstream call.
func TestProbeRuleHopUnavailableWithoutUpstreamCall(t *testing.T) {
	up, upSrv := newProbeRecorder(t, 200)
	s, p1, p2 := newProbeRoutingStore(t, upSrv, upSrv)
	ctx := context.Background()
	rule, err := s.CreateRule(ctx, RoutingRuleInput{
		Identifier: "rule-ghost",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		Fallbacks:  []RoutingHopInput{{ProviderID: p2.ID, Model: "gpt-4o-mini"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Delete the target provider, and the fallback's model.
	if err := s.DeleteProvider(ctx, p1.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteModel(ctx, p2.ID, mustModelID(t, s, p2.ID, "gpt-4o-mini")); err != nil {
		t.Fatal(err)
	}

	res, err := s.ProbeRule(ctx, rule.ID)
	if err != nil {
		t.Fatalf("ProbeRule: %v", err)
	}
	if res.OK || res.Answered != nil {
		t.Fatalf("result = %+v, want ok false", res)
	}
	if len(res.Hops) != 2 {
		t.Fatalf("hops = %d, want 2", len(res.Hops))
	}
	if res.Hops[0].ErrorCode != "provider_not_found" || res.Hops[0].HTTPStatus != 0 || res.Hops[0].OK {
		t.Fatalf("hop 0 = %+v, want provider_not_found without upstream call", res.Hops[0])
	}
	if res.Hops[1].ErrorCode != "not_found" || res.Hops[1].HTTPStatus != 0 || res.Hops[1].OK {
		t.Fatalf("hop 1 = %+v, want not_found without upstream call", res.Hops[1])
	}
	if up.calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", up.calls())
	}

	// Provider exists but has no enabled connection -> no_provider_configured.
	p, err := s.SaveProvider(ctx, 0, "no-conn", "https://api.example.com/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddModel(ctx, p.ID, ModelInput{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	rule2, err := s.CreateRule(ctx, RoutingRuleInput{
		Identifier: "rule-noconn",
		Target:     RoutingHopInput{ProviderID: p.ID, Model: "m"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := s.ProbeRule(ctx, rule2.ID)
	if err != nil {
		t.Fatalf("ProbeRule rule2: %v", err)
	}
	if res2.OK || len(res2.Hops) != 1 || res2.Hops[0].ErrorCode != "no_provider_configured" ||
		res2.Hops[0].HTTPStatus != 0 || res2.Hops[0].Message != "No enabled connection on this provider." {
		t.Fatalf("result = %+v", res2)
	}
	if up.calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", up.calls())
	}
}

// ProbeRule (O24): unknown rule -> ErrRuleNotFound; nothing written to request_log.
func TestProbeRuleUnknownAndNoLog(t *testing.T) {
	_, targetSrv := newProbeRecorder(t, 200)
	s, p1, _ := newProbeRoutingStore(t, targetSrv, targetSrv)
	if _, err := s.ProbeRule(context.Background(), 9999); !errors.Is(err, ErrRuleNotFound) {
		t.Fatalf("unknown rule = %v, want ErrRuleNotFound", err)
	}
	rule, err := s.CreateRule(context.Background(), RoutingRuleInput{
		Identifier: "rule-nolog",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProbeRule(context.Background(), rule.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM request_log`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("request_log rows = %d (err %v), want 0", n, err)
	}
}

// ProbeRule (O24): a DB failure during preload must not abort the whole
// request — each hop reports provider_unavailable and ProbeRule returns
// no error (pre-R12-6 semantics, preserved by the per-hop fallback).
func TestProbeRulePreloadFailureFallsBackPerHop(t *testing.T) {
	_, targetSrv := newProbeRecorder(t, 200)
	s, p1, _ := newProbeRoutingStore(t, targetSrv, targetSrv)
	ctx := context.Background()
	rule, err := s.CreateRule(ctx, RoutingRuleInput{
		Identifier: "rule-db-down",
		Target:     RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Break only the preload's model lookup: GetRule (routing tables) still
	// works, but registeredModelPairs fails, so ProbeRule must fall back to
	// per-hop lookups, where modelRegistered now fails per hop.
	if _, err := s.db.Exec(`DROP TABLE provider_models`); err != nil {
		t.Fatalf("DROP TABLE provider_models: %v", err)
	}

	res, err := s.ProbeRule(ctx, rule.ID)
	if err != nil {
		t.Fatalf("ProbeRule with broken store = %v, want no error (per-hop provider_unavailable)", err)
	}
	if res.OK || res.Answered != nil || len(res.Hops) != 1 {
		t.Fatalf("result = %+v, want ok=false, answered=nil, 1 hop", res)
	}
	if res.Hops[0].ErrorCode != "provider_unavailable" || res.Hops[0].HTTPStatus != 0 {
		t.Fatalf("hop = %+v, want provider_unavailable with http_status 0", res.Hops[0])
	}
}

// probeRecorder stubs a provider, recording model ids and calls.
type probeRecorder struct {
	ch     chan string
	status int
	n      atomic.Int64
}

func (r *probeRecorder) calls() int { return int(r.n.Load()) }

func newProbeRecorder(t *testing.T, status int) (*probeRecorder, string) {
	t.Helper()
	rec := &probeRecorder{ch: make(chan string, 64), status: status}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rec.n.Add(1)
		rec.ch <- body.Model
		if status == 200 {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"c1","object":"chat.completion","created":1,"model":"`+body.Model+`","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`)
			return
		}
		w.WriteHeader(status)
		io.WriteString(w, `{"error":{"message":"upstream"}}`)
	}))
	t.Cleanup(srv.Close)
	return rec, srv.URL
}

func (r *probeRecorder) modelsList() []string {
	var out []string
	for {
		select {
		case m := <-r.ch:
			out = append(out, m)
		default:
			return out
		}
	}
}

func newProbeRoutingStore(t *testing.T, targetBase, fallbackBase string) (*Store, ProviderView, ProviderView) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	p1, err := s.SaveProvider(ctx, 0, "probe-target", strings.Replace(targetBase, "127.0.0.1", "localhost", 1)+"/v1",
		[]ConnectionInput{conn("sk-probe-target-123456")})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.SaveProvider(ctx, 0, "probe-fallback", strings.Replace(fallbackBase, "127.0.0.1", "localhost", 1)+"/v1",
		[]ConnectionInput{conn("sk-probe-fallback-123456")})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"gpt-4o", "gpt-4o-mini"} {
		if _, err := s.AddModel(ctx, p1.ID, ModelInput{Model: m}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddModel(ctx, p2.ID, ModelInput{Model: m}); err != nil {
			t.Fatal(err)
		}
	}
	return s, p1, p2
}
