package proxy

import (
	"encoding/json"
	"strings"
	"testing"
)

// rewriteModel must replace only the top-level model value and leave every
// other byte of the body untouched (#19: no decode+marshal round trip).
func TestRewriteModelSplicesOnlyModelValue(t *testing.T) {
	cases := []struct {
		name, body, model, want string
	}{
		{
			name:  "plain",
			body:  `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			model: "gpt-4o-mini",
			want:  `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}],"stream":true}`,
		},
		{
			name:  "model-not-first-and-whitespace",
			body:  "{\n  \"messages\": [],\n  \"model\" : \"a\",\n  \"temperature\": 0.5\n}",
			model: "b",
			want:  "{\n  \"messages\": [],\n  \"model\" : \"b\",\n  \"temperature\": 0.5\n}",
		},
		{
			name:  "nested-model-key-untouched",
			body:  `{"messages":[{"model":"inner","content":"x"}],"model":"outer"}`,
			model: "hop",
			want:  `{"messages":[{"model":"inner","content":"x"}],"model":"hop"}`,
		},
		{
			name:  "escaped-model-name",
			body:  `{"model":"old","messages":[]}`,
			model: "a\"b\\c\n",
			want:  `{"model":"a\"b\\c\n","messages":[]}`,
		},
		{
			name:  "model-value-with-escapes-replaced-wholesale",
			body:  `{"model":"a\"b\\c","messages":[]}`,
			model: "x",
			want:  `{"model":"x","messages":[]}`,
		},
		{
			name:  "model-in-string-value-not-a-key",
			body:  `{"prompt":"\"model\":\"fake\"","model":"real"}`,
			model: "hop",
			want:  `{"prompt":"\"model\":\"fake\"","model":"hop"}`,
		},
		{
			name:  "model-value-is-not-a-string",
			body:  `{"model":123,"messages":[]}`,
			model: "hop",
			want:  `{"model":"hop","messages":[]}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := string(rewriteModel([]byte(c.body), c.model))
			if got != c.want {
				t.Fatalf("rewriteModel = %q, want %q", got, c.want)
			}
			// The result must still be valid JSON with the new model.
			var v struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal([]byte(got), &v); err != nil {
				t.Fatalf("result is not valid JSON: %v", err)
			}
			if v.Model != c.model {
				t.Fatalf("model = %q, want %q", v.Model, c.model)
			}
		})
	}
}

// A body that cannot be rewritten is forwarded verbatim, never corrupted.
func TestRewriteModelLeavesMalformedBodyAlone(t *testing.T) {
	for _, body := range []string{
		`not json`,
		`[]`,
		`{"messages":[]}`,
		`{"model":"a"`,
		`{"model":"a",}`,
		``,
	} {
		if got := string(rewriteModel([]byte(body), "hop")); got != body {
			t.Errorf("rewriteModel(%q) = %q, want unchanged", body, got)
		}
	}
}

// A 4 MB prompt must not be decoded: the rewritten body keeps the prompt and
// allocates about one copy of the body (#19).
func TestRewriteModelLargeBodyKeepsContent(t *testing.T) {
	big := strings.Repeat("a", 4<<20)
	body := `{"model":"old","messages":[{"role":"user","content":"` + big + `"}]}`
	out := string(rewriteModel([]byte(body), "hop"))
	if !strings.HasPrefix(out, `{"model":"hop","messages":[{"role":"user","content":"`) || !strings.HasSuffix(out, `"}]}`) {
		t.Fatalf("unexpected rewrite result prefix/suffix")
	}
	if len(out) != len(body)+len("hop")-len("old") {
		t.Fatalf("length = %d, want %d", len(out), len(body)+len("hop")-len("old"))
	}
	if !strings.Contains(out, big) {
		t.Fatal("large prompt content lost")
	}
}
