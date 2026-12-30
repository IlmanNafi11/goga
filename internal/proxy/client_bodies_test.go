package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"goga/internal/registry"
)

// Real OpenAI-compatible clients (Claude Code, Codex, opencode) send chat
// requests whose message content can be an array of content parts, null with
// tool_calls, or carry extra fields such as reasoning_content. The proxy must
// accept any valid chat completions body and forward it verbatim, whether the
// model is a raw provider model or a routing rule identifier.
func TestClientCompatibleChatBodies(t *testing.T) {
	bodies := []struct {
		name string
		body string
	}{
		{
			name: "content parts array",
			body: `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"halo"}]}]}`,
		},
		{
			name: "tool call assistant message with null content",
			body: `{"model":"m","messages":[{"role":"user","content":"what is the weather?"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"sunny"}]}`,
		},
		{
			name: "reasoning and name fields",
			body: `{"model":"m","messages":[{"role":"user","content":"hi","name":"alice"}],"reasoning_effort":"low","tools":[{"type":"function","function":{"name":"weather"}}]}`,
		},
	}

	for _, tc := range bodies {
		t.Run(tc.name, func(t *testing.T) {
			var forwarded string
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				forwarded = string(b)
				completionJSON(w, "m")
			}))
			defer up.Close()

			e := newEnv(t)
			e.addProvider(localURL(up.URL)+"/v1", "sk-up-123456789")
			resp := e.chat(tc.body, e.bearer())
			if resp.StatusCode != 200 {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				t.Fatalf("status = %d, want 200; body = %s", resp.StatusCode, b)
			}
			resp.Body.Close()
			if forwarded != tc.body {
				t.Fatalf("upstream body = %s, want verbatim %s", forwarded, tc.body)
			}
		})
	}
}

// The same body shapes must work when the client names a routing rule.
func TestClientCompatibleChatBodyViaRoutingRule(t *testing.T) {
	const ruleBody = `{"model":"my-rule","messages":[{"role":"user","content":[{"type":"text","text":"halo"}]}]}`
	var forwardedModel string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		_ = json.NewDecoder(r.Body).Decode(&v)
		forwardedModel, _ = v["model"].(string)
		completionJSON(w, "m")
	}))
	defer up.Close()

	e := newEnv(t)
	e.addProvider(localURL(up.URL)+"/v1", "sk-up-123456789")
	conns, _ := e.registry.Snapshot()
	if len(conns) == 0 {
		t.Fatal("no connections in snapshot")
	}
	if _, err := e.registry.AddModel(context.Background(), conns[0].ProviderID, registry.ModelInput{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.registry.CreateRule(context.Background(), registry.RoutingRuleInput{
		Identifier: "my-rule",
		Target:     registry.RoutingHopInput{ProviderID: conns[0].ProviderID, Model: "m"},
	}); err != nil {
		t.Fatal(err)
	}

	resp := e.chat(ruleBody, e.bearer())
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("status = %d, want 200; body = %s", resp.StatusCode, b)
	}
	resp.Body.Close()
	if forwardedModel != "m" {
		t.Fatalf("forwarded model = %q, want %q", forwardedModel, "m")
	}
}
