package openaiapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// The envelope must serialize exactly like the contract example:
// nested under "error", with code/type/message/param/request_id, never a stack.
func TestErrorEnvelopeShape(t *testing.T) {
	env := NewError("req_01JFX3M9V7YQ2R8K4T6B1C0D2E", CodeInvalidAPIKey, "API key tidak valid atau sudah kedaluwarsa")
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	body, ok := raw["error"].(map[string]any)
	if !ok {
		t.Fatalf("want top-level error object, got %v", raw)
	}
	for _, k := range []string{"message", "type", "code", "param", "request_id"} {
		if _, ok := body[k]; !ok {
			t.Errorf("error body missing %q: %s", k, b)
		}
	}
	if s := string(b); strings.Contains(s, "stack") {
		t.Errorf("envelope must never carry a stack: %s", s)
	}
	if body["code"] != string(CodeInvalidAPIKey) {
		t.Errorf("code = %v, want %v", body["code"], CodeInvalidAPIKey)
	}
	if body["request_id"] != "req_01JFX3M9V7YQ2R8K4T6B1C0D2E" {
		t.Errorf("request_id = %v", body["request_id"])
	}
}

// Every machine code in contracts.md must map to the documented HTTP status.
func TestCodeStatusClosedList(t *testing.T) {
	want := map[Code]int{
		CodeInvalidAPIKey:          401,
		CodeAPIKeyExpired:          401,
		CodeInvalidRequest:         400,
		CodeUnsupportedEndpoint:    404,
		CodeRateLimited:            429,
		CodeModelNotAllowed:        403,
		CodeIPNotAllowed:           403,
		CodeProviderUnavailable:    502,
		CodeNoProviderConfigured:   503,
		CodeAPIKeyStoreUnavailable: 503,
		CodeUnauthorizedAdmin:      401,
		CodeForbiddenAdmin:         403,
		CodeUserNotFound:           404,
		CodeProviderNotFound:       404,
		CodeNotFound:               404,
		CodeConflict:               409,
		CodeValidationFailed:       422,
		CodeInternalError:          500,
	}
	for code, status := range want {
		if got := Status(code); got != status {
			t.Errorf("Status(%s) = %d, want %d", code, got, status)
		}
	}
	if got := Status(Code("unlisted")); got != 500 {
		t.Errorf("unknown code must fall back to 500, got %d", got)
	}
}

// request_id shape: req_ + ULID (26 chars, Crockford base32, uppercase).
func TestNewRequestID(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		id := NewRequestID()
		if !strings.HasPrefix(id, "req_") {
			t.Fatalf("id %q missing req_ prefix", id)
		}
		ulid := strings.TrimPrefix(id, "req_")
		if len(ulid) != 26 {
			t.Fatalf("ulid %q length = %d, want 26", ulid, len(ulid))
		}
		if ulid != strings.ToUpper(ulid) {
			t.Fatalf("ulid %q not uppercase", ulid)
		}
		if strings.ContainsAny(ulid, "ILOU") {
			t.Fatalf("ulid %q contains ambiguous Crockford letters", ulid)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

// The published completion type must carry usage + finish_reason + chunk delta
// (contract-check asserts these fields in the docs; the wire type must match).
func TestCompletionAndChunkRoundTrip(t *testing.T) {
	comp := Completion{
		ID: "chatcmpl-9f2a1c", Object: "chat.completion", Created: 1766300000,
		Model: "openai/gpt-4o-mini",
		Choices: []Choice{{
			Index:        0,
			Message:      &Message{Role: "assistant", Content: "Halo!"},
			FinishReason: ptr("stop"),
		}},
		Usage: Usage{PromptTokens: 8, CompletionTokens: 2, TotalTokens: 10},
	}
	b, err := json.Marshal(comp)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	usage, ok := raw["usage"].(map[string]any)
	if !ok {
		t.Fatalf("completion missing usage: %s", b)
	}
	if usage["prompt_tokens"] != float64(8) || usage["completion_tokens"] != float64(2) || usage["total_tokens"] != float64(10) {
		t.Errorf("usage tokens wrong: %v", usage)
	}
	if raw["object"] != "chat.completion" {
		t.Errorf("object = %v", raw["object"])
	}

	chunk := Chunk{
		ID: "chatcmpl-9f2a1c", Object: "chat.completion.chunk", Created: 1766300000,
		Model: "openai/gpt-4o-mini",
		Choices: []Choice{{
			Index: 0,
			Delta: &Message{Content: "Halo"},
		}},
	}
	b, err = json.Marshal(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"chat.completion.chunk"`) {
		t.Errorf("chunk object wrong: %s", b)
	}
	if !strings.Contains(string(b), `"delta"`) {
		t.Errorf("chunk missing delta: %s", b)
	}
}

func ptr(s string) *string { return &s }
