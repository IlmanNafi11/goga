package proxy

// Routing rules proxy tests (Y2, ADR-9): a rule identifier in the request
// `model` is resolved to the rule's hops in order, the model field is
// rewritten per hop, and the same maxAttempts/cooldown/error rules apply.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"goga/internal/registry"
)

// recordingProvider is a stub upstream that records each request's model.
type recordingProvider struct {
	status int
	model  chan string
}

func newRecordingProvider(t *testing.T, status int) (*recordingProvider, *httptest.Server) {
	t.Helper()
	rp := &recordingProvider{status: status, model: make(chan string, 32)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rp.model <- body.Model
		if rp.status == 200 {
			completionJSON(w, body.Model)
			return
		}
		w.WriteHeader(rp.status)
		io.WriteString(w, `{"error":{"message":"upstream"}}`)
	}))
	t.Cleanup(srv.Close)
	return rp, srv
}

func (e *testEnv) addProviderWithModels(baseURL, name string, models ...string) registry.ProviderView {
	e.t.Helper()
	p, err := e.registry.SaveProvider(context.Background(), 0, name, baseURL,
		[]registry.ConnectionInput{{APIKey: "sk-" + name + "-123456789", Enabled: true}})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, m := range models {
		if _, err := e.registry.AddModel(context.Background(), p.ID, registry.ModelInput{Model: m}); err != nil {
			e.t.Fatal(err)
		}
	}
	return p
}

func (e *testEnv) createRule(id string, target registry.RoutingHopInput, fallbacks ...registry.RoutingHopInput) registry.RoutingRuleView {
	e.t.Helper()
	rule, err := e.registry.CreateRule(context.Background(), registry.RoutingRuleInput{
		Identifier: id, Target: target, Fallbacks: fallbacks,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return rule
}

func chatBody(model string) string {
	b, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
		"stream":   false,
	})
	return string(b)
}

func drain(ch chan string) []string {
	var out []string
	for {
		select {
		case m := <-ch:
			out = append(out, m)
		default:
			return out
		}
	}
}

// (a) Target 500 -> fallback 1 200: response 200, upstream fallback received
// the fallback model, log row has client model, rule id, resolved model and
// attempts 2.
func TestRoutingTargetFailsOverToFallback(t *testing.T) {
	target, targetSrv := newRecordingProvider(t, 500)
	fallback, fallbackSrv := newRecordingProvider(t, 200)

	e := newEnv(t)
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	rule := e.createRule("fast-chat",
		registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
	)

	resp := e.chat(chatBody("fast-chat"), e.bearer())
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d (%s), want 200 via fallback", resp.StatusCode, body)
	}
	if got := drain(target.model); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("target received models = %v, want [gpt-4o]", got)
	}
	if got := drain(fallback.model); len(got) != 1 || got[0] != "gpt-4o-mini" {
		t.Fatalf("fallback received models = %v, want [gpt-4o-mini]", got)
	}

	row := e.waitLog(1)[0]
	if row["model"] != "fast-chat" {
		t.Fatalf("log model = %v, want client identifier", row["model"])
	}
	if row["routing_rule_id"] != float64(rule.ID) {
		t.Fatalf("log routing_rule_id = %v, want %d", row["routing_rule_id"], rule.ID)
	}
	if row["resolved_model"] != "gpt-4o-mini" {
		t.Fatalf("log resolved_model = %v, want gpt-4o-mini", row["resolved_model"])
	}
	if row["attempts"] != float64(2) || row["status"] != float64(200) {
		t.Fatalf("log attempts/status = %v/%v, want 2/200", row["attempts"], row["status"])
	}
	if row["provider_id"] != float64(p2.ID) {
		t.Fatalf("log provider_id = %v, want fallback provider %d", row["provider_id"], p2.ID)
	}
}

// (b) Target 401/429/timeout -> fallback.
func TestRoutingRetryableTargetErrorsFailOver(t *testing.T) {
	for _, code := range []int{401, 429, 500, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			target, targetSrv := newRecordingProvider(t, code)
			fallback, fallbackSrv := newRecordingProvider(t, 200)

			e := newEnv(t)
			p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
			p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
			e.createRule("rule-a",
				registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
				registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
			)

			resp := e.chat(chatBody("rule-a"), e.bearer())
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("status = %d, want 200 via fallback", resp.StatusCode)
			}
			if target.model == nil || len(target.model) != 1 || len(fallback.model) != 1 {
				t.Fatalf("calls target=%d fallback=%d, want 1/1", len(target.model), len(fallback.model))
			}
		})
	}

	t.Run("timeout", func(t *testing.T) {
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
			w.WriteHeader(200)
		}))
		defer slow.Close()
		fallback, fallbackSrv := newRecordingProvider(t, 200)

		e := newEnv(t, Timeouts{Connect: 80 * time.Millisecond})
		p1 := e.addProviderWithModels(localURL(slow.URL)+"/v1", "slow", "gpt-4o")
		p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
		e.createRule("rule-timeout",
			registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
			registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
		)

		resp := e.chat(chatBody("rule-timeout"), e.bearer())
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status = %d, want 200 after timeout failover", resp.StatusCode)
		}
		if got := drain(fallback.model); len(got) != 1 || got[0] != "gpt-4o-mini" {
			t.Fatalf("fallback models = %v", got)
		}
	})
}

// (c) Target 400 (non-retryable) is relayed as-is and the fallback is not called.
// The log row records the rule id but resolved_model stays NULL (no hop answered 200).
func TestRoutingNonRetryable400RelayedWithoutFallback(t *testing.T) {
	target, targetSrv := newRecordingProvider(t, 400)
	fallback, fallbackSrv := newRecordingProvider(t, 200)

	e := newEnv(t)
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	rule := e.createRule("rule-400",
		registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
	)

	resp := e.chat(chatBody("rule-400"), e.bearer())
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("status = %d, want upstream 400 passed through", resp.StatusCode)
	}
	if got := drain(target.model); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("target models = %v, want [gpt-4o]", got)
	}
	if got := drain(fallback.model); len(got) != 0 {
		t.Fatalf("fallback called %v, want no call on non-retryable 400", got)
	}
	row := e.waitLog(1)[0]
	if row["status"] != float64(400) || row["attempts"] != float64(1) {
		t.Fatalf("log row = %v, want status 400 attempts 1", row)
	}
	if row["routing_rule_id"] != float64(rule.ID) {
		t.Fatalf("log routing_rule_id = %v, want %d", row["routing_rule_id"], rule.ID)
	}
	if row["resolved_model"] != nil {
		t.Fatalf("log resolved_model = %v, want NULL", row["resolved_model"])
	}
}

// (d) All hops fail -> 502 provider_unavailable, exactly one log row with
// resolved_model NULL and routing_rule_id set.
func TestRoutingAllHopsFail(t *testing.T) {
	_, targetSrv := newRecordingProvider(t, 500)
	_, fallbackSrv := newRecordingProvider(t, 502)

	e := newEnv(t)
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	rule := e.createRule("rule-all-fail",
		registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
	)

	resp := e.chat(chatBody("rule-all-fail"), e.bearer())
	if resp.StatusCode != 502 || decodeError(t, resp)["code"] != "provider_unavailable" {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	rows := e.logRows()
	if len(rows) != 1 {
		t.Fatalf("log rows = %d, want exactly 1", len(rows))
	}
	row := rows[0]
	if row["status"] != float64(502) || row["error_code"] != "provider_unavailable" {
		t.Fatalf("log row = %v", row)
	}
	if row["model"] != "rule-all-fail" || row["routing_rule_id"] != float64(rule.ID) || row["resolved_model"] != nil {
		t.Fatalf("log row routing fields = %v", row)
	}
	if row["attempts"] != float64(2) {
		t.Fatalf("attempts = %v, want 2", row["attempts"])
	}
}

// (e) maxAttempts=3 is respected across hops: target with 2 connections +
// fallback with 1 connection all returning 500 -> 3 attempts total, never 4.
func TestRoutingMaxAttemptsAcrossHops(t *testing.T) {
	_, targetSrv := newRecordingProvider(t, 500)
	_, fallbackSrv := newRecordingProvider(t, 500)
	_, thirdSrv := newRecordingProvider(t, 500)

	ctx := context.Background()
	e := newEnv(t)
	p1, err := e.registry.SaveProvider(ctx, 0, "target", localURL(targetSrv.URL)+"/v1", []registry.ConnectionInput{
		{APIKey: "sk-target-a-123456789", Enabled: true},
		{APIKey: "sk-target-b-123456789", Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.registry.AddModel(ctx, p1.ID, registry.ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	p3 := e.addProviderWithModels(localURL(thirdSrv.URL)+"/v1", "third", "gpt-4o-mini")

	e.createRule("rule-max",
		registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
		registry.RoutingHopInput{ProviderID: p3.ID, Model: "gpt-4o-mini"},
	)

	resp := e.chat(chatBody("rule-max"), e.bearer())
	resp.Body.Close()
	if resp.StatusCode != 502 {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	row := e.waitLog(1)[0]
	if row["attempts"] != float64(maxAttempts) {
		t.Fatalf("attempts = %v, want %d", row["attempts"], maxAttempts)
	}
}

// (f) A model that is not a rule identifier keeps the old behaviour: all
// enabled connections are candidates, model is forwarded verbatim, and the
// routing rule columns stay NULL.
func TestRoutingNonRuleModelUnchanged(t *testing.T) {
	up, upSrv := newRecordingProvider(t, 200)

	e := newEnv(t)
	e.addProviderWithModels(localURL(upSrv.URL)+"/v1", "plain", "gpt-4o")

	resp := e.chat(chatBody("gpt-4o"), e.bearer())
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := drain(up.model); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("upstream models = %v, want [gpt-4o]", got)
	}
	row := e.waitLog(1)[0]
	if row["model"] != "gpt-4o" || row["routing_rule_id"] != nil || row["resolved_model"] != nil {
		t.Fatalf("log row = %v, want no routing columns", row)
	}
}

// Rule identifier wins over a raw model name: when a provider registers a
// model with the same name as a rule identifier, the rule is used (and there
// is no raw-model fallback when every hop of the rule fails).
func TestRoutingRuleWinsOverRawModel(t *testing.T) {
	_, targetSrv := newRecordingProvider(t, 500)
	raw, rawSrv := newRecordingProvider(t, 200)

	e := newEnv(t)
	e.addProviderWithModels(localURL(rawSrv.URL)+"/v1", "raw", "fast-chat")
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	e.createRule("fast-chat", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})

	resp := e.chat(chatBody("fast-chat"), e.bearer())
	resp.Body.Close()
	if resp.StatusCode != 502 {
		t.Fatalf("status = %d, want 502 (rule chain fails, no raw-model fallback)", resp.StatusCode)
	}
	if got := drain(raw.model); len(got) != 0 {
		t.Fatalf("raw provider called (%v); rule identifier must win", got)
	}
}

// A hop whose provider was deleted is skipped and the next hop answers.
func TestRoutingDeletedProviderHopSkipped(t *testing.T) {
	_, targetSrv := newRecordingProvider(t, 500)
	fallback, fallbackSrv := newRecordingProvider(t, 200)

	ctx := context.Background()
	e := newEnv(t)
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	e.createRule("rule-gone",
		registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
	)
	if err := e.registry.DeleteProvider(ctx, p1.ID); err != nil {
		t.Fatal(err)
	}

	resp := e.chat(chatBody("rule-gone"), e.bearer())
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200 via fallback", resp.StatusCode)
	}
	if got := drain(fallback.model); len(got) != 1 || got[0] != "gpt-4o-mini" {
		t.Fatalf("fallback models = %v", got)
	}
	row := e.waitLog(1)[0]
	if row["attempts"] != float64(1) {
		t.Fatalf("attempts = %v, want 1 (deleted provider hop is not an attempt)", row["attempts"])
	}
	if row["resolved_model"] != "gpt-4o-mini" {
		t.Fatalf("resolved_model = %v", row["resolved_model"])
	}
}

// If every hop's provider is gone, the request is 503 no_provider_configured
// (no candidate exists) and the rule id is still logged.
func TestRoutingAllHopsUnavailable(t *testing.T) {
	_, targetSrv := newRecordingProvider(t, 500)
	ctx := context.Background()
	e := newEnv(t)
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	rule := e.createRule("rule-orphan", registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"})
	if err := e.registry.DeleteProvider(ctx, p1.ID); err != nil {
		t.Fatal(err)
	}

	resp := e.chat(chatBody("rule-orphan"), e.bearer())
	defer resp.Body.Close()
	if resp.StatusCode != 503 || decodeError(t, resp)["code"] != "no_provider_configured" {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	row := e.waitLog(1)[0]
	if row["routing_rule_id"] != float64(rule.ID) || row["resolved_model"] != nil {
		t.Fatalf("log row = %v", row)
	}
}

// A non-retryable non-200 (400) on the stream path is relayed as-is: the
// fallback hop is not called and the log row records the upstream status with
// the rule id and no resolved model.
func TestSSETarget400RelayedWithoutFallback(t *testing.T) {
	target, targetSrv := newRecordingProvider(t, 400)
	fallback, fallbackSrv := newRecordingProvider(t, 200)

	e := newEnv(t)
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	rule := e.createRule("stream-rule-400",
		registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
	)
	base := e.serve()

	resp := ssePost(t, base, `{"model":"stream-rule-400","messages":[{"role":"user","content":"hi"}],"stream":true}`, e.bearer())
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(body), "upstream") {
		t.Fatalf("status=%d body=%q, want upstream 400 relayed", resp.StatusCode, body)
	}
	if got := drain(target.model); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("target models = %v, want [gpt-4o]", got)
	}
	if got := drain(fallback.model); len(got) != 0 {
		t.Fatalf("fallback called %v, want no call on non-retryable 400", got)
	}
	row := e.waitLog(1)[0]
	if row["status"] != float64(400) || row["attempts"] != float64(1) ||
		row["routing_rule_id"] != float64(rule.ID) || row["resolved_model"] != nil {
		t.Fatalf("log row = %v", row)
	}
}

// Stream path: the same hop resolution runs before the first byte; after the
// first byte, a mid-stream upstream error stays the existing in-band event
// with no retry across hops (ADR-9).
func TestRoutingStreamHopFailover(t *testing.T) {
	target, targetSrv := newRecordingProvider(t, 500)
	var fallbackModel atomic.Value
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		fallbackModel.Store(body.Model)
		writeSSE(w, chunkEvent, "data: [DONE]\n\n")
	}))
	defer fallbackSrv.Close()

	e := newEnv(t)
	p1 := e.addProviderWithModels(localURL(targetSrv.URL)+"/v1", "target", "gpt-4o")
	p2 := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	rule := e.createRule("stream-rule",
		registry.RoutingHopInput{ProviderID: p1.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: p2.ID, Model: "gpt-4o-mini"},
	)
	base := e.serve()

	resp := ssePost(t, base, `{"model":"stream-rule","messages":[{"role":"user","content":"hi"}],"stream":true}`, e.bearer())
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "chat.completion.chunk") || !strings.Contains(string(body), "[DONE]") {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
	if got := drain(target.model); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("target models = %v", got)
	}
	if got, _ := fallbackModel.Load().(string); got != "gpt-4o-mini" {
		t.Fatalf("fallback received model = %q, want gpt-4o-mini", got)
	}
	row := e.waitLog(1)[0]
	if row["model"] != "stream-rule" || row["routing_rule_id"] != float64(rule.ID) ||
		row["resolved_model"] != "gpt-4o-mini" || row["attempts"] != float64(2) {
		t.Fatalf("log row = %v", row)
	}

	// Mid-stream error after first byte: status 200 + error_code, latency 0,
	// no retry across hops.
	var midCalls atomic.Int64
	midSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		midCalls.Add(1)
		writeSSE(w, chunkEvent)
		// Abort the connection after the first chunk so the proxy sees a
		// mid-stream read error.
		panic(http.ErrAbortHandler)
	}))
	defer midSrv.Close()
	_, fb2Srv := newRecordingProvider(t, 200)
	pMid := e.addProviderWithModels(localURL(midSrv.URL)+"/v1", "mid", "gpt-4o")
	pFb2 := e.addProviderWithModels(localURL(fb2Srv.URL)+"/v1", "fb2", "gpt-4o-mini")
	e.createRule("mid-stream-rule",
		registry.RoutingHopInput{ProviderID: pMid.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: pFb2.ID, Model: "gpt-4o-mini"},
	)
	resp2 := ssePost(t, base, `{"model":"mid-stream-rule","messages":[{"role":"user","content":"hi"}],"stream":true}`, e.bearer())
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || !strings.Contains(string(body2), "[DONE]") {
		t.Fatalf("mid-stream: status=%d body=%q", resp2.StatusCode, body2)
	}
	if midCalls.Load() != 1 {
		t.Fatalf("mid target calls = %d, want 1", midCalls.Load())
	}
	rows := e.waitLog(2)
	var midRow map[string]any
	for _, r := range rows {
		if r["model"] == "mid-stream-rule" {
			midRow = r
		}
	}
	if midRow == nil || midRow["status"] != float64(200) || midRow["error_code"] != "provider_unavailable" || midRow["latency_ms"] != float64(0) {
		t.Fatalf("mid-stream log row = %v", midRow)
	}
}

// Regression A7/R2: a routing rule with a fallback hop must not reset the
// target hop's weighted split across its own connections (A36).
func TestRoutingRuleWeightedSplitWithFallback(t *testing.T) {
	var keyA, keyB atomic.Int64
	targetUp := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Authorization"), "sk-target-a-") {
			keyA.Add(1)
		} else if strings.Contains(r.Header.Get("Authorization"), "sk-target-b-") {
			keyB.Add(1)
		}
		completionJSON(w, "m")
	}}
	targetSrv := httptest.NewServer(targetUp)
	t.Cleanup(targetSrv.Close)
	var fallbackCalls atomic.Int64
	fallbackUp := &stubProvider{handler: func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		completionJSON(w, "m")
	}}
	fallbackSrv := httptest.NewServer(fallbackUp)
	t.Cleanup(fallbackSrv.Close)

	e := newEnv(t)
	ctx := context.Background()
	pTarget, err := e.registry.SaveProvider(ctx, 0, "target", localURL(targetSrv.URL)+"/v1",
		[]registry.ConnectionInput{
			{APIKey: "sk-target-a-123456789", Enabled: true, Weight: intPtr(10)},
			{APIKey: "sk-target-b-123456789", Enabled: true, Weight: intPtr(20)},
		})
	if err != nil {
		t.Fatal(err)
	}
	pFallback := e.addProviderWithModels(localURL(fallbackSrv.URL)+"/v1", "fallback", "gpt-4o-mini")
	if _, err := e.registry.AddModel(ctx, pTarget.ID, registry.ModelInput{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	e.createRule("fast-chat",
		registry.RoutingHopInput{ProviderID: pTarget.ID, Model: "gpt-4o"},
		registry.RoutingHopInput{ProviderID: pFallback.ID, Model: "gpt-4o-mini"},
	)

	for range 6 {
		resp := e.chat(chatBody("fast-chat"), e.bearer())
		if resp.StatusCode != 200 {
			resp.Body.Close()
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		resp.Body.Close()
	}
	// Smooth weighted round-robin over 6 requests with weights 10:20: 2 and 4.
	if keyA.Load() != 2 || keyB.Load() != 4 {
		t.Fatalf("target connection hits = %d/%d, want 2/4 (weight 10:20)", keyA.Load(), keyB.Load())
	}
	if fallbackCalls.Load() != 0 {
		t.Fatalf("fallback calls = %d, want 0", fallbackCalls.Load())
	}
}
