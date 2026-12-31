package proxy

// Benchmarks backing the performance issues (#18-#34). Run with
//   go test -bench . -benchmem ./internal/proxy ./internal/usagelog ./internal/registry ./internal/console

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"goga/internal/access"
	"goga/internal/registry"
)

// #20: per-take cost must not grow with the number of keys holding a window.
func BenchmarkLimiterTake(b *testing.B) {
	for _, keys := range []int{1, 100, 1000, 10000} {
		b.Run(fmt.Sprintf("keys=%d", keys), func(b *testing.B) {
			rl := newRateLimiter()
			lim := access.VirtualKeyLimitsView{MaxRequests: new(int64(1 << 40)), MaxRequestsPeriod: new("1m")}
			for id := int64(1); id <= int64(keys); id++ {
				rl.take(id, "203.0.113.1", lim)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rl.take(1, "203.0.113.1", lim)
			}
		})
	}
}

// #30: orderEach() should not allocate per request.
func BenchmarkFailoverOrder(b *testing.B) {
	for _, n := range []int{4, 64} {
		b.Run(fmt.Sprintf("conns=%d", n), func(b *testing.B) {
			conns := make([]registry.Connection, n)
			for i := range conns {
				conns[i] = registry.Connection{ID: int64(i + 1), Weight: 10 + i%5}
			}
			f := newFailover(time.Minute)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				f.orderEach(conns, conns, nil, func(registry.Connection) {})
			}
		})
	}
}

// #19: rewriting only the model field must stay proportional to the body.
func BenchmarkRewriteModelLargeBody(b *testing.B) {
	for _, size := range []int{4 << 10, 256 << 10, 4 << 20} {
		b.Run(fmt.Sprintf("body=%d", size), func(b *testing.B) {
			pad := make([]byte, size)
			for i := range pad {
				pad[i] = 'a'
			}
			body, err := json.Marshal(map[string]any{
				"model":    "client-model",
				"messages": []map[string]string{{"role": "user", "content": string(pad)}},
			})
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if out := rewriteModel(body, "hop-model"); string(out) == "" {
					b.Fatal("empty rewrite")
				}
			}
		})
	}
}
