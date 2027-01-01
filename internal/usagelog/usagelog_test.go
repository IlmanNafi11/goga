package usagelog

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"goga/internal/platform/platformtest"
)

func newStore(t *testing.T, tune func(*Config)) *fixture {
	t.Helper()
	db := platformtest.OpenDB(t)
	seed, err := db.Exec(`INSERT INTO users(email, created_at, updated_at) VALUES('a@example.com','2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := seed.LastInsertId()
	key, err := db.Exec(`INSERT INTO api_keys(user_id, key_hash, key_prefix, expires_at, created_at) VALUES(?,?,?,'2027-01-01T00:00:00Z','2026-12-21T00:00:00Z')`,
		uid, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "sk-goga-7Qm2")
	if err != nil {
		t.Fatal(err)
	}
	kid, _ := key.LastInsertId()
	cfg := Config{FlushInterval: 250 * time.Millisecond, BatchSize: 256, QueueSize: 1024, Retention: 24 * time.Hour}
	if tune != nil {
		tune(&cfg)
	}
	return &fixture{Store: New(db, cfg), uid: uid, kid: kid}
}

func ev(id string, status int, errorCode string) LogEvent {
	return LogEvent{
		RequestID: id, Endpoint: "/v1/chat/completions", Model: "m",
		Status: status, ErrorCode: errorCode, Attempts: 1,
		StartedAt: time.Now().UTC(),
	}
}

// fixture wires a Store to the seeded user/key ids the log rows reference.
type fixture struct {
	*Store
	uid, kid int64
}

func (f *fixture) event(id string, status int, errorCode string) LogEvent {
	e := ev(id, status, errorCode)
	e.UserID, e.APIKeyID = f.uid, f.kid
	return e
}

func countRows(t *testing.T, f *fixture) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM request_log`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Submit is non-blocking; a batch is flushed within the interval.
func TestSubmitFlushesWithinInterval(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	start := time.Now()
	if err := s.Submit(s.event("req_A", 200, "")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for countRows(t, s) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("row not flushed within 2s (flush interval 250ms)")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("flush took %v, want well under 250ms + slack", elapsed)
	}
}

// Exactly one row per request_id; resubmitting the same event is ignored.
func TestDuplicateRequestIDIgnored(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	e := s.event("req_DUP", 200, "")
	for range 3 {
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	s.Flush()
	if n := countRows(t, s); n != 1 {
		t.Fatalf("rows = %d, want 1", n)
	}
}

// A batch also flushes on size, not only on time.
func TestBatchSizeFlush(t *testing.T) {
	s := newStore(t, func(c *Config) { c.FlushInterval = time.Hour; c.BatchSize = 3 })
	defer s.Close()
	for i, id := range []string{"req_1", "req_2", "req_3"} {
		if err := s.Submit(s.event(id, 200, "")); err != nil {
			t.Fatal(err)
		}
		_ = i
	}
	deadline := time.Now().Add(2 * time.Second)
	for countRows(t, s) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("batch-size flush did not happen: rows=%d", countRows(t, s))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Purge removes only rows older than the retention window, in bounded batches.
func TestPurgeOnlyOlderThanRetention(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	old := s.event("req_OLD", 200, "")
	old.StartedAt = time.Now().Add(-25 * time.Hour).UTC()
	recent := s.event("req_NEW", 200, "")
	if err := s.Submit(old); err != nil {
		t.Fatal(err)
	}
	if err := s.Submit(recent); err != nil {
		t.Fatal(err)
	}
	s.Flush()
	if n := countRows(t, s); n != 2 {
		t.Fatalf("rows before purge = %d, want 2", n)
	}
	deleted, err := s.PurgeOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("purged %d, want 1", deleted)
	}
	var got string
	if err := s.db.QueryRow(`SELECT request_id FROM request_log`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "req_NEW" {
		t.Fatalf("kept %q, want req_NEW", got)
	}
}

// A write failure never fails the caller (rank 2: log must not break the request).
func TestSubmitNeverFailsCallerOnStoreError(t *testing.T) {
	s := newStore(t, nil)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	var logged strings.Builder
	restore := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(restore)
	if err := s.Submit(s.event("req_X", 200, "")); err != nil && !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("Submit error = %v, want nil or ErrStoreUnavailable", err)
	}
	s.Flush()
	s.Close()
	if !strings.Contains(logged.String(), "batch insert failed") {
		t.Errorf("store failure was not logged; got %q", logged.String())
	}
}

// Queue full -> the event is dropped and counted, never inserted synchronously
// from Submit (#22): the log must not run SQLite on the request path.
func TestQueueFullDropsInsteadOfSyncInsert(t *testing.T) {
	s := newStore(t, func(c *Config) { c.FlushInterval = time.Hour; c.QueueSize = 1; c.BatchSize = 1000 })
	defer s.Close()
	for i := range 5 {
		if err := s.Submit(s.event("req_Q"+string(rune('A'+i)), 200, "")); err != nil {
			t.Fatalf("Submit %d = %v, want nil", i, err)
		}
	}
	s.Flush()
	if n := countRows(t, s); n != 1 {
		t.Fatalf("rows = %d, want 1 (queued); the other 4 were dropped", n)
	}
	if got := s.dropped.Load(); got != 4 {
		t.Fatalf("dropped = %d, want 4", got)
	}
}

// Query (O8) filters and pages by cursor, newest first.
func TestQueryFiltersAndCursor(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	base := time.Now().Add(-time.Hour).UTC()
	for i := range 5 {
		e := s.event("req_Q"+string(rune('0'+i)), 200, "")
		if i == 4 {
			e.Status, e.ErrorCode = 502, "provider_unavailable"
		}
		e.StartedAt = base.Add(time.Duration(i) * time.Minute)
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	s.Flush()

	page, err := s.Query(context.Background(), QueryFilter{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 2 || page.Rows[0].RequestID != "req_Q4" || page.NextCursor == nil {
		t.Fatalf("page1 = %+v (next %v), want newest 2 and a cursor", page.Rows, page.NextCursor)
	}
	page2, err := s.Query(context.Background(), QueryFilter{Limit: 2, Cursor: *page.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Rows) != 2 || page2.Rows[0].RequestID != "req_Q2" {
		t.Fatalf("page2 = %+v", page2.Rows)
	}
	errPage, err := s.Query(context.Background(), QueryFilter{ErrorCode: "provider_unavailable", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(errPage.Rows) != 1 || errPage.Rows[0].Status != 502 {
		t.Fatalf("filtered = %+v", errPage.Rows)
	}
	if _, err := s.Query(context.Background(), QueryFilter{Limit: 201}); !errors.Is(err, ErrValidation) {
		t.Fatalf("limit 201: %v, want ErrValidation", err)
	}
	if _, err := s.Query(context.Background(), QueryFilter{Limit: 10, Cursor: "not-a-cursor"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad cursor: %v, want ErrValidation", err)
	}
}

// Summary aggregates the last 24 hours for the Dashboard stat cards:
// Total requests, Success rate, Avg latency, Total tokens. A row counts as a
// success when status = 200 and error_code is empty (a 200 mid-stream SSE
// error is a failure). Only rows inside the window, starting at from, are counted.
func TestSummaryLast24h(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	// Inside the window: 2 successes (one with tokens), 1 failure.
	ok1 := s.event("req_S1", 200, "")
	ok1.StartedAt = now.Add(-1 * time.Hour)
	ok1.PromptTokens, ok1.CompletionTokens = 8, 2
	ok1.LatencyMS = 400
	ok2 := s.event("req_S2", 200, "")
	ok2.StartedAt = now.Add(-2 * time.Hour)
	ok2.LatencyMS = 600
	bad := s.event("req_S3", 502, "provider_unavailable")
	bad.StartedAt = now.Add(-3 * time.Hour)
	bad.LatencyMS = 1000
	sse := s.event("req_S4", 200, "provider_unavailable") // mid-stream error = failure
	sse.StartedAt = now.Add(-4 * time.Hour)
	sse.LatencyMS = 0
	// Outside the window: must not count.
	old := s.event("req_S5", 200, "")
	old.StartedAt = now.Add(-25 * time.Hour)
	old.PromptTokens, old.CompletionTokens = 100, 50
	old.LatencyMS = 5000
	for _, e := range []LogEvent{ok1, ok2, bad, sse, old} {
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	s.Flush()

	sum, err := s.SummaryWindow(ctx, now.Add(-24*time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if sum.TotalRequests != 4 {
		t.Errorf("total = %d, want 4", sum.TotalRequests)
	}
	if sum.SuccessRequests != 2 {
		t.Errorf("success = %d, want 2", sum.SuccessRequests)
	}
	if sum.TotalTokens != 10 {
		t.Errorf("tokens = %d, want 10", sum.TotalTokens)
	}
	// avg latency over the 4 in-window rows: (400+600+1000+0)/4 = 500
	if sum.AvgLatencyMS != 500 {
		t.Errorf("avg latency = %d, want 500", sum.AvgLatencyMS)
	}

	empty, err := s.SummaryWindow(ctx, now.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if empty.TotalRequests != 0 || empty.AvgLatencyMS != 0 || empty.TotalTokens != 0 {
		t.Errorf("empty summary = %+v, want zeros", empty)
	}
}

// Routing columns (ADR-9): LogEvent.RoutingRuleID/ResolvedModel persist as
// nullable columns and read back through Query; zero values are NULL.
func TestQueryRoutingColumns(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	base := time.Now().Add(-time.Hour).UTC()

	withRule := s.event("req_R1", 200, "")
	withRule.RoutingRuleID = 3
	withRule.ResolvedModel = "gpt-4o-mini"
	withRule.StartedAt = base
	withoutRule := s.event("req_R2", 200, "")
	withoutRule.StartedAt = base.Add(time.Minute)

	for _, e := range []LogEvent{withRule, withoutRule} {
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	s.Flush()
	page, err := s.Query(context.Background(), QueryFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(page.Rows))
	}
	var r1, r2 LogRow
	for _, r := range page.Rows {
		if r.RequestID == "req_R1" {
			r1 = r
		} else {
			r2 = r
		}
	}
	if r1.RoutingRuleID == nil || *r1.RoutingRuleID != 3 || r1.ResolvedModel == nil || *r1.ResolvedModel != "gpt-4o-mini" {
		t.Fatalf("row with rule = %+v", r1)
	}
	if r2.RoutingRuleID != nil || r2.ResolvedModel != nil {
		t.Fatalf("row without rule = %+v, want NULL routing columns", r2)
	}
}

// StatusGroup filters a class: "success" = status 200 with empty error_code,
// "error" = anything else (non-200 or a 200 mid-stream error). Exact Status
// still wins when both are given.
func TestQueryStatusGroup(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	base := time.Now().Add(-time.Hour).UTC()
	rows := []struct {
		id     string
		status int
		code   string
	}{
		{"req_G1", 200, ""},
		{"req_G2", 502, "provider_unavailable"},
		{"req_G3", 200, "provider_unavailable"}, // mid-stream error = error
		{"req_G4", 401, "invalid_api_key"},
	}
	for i, r := range rows {
		e := s.event(r.id, r.status, r.code)
		e.StartedAt = base.Add(time.Duration(i) * time.Minute)
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	s.Flush()
	ctx := context.Background()
	success, err := s.Query(ctx, QueryFilter{StatusGroup: "success", Limit: 50})
	if err != nil || len(success.Rows) != 1 || success.Rows[0].RequestID != "req_G1" {
		t.Fatalf("success = %+v, %v; want only req_G1", success.Rows, err)
	}
	errs, err := s.Query(ctx, QueryFilter{StatusGroup: "error", Limit: 50})
	if err != nil || len(errs.Rows) != 3 {
		t.Fatalf("error = %+v, %v; want 3 rows", errs.Rows, err)
	}
	if _, err := s.Query(ctx, QueryFilter{StatusGroup: "bogus", Limit: 50}); !errors.Is(err, ErrValidation) {
		t.Fatalf("bogus group: %v, want ErrValidation", err)
	}
}

// The status_group filter is served by the v9 partial indexes (plan v14 G7):
// error reads idx_rl_error, success reads idx_rl_success, no table scan.
func TestQueryStatusGroupIndex(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	cases := []struct {
		group   string
		wantAny []string
	}{
		{"error", []string{"idx_rl_error"}},
		// The v10 covering index (error_code, started_at, request_id) also
		// serves the success predicate, so SQLite may pick it instead of the
		// v9 partial index. Either is index-driven without a temp sort.
		{"success", []string{"idx_rl_success", "idx_rl_error_code_started"}},
	}
	for _, c := range cases {
		// The query shape Query builds for a status_group filter over a window.
		where := "(status <> 200 OR error_code <> '')"
		if c.group == "success" {
			where = "status = 200 AND error_code = ''"
		}
		rows, err := s.db.Query(`EXPLAIN QUERY PLAN SELECT request_id FROM request_log
			WHERE `+where+` AND started_at <= ?
			ORDER BY started_at DESC, request_id DESC LIMIT 51`, "2026-12-21T09:00:00.000Z")
		if err != nil {
			t.Fatal(err)
		}
		var plan string
		for rows.Next() {
			var a, b, cc int
			var detail string
			if err := rows.Scan(&a, &b, &cc, &detail); err != nil {
				t.Fatal(err)
			}
			plan += detail + "\n"
		}
		rows.Close()
		matched := false
		for _, name := range c.wantAny {
			if strings.Contains(plan, name) {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("%s plan = %q, want one of %v", c.group, plan, c.wantAny)
		}
		if strings.Contains(plan, "TEMP B-TREE") {
			t.Fatalf("%s plan sorts instead of using an index: %q", c.group, plan)
		}
	}
}

// The model and error_code filters are served by composite indexes on
// (model, started_at) and (error_code, started_at): the filter and the
// started_at order come from one index, with no temp b-tree (plan v15 H10).
func TestQueryPlanModelAndErrorCode(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	cases := []struct {
		filter, arg, wantIndex string
	}{
		{"model = ?", "m", "idx_rl_model_started"},
		{"error_code = ?", "provider_unavailable", "idx_rl_error_code_started"},
	}
	for _, c := range cases {
		rows, err := s.db.Query(`EXPLAIN QUERY PLAN SELECT request_id, started_at FROM request_log
			WHERE `+c.filter+` AND started_at <= ?
			ORDER BY started_at DESC, request_id DESC LIMIT 51`, c.arg, "2026-12-21T09:00:00.000Z")
		if err != nil {
			t.Fatal(err)
		}
		var plan string
		for rows.Next() {
			var a, b, cc int
			var detail string
			if err := rows.Scan(&a, &b, &cc, &detail); err != nil {
				t.Fatal(err)
			}
			plan += detail + "\n"
		}
		rows.Close()
		if !strings.Contains(plan, c.wantIndex) {
			t.Fatalf("%s plan = %q, want index %s", c.filter, plan, c.wantIndex)
		}
		if strings.Contains(plan, "TEMP B-TREE") {
			t.Fatalf("%s plan sorts instead of using %s: %q", c.filter, c.wantIndex, plan)
		}
	}
}

// The aggregate behind SummaryWindow is served by a covering index on
// started_at: no table lookup per row (plan v15 H9). Without idx_rl_cover
// SQLite falls back to idx_rl_started and reads every row.
func TestSummaryAggregateUsesCoveringIndex(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN `+summaryAggregateSQL+
		` WHERE started_at >= ? AND started_at < ?`,
		"2026-12-21T09:00:00.000Z", "2026-12-21T10:00:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	var plan string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	rows.Close()
	if !strings.Contains(plan, "USING COVERING INDEX idx_rl_cover") {
		t.Fatalf("aggregate plan = %q, want USING COVERING INDEX idx_rl_cover", plan)
	}
}

// Enrichment columns (ADR-11): client IP, TTFT and user agent persist and read
// back; zero/negative values are NULL.
func TestQueryEnrichmentColumns(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	base := time.Now().Add(-time.Hour).UTC()

	full := s.event("req_E1", 200, "")
	full.ClientIP = "203.0.113.24"
	full.TTFTMS = 420
	full.UserAgent = "opencode/1.0"
	full.StartedAt = base
	empty := s.event("req_E2", 502, "provider_unavailable")
	empty.TTFTMS = -1
	empty.StartedAt = base.Add(time.Minute)

	for _, e := range []LogEvent{full, empty} {
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	s.Flush()
	page, err := s.Query(context.Background(), QueryFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(page.Rows))
	}
	var r1, r2 LogRow
	for _, r := range page.Rows {
		if r.RequestID == "req_E1" {
			r1 = r
		} else {
			r2 = r
		}
	}
	if r1.ClientIP == nil || *r1.ClientIP != "203.0.113.24" || r1.TTFTMS == nil || *r1.TTFTMS != 420 || r1.UserAgent == nil || *r1.UserAgent != "opencode/1.0" {
		t.Fatalf("enriched row = %+v", r1)
	}
	if r2.ClientIP != nil || r2.TTFTMS != nil || r2.UserAgent != nil {
		t.Fatalf("empty enrichment row = %+v, want NULL columns", r2)
	}
}

// SummaryWindow bounds both ends, computes the nearest-rank p95 latency and
// the prompt/completion split; Count counts rows in the same window.
func TestSummaryWindowP95SplitAndCount(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	now := time.Now().UTC()
	base := now.Add(-2 * time.Hour)
	lat := []int{100, 200, 300, 400, 500, 600, 700, 800, 900, 1000}
	for i, l := range lat {
		e := s.event("req_P"+string(rune('0'+i)), 200, "")
		e.StartedAt = base.Add(time.Duration(i) * time.Minute)
		e.LatencyMS = l
		e.PromptTokens, e.CompletionTokens = i+1, 2
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	old := s.event("req_OLD", 200, "")
	old.StartedAt = now.Add(-30 * time.Hour)
	old.LatencyMS = 99999
	old.PromptTokens, old.CompletionTokens = 100, 100
	if err := s.Submit(old); err != nil {
		t.Fatal(err)
	}
	s.Flush()

	ctx := context.Background()
	sum, err := s.SummaryWindow(ctx, now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if sum.TotalRequests != 10 || sum.SuccessRequests != 10 {
		t.Fatalf("window summary = %+v, want 10/10", sum)
	}
	if sum.TotalTokens != 10*2+55 {
		t.Fatalf("total tokens = %d, want %d", sum.TotalTokens, 10*2+55)
	}
	if sum.PromptTokens != 55 || sum.CompletionTokens != 20 {
		t.Fatalf("split = %d/%d, want 55/20", sum.PromptTokens, sum.CompletionTokens)
	}
	// Nearest-rank p95 over 10 values = rank ceil(9.5) = 10 -> 1000.
	if sum.P95LatencyMS != 1000 {
		t.Fatalf("p95 = %d, want 1000", sum.P95LatencyMS)
	}
	// R12-1: withP95=false must return identical aggregates with P95LatencyMS 0.
	noP95, err := s.SummaryWindowWithP95(ctx, now.Add(-24*time.Hour), now, false)
	if err != nil {
		t.Fatal(err)
	}
	if noP95 != (func() Summary { s2 := sum; s2.P95LatencyMS = 0; return s2 }()) {
		t.Fatalf("no-p95 summary = %+v, want %+v", noP95, sum)
	}
	// Summary (open-ended) includes the old row too: 11 values -> rank ceil(10.45) = 11 -> 99999.
	all, err := s.SummaryWindow(ctx, now.Add(-48*time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if all.TotalRequests != 11 || all.P95LatencyMS != 99999 {
		t.Fatalf("summary all = %+v, want 11 rows p95 99999", all)
	}
	n, err := s.Count(ctx, now.Add(-24*time.Hour), now)
	if err != nil || n != 10 {
		t.Fatalf("count = %d, %v, want 10", n, err)
	}
	if _, err := s.SummaryWindow(ctx, now, now.Add(-time.Hour)); !errors.Is(err, ErrValidation) {
		t.Fatalf("from after to: %v, want ErrValidation", err)
	}
	if _, err := s.Count(ctx, now, now.Add(-time.Hour)); !errors.Is(err, ErrValidation) {
		t.Fatalf("count from after to: %v, want ErrValidation", err)
	}
}

// E1: a zero window (both bounds zero) is open-ended, so SummaryWindow must
// aggregate the whole table instead of building an invalid WHERE clause.
func TestSummaryWindowZeroWindow(t *testing.T) {
	s := newStore(t, nil)
	defer s.Close()
	for i, id := range []string{"req_Z1", "req_Z2"} {
		e := s.event(id, 200, "")
		e.StartedAt = time.Now().UTC().Add(-time.Duration(i) * time.Minute)
		e.LatencyMS = 100 * (i + 1)
		if err := s.Submit(e); err != nil {
			t.Fatal(err)
		}
	}
	s.Flush()

	ctx := context.Background()
	sum, err := s.SummaryWindow(ctx, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("zero window summary: %v", err)
	}
	if sum.TotalRequests != 2 || sum.SuccessRequests != 2 {
		t.Fatalf("zero window summary = %+v, want 2/2", sum)
	}
	if sum.P95LatencyMS != 200 {
		t.Fatalf("zero window p95 = %d, want 200", sum.P95LatencyMS)
	}
}
