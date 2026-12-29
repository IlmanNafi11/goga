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

// R12-0 characterization: the marshal-failure fallback used by the proxy and
// console must stay byte-identical to marshalling the internal_error envelope
// with an empty request id (R12-2 moves it behind MarshalEnvelope).
func TestErrorEnvelopeFallbackBytes(t *testing.T) {
	b, err := json.Marshal(NewError("", CodeInternalError, "internal"))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"error":{"message":"internal","type":"server_error","code":"internal_error","param":null,"request_id":""}}`
	if string(b) != want {
		t.Fatalf("fallback envelope = %s, want %s", b, want)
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
