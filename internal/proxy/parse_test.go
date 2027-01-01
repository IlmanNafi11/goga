package proxy

import "testing"

// E3: parseChatRequest only needs model, whether messages is a non-empty
// array, and stream; the scanner must accept the same shapes as a full
// decode (content string/parts/null, tool_calls, extra fields) and must not
// allocate per body size.
func TestParseChatRequestShapes(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantModel string
		wantOK    bool
		wantStr   bool
	}{
		{"content string", `{"model":"m1","messages":[{"role":"user","content":"hi"}]}`, "m1", true, false},
		{"content parts", `{"model":"m1","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`, "m1", true, false},
		{"content null with tool_calls", `{"model":"m1","messages":[{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`, "m1", true, false},
		{"stream true", `{"model":"m1","stream":true,"messages":[{"role":"user","content":"hi"}]}`, "m1", true, true},
		{"stream false", `{"model":"m1","stream":false,"messages":[{"role":"user","content":"hi"}]}`, "m1", true, false},
		{"extra fields", `{"temperature":0.2,"model":"m2","messages":[{"role":"user","content":"hi"}],"max_tokens":10}`, "m2", true, false},
		{"pretty printed", "{\n  \"model\": \"m3\",\n  \"messages\": [\n    {\"role\":\"user\",\"content\":\"hi\"}\n  ],\n  \"stream\": true\n}", "m3", true, true},
		{"escaped model", `{"model":"m\u0034","messages":[{"role":"user","content":"hi"}]}`, "m4", true, false},
		{"empty model", `{"model":"","messages":[{"role":"user","content":"hi"}]}`, "", false, false},
		{"blank model", `{"model":"   ","messages":[{"role":"user","content":"hi"}]}`, "", false, false},
		{"empty messages", `{"model":"m1","messages":[]}`, "", false, false},
		{"messages not array", `{"model":"m1","messages":"x"}`, "", false, false},
		{"messages null", `{"model":"m1","messages":null}`, "", false, false},
		{"messages element not object", `{"model":"m1","messages":[1]}`, "", false, false},
		{"missing model", `{"messages":[{"role":"user","content":"hi"}]}`, "", false, false},
		{"missing messages", `{"model":"m1"}`, "", false, false},
		{"invalid json", `{"model":"m1","messages":[`, "", false, false},
		{"not object", `[1,2]`, "", false, false},
		{"stream not bool", `{"model":"m1","stream":"yes","messages":[{"role":"user","content":"hi"}]}`, "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model, stream, ok := parseChatRequest([]byte(tc.body))
			if ok != tc.wantOK || model != tc.wantModel || stream != tc.wantStr {
				t.Fatalf("parseChatRequest(%s) = (%q, %v, %v), want (%q, %v, %v)",
					tc.body, model, stream, ok, tc.wantModel, tc.wantStr, tc.wantOK)
			}
		})
	}
}

// E4: parseUsage reads the top-level usage object without decoding the
// choices array, matching the old full decode on the shapes that matter.
func TestParseUsageShapes(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		want    bool
		prompt  int
		complet int
		total   int
	}{
		{"usage present", `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`, true, 3, 4, 7},
		{"usage first", `{"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3},"choices":[]}`, true, 1, 2, 3},
		{"usage null", `{"choices":[],"usage":null}`, false, 0, 0, 0},
		{"usage missing", `{"choices":[]}`, false, 0, 0, 0},
		{"nested usage in choices ignored", `{"choices":[{"message":{"usage":{"prompt_tokens":9}}}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`, true, 2, 1, 3},
		{"nested only", `{"choices":[{"message":{"usage":{"prompt_tokens":9}}}]}`, false, 0, 0, 0},
		{"pretty printed", "{\n  \"choices\": [\n    {\"text\":\"hi\"}\n  ],\n  \"usage\": {\n    \"prompt_tokens\": 5,\n    \"completion_tokens\": 6,\n    \"total_tokens\": 11\n  }\n}", true, 5, 6, 11},
		{"usage not object", `{"choices":[],"usage":5}`, false, 0, 0, 0},
		{"usage array", `{"choices":[],"usage":[]}`, false, 0, 0, 0},
		{"invalid json", `{"choices":[],"usage":`, false, 0, 0, 0},
		{"not object", `[]`, false, 0, 0, 0},
		{"empty body", ``, false, 0, 0, 0},
		{"escaped usage key", `{"choices":[],"\u0075sage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`, true, 1, 1, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, ok := parseUsage([]byte(tc.body))
			if ok != tc.want {
				t.Fatalf("parseUsage(%s) ok = %v, want %v", tc.body, ok, tc.want)
			}
			if !ok {
				return
			}
			if u.PromptTokens != tc.prompt || u.CompletionTokens != tc.complet || u.TotalTokens != tc.total {
				t.Fatalf("parseUsage(%s) = %+v, want %d/%d/%d", tc.body, u, tc.prompt, tc.complet, tc.total)
			}
		})
	}
}
