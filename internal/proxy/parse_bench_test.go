package proxy

import (
	"strings"
	"testing"

	"goga/pkg/openaiapi"
)

// Sinks keep the benchmark loop's result observable.
var (
	sinkUsage  openaiapi.Usage
	sinkStream bool
)

// E3/E4: a 4 MB request/response body must not allocate the decoded shape.
// These live as benchmarks (not TestAllocsPerRun) because go test's bench
// harness measures allocations reliably where testing.Benchmark in a test
// can be optimized differently.
func BenchmarkParseChatRequest4MB(b *testing.B) {
	body := []byte(`{"model":"m1","stream":true,"messages":[{"role":"user","content":"` +
		strings.Repeat("x", 4<<20) + `"}]}`)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_, stream, ok := parseChatRequest(body)
		sinkStream = stream
		if !ok {
			b.Fatal("large body rejected")
		}
	}
}

func BenchmarkParseUsage4MB(b *testing.B) {
	body := []byte(`{"choices":[{"message":{"content":"` + strings.Repeat("x", 4<<20) +
		`"}}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		u, ok := parseUsage(body)
		sinkUsage = u
		if !ok {
			b.Fatal("usage not found")
		}
	}
}
