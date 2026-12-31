package proxy

import (
	"runtime"
	"strings"
	"testing"
)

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

// E3: a 4 MB prompt must not allocate the decoded body.
func TestParseChatRequestLargeBodyAllocations(t *testing.T) {
	body := []byte(`{"model":"m1","stream":true,"messages":[{"role":"user","content":"` +
		strings.Repeat("x", 4<<20) + `"}]}`)
	// Warm the caches, then measure bytes allocated over a few parses.
	parseChatRequest(body)
	const runs = 10
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range runs {
		if _, _, ok := parseChatRequest(body); !ok {
			t.Fatal("large body rejected")
		}
	}
	runtime.ReadMemStats(&after)
	perOp := (after.TotalAlloc - before.TotalAlloc) / runs
	if perOp > 1024 {
		t.Fatalf("parseChatRequest on 4 MB body allocated %d bytes/op, want <= 1024", perOp)
	}
}
