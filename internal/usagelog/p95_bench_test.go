package usagelog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"goga/internal/platform"
)

// #21: SummaryWindow's p95 must not degrade to a full sort+OFFSET scan as the
// window grows. Seed n rows over a 24h window, then time SummaryWindow.
func BenchmarkSummaryWindowP95(b *testing.B) {
	for _, n := range []int{1000, 100000} {
		b.Run(fmt.Sprintf("rows=%d", n), func(b *testing.B) {
			db, err := platform.Open(platform.Config{Path: filepath.Join(b.TempDir(), "goga.db")})
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			var uid, kid int64
			if err := db.QueryRow(`INSERT INTO users(email,created_at,updated_at) VALUES('a@example.com','2026-12-21T00:00:00Z','2026-12-21T00:00:00Z') RETURNING id`).Scan(&uid); err != nil {
				b.Fatal(err)
			}
			if err := db.QueryRow(`INSERT INTO api_keys(user_id,key_hash,key_prefix,created_at) VALUES(?,?,'sk-goga-7Qm2','2026-12-21T00:00:00Z') RETURNING id`, uid, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef").Scan(&kid); err != nil {
				b.Fatal(err)
			}
			now := time.Now().UTC()
			tx, err := db.BeginTx(context.Background(), nil)
			if err != nil {
				b.Fatal(err)
			}
			stmt, err := tx.Prepare(`INSERT INTO request_log(request_id,user_id,api_key_id,endpoint,model,status,error_code,attempts,latency_ms,started_at) VALUES(?,?,?,?,?,200,'',1,?,?)`)
			if err != nil {
				b.Fatal(err)
			}
			for i := range n {
				ts := platform.FormatTS(now.Add(-time.Duration(i%86400) * time.Second))
				if _, err := stmt.Exec(fmt.Sprintf("req_%d", i), uid, kid, "/v1/chat/completions", "m", (i*37)%5000, ts); err != nil {
					b.Fatal(err)
				}
			}
			stmt.Close()
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			s := New(db, Config{})
			defer s.Close()
			ctx := context.Background()
			from, to := now.Add(-24*time.Hour), now
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := s.SummaryWindow(ctx, from, to); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
