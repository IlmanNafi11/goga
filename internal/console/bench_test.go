package console

// Benchmarks backing the console allocation issues (#34).

import (
	"context"
	"testing"

	"goga/internal/usagelog"
)

// mountedOver builds a Console over a fresh env for benchmarks.
func mountedOver(b *testing.B, e *env) *Console {
	b.Helper()
	k, err := Mount(Deps{Access: e.access, Registry: e.reg, UsageLog: e.logs, Session: e.sess, Secret: make([]byte, 32)})
	if err != nil {
		b.Fatal(err)
	}
	return k
}

// #34: an empty page must not build the name maps at all.
func BenchmarkNewLogNameResolverEmpty(b *testing.B) {
	e := newEnv(&testing.T{})
	k := mountedOver(b, e)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = k.newLogNameResolver(context.Background(), nil)
	}
}

// #34: rows with no provider/rule/key references skip the maps.
func BenchmarkNewLogNameResolverRowsNoRefs(b *testing.B) {
	e := newEnv(&testing.T{})
	k := mountedOver(b, e)
	rows := []usagelog.LogRow{{RequestID: "req_1"}, {RequestID: "req_2"}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = k.newLogNameResolver(context.Background(), rows)
	}
}
