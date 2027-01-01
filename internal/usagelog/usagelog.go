// Package usagelog is the Usage Log boundary: it owns request_log, writes it
// asynchronously in batches (WAL), purges it on the 1-day retention, and
// serves the console's read queries. Source of truth:
// docs/architecture/contracts.md (O4, O8) + ADR-5. Imports platform only;
// never fiber, never another core boundary.
package usagelog

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"goga/internal/platform"
)

var (
	ErrStoreUnavailable = errors.New("usagelog: store unavailable")
	ErrValidation       = errors.New("usagelog: validation failed")
)

// LogEvent is O4's input: one completed client request. It never carries
// chat content, api keys or connection secrets.
type LogEvent struct {
	RequestID        string
	UserID           int64
	APIKeyID         int64
	ProviderID       int64 // 0 = NULL: rejected before a provider was chosen
	ConnectionID     int64 // 0 = NULL
	Endpoint         string
	Model            string
	Status           int // HTTP status to the client
	ErrorCode        string
	Attempts         int
	PromptTokens     int    // -1 = NULL: provider did not report usage
	CompletionTokens int    // -1 = NULL
	LatencyMS        int    // 0 only for a mid-stream SSE error
	UserAgent        string // "" = NULL
	StartedAt        time.Time
	// RoutingRuleID is the routing rule that carried this request (0 = NULL:
	// no rule matched). ResolvedModel is the concrete provider model that
	// answered ("" = NULL: no hop answered). Additive fields, ADR-9.
	RoutingRuleID int64
	ResolvedModel string
	// ClientIP is the peer socket IP (never X-Forwarded-For; "" = NULL).
	// TTFTMS is ms from request start to the provider's first byte (-1 = NULL:
	// no upstream answered or failed before the first byte). Additive, ADR-11.
	ClientIP string
	TTFTMS   int
}

// LogRow is an O8 read row.
type LogRow struct {
	RequestID        string    `json:"request_id"`
	UserID           int64     `json:"user_id"`
	APIKeyID         int64     `json:"api_key_id"`
	ProviderID       *int64    `json:"provider_id"`
	ConnectionID     *int64    `json:"connection_id"`
	Endpoint         string    `json:"endpoint"`
	Model            string    `json:"model"`
	Status           int       `json:"status"`
	ErrorCode        string    `json:"error_code"`
	Attempts         int       `json:"attempts"`
	PromptTokens     *int      `json:"prompt_tokens"`
	CompletionTokens *int      `json:"completion_tokens"`
	LatencyMS        int       `json:"latency_ms"`
	UserAgent        *string   `json:"user_agent"`
	StartedAt        time.Time `json:"started_at"`
	RoutingRuleID    *int64    `json:"routing_rule_id"`
	ResolvedModel    *string   `json:"resolved_model"`
	ClientIP         *string   `json:"client_ip"`
	TTFTMS           *int      `json:"ttft_ms"`
	// Display names resolved at read time by the console (ADR-11); Usage Log
	// itself leaves them empty. "" means the referenced row no longer exists.
	ProviderName   string `json:"provider_name"`
	VirtualKeyName string `json:"virtual_key_name"`
	RuleIdentifier string `json:"rule_identifier"`
}

// QueryFilter is O8's input.
type QueryFilter struct {
	UserID int64
	Model  string
	Status int
	// StatusGroup filters by class when Status is 0: "success" = status 200
	// with empty error_code; "error" = everything else (non-200 or a 200
	// mid-stream error). Empty = no class filter.
	StatusGroup string
	ErrorCode   string
	From, To    time.Time
	Cursor      string
	Limit       int
}

// Page is O8's output.
type Page struct {
	Rows       []LogRow `json:"rows"`
	NextCursor *string  `json:"next_cursor"`
}

// Summary is the Dashboard's 24-hour aggregate over request_log.
// SuccessRequests counts rows with status 200 and an empty error_code (a 200
// mid-stream SSE error carries an error_code and is a failure).
type Summary struct {
	TotalRequests    int64 `json:"total_requests"`
	SuccessRequests  int64 `json:"success_requests"`
	AvgLatencyMS     int64 `json:"avg_latency_ms"`
	TotalTokens      int64 `json:"total_tokens"`
	P95LatencyMS     int64 `json:"p95_latency_ms"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
}

// Config tunes the writer. Zero values take the documented defaults
// (flush 250 ms / 256 rows, queue 1024, retention 24 h).
type Config struct {
	FlushInterval time.Duration
	BatchSize     int
	QueueSize     int
	Retention     time.Duration
	PurgeInterval time.Duration
}

// Defaults from contracts.md O4 / ADR-5.
const (
	DefaultFlushInterval = 250 * time.Millisecond
	DefaultBatchSize     = 256
	DefaultQueueSize     = 1024
	DefaultRetention     = 24 * time.Hour
	DefaultPurgeInterval = time.Minute
	purgeBatchLimit      = 500
)

// Store is the Usage Log service.
type Store struct {
	db      *platform.DB
	cfg     Config
	queue   chan LogEvent
	nudge   chan struct{} // wake the writer when a full batch is queued
	done    chan struct{}
	closed  sync.Once
	wg      sync.WaitGroup
	dropped atomic.Int64 // events lost because the queue was full
}

// New builds the Usage Log and starts its flush and purge workers.
// Call Close to stop them.
func New(db *platform.DB, cfg Config) *Store {
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = DefaultFlushInterval
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = DefaultQueueSize
	}
	if cfg.Retention <= 0 {
		cfg.Retention = DefaultRetention
	}
	if cfg.PurgeInterval <= 0 {
		cfg.PurgeInterval = DefaultPurgeInterval
	}
	s := &Store{db: db, cfg: cfg, queue: make(chan LogEvent, cfg.QueueSize), nudge: make(chan struct{}, 1), done: make(chan struct{})}
	s.wg.Add(2)
	go s.writeLoop()
	go s.purgeLoop()
	return s
}

// Close flushes what is queued, stops the workers and waits for them.
func (s *Store) Close() {
	s.closed.Do(func() { close(s.done) })
	s.wg.Wait()
}

// logDrops records how many events were dropped since the last flush; called
// from the writer so a full queue is visible in the service log. The dropped
// counter is the observable: events lost because the queue was full.
func (s *Store) logDrops() {
	if n := s.dropped.Swap(0); n > 0 {
		slog.Warn("usagelog: queue full, events dropped", "dropped", n)
	}
}

// Submit is O4: enqueue, never blocking the request path. A full queue drops
// the event and counts it (the writer logs the count on each flush tick): the
// log is rank 2 and must never put a SQLite insert on the request path. Only
// an invalid event is an error.
func (s *Store) Submit(e LogEvent) error {
	if e.RequestID == "" {
		return fmt.Errorf("%w: request_id is required", ErrValidation)
	}
	select {
	case s.queue <- e:
		// A full batch should not wait for the 250 ms tick.
		if len(s.queue) >= s.cfg.BatchSize {
			select {
			case s.nudge <- struct{}{}:
			default:
			}
		}
	default:
		s.dropped.Add(1)
	}
	return nil
}

// Flush persists everything queued so far (used by tests and graceful shutdown).
func (s *Store) Flush() {
	for {
		batch := s.takeBatch(s.cfg.BatchSize)
		if len(batch) == 0 {
			releaseBatch(batch)
			return
		}
		if err := s.insertBatch(context.Background(), batch); err != nil {
			slog.Warn("usagelog: batch insert failed, events lost", "rows", len(batch), "err", err)
		}
		releaseBatch(batch)
	}
}

func (s *Store) writeLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.cfg.FlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			s.Flush()
			return
		case <-s.nudge:
			s.Flush()
		case <-ticker.C:
			s.Flush()
			s.logDrops()
		}
	}
}

func (s *Store) purgeLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.cfg.PurgeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			if n, err := s.PurgeOnce(context.Background()); err != nil {
				slog.Warn("usagelog: purge failed", "removed", n, "err", err)
			}
		}
	}
}

// takeBatch drains up to max events already in the queue (non-blocking).
// batchPool reuses the flush buffer: a batch is otherwise allocated on every
// flush (#22: 232 KB per 256-row batch).
var batchPool = sync.Pool{New: func() any {
	b := make([]LogEvent, 0, DefaultBatchSize)
	return &b
}}

// takeBatch drains up to max events already in the queue (non-blocking). The
// caller owns the returned slice until releaseBatch.
func (s *Store) takeBatch(max int) []LogEvent {
	batch := *batchPool.Get().(*[]LogEvent)
	batch = batch[:0]
	if cap(batch) < max {
		batch = make([]LogEvent, 0, max)
	}
	for len(batch) < max {
		select {
		case e := <-s.queue:
			batch = append(batch, e)
		default:
			return batch
		}
	}
	return batch
}

// releaseBatch returns a drained batch to the pool, clearing the events so no
// request data stays reachable through the buffer.
func releaseBatch(batch []LogEvent) {
	clear(batch)
	batch = batch[:0]
	batchPool.Put(&batch)
}

// insertBatch writes events in one transaction. INSERT OR IGNORE makes it
// idempotent per request_id (the primary key).
func (s *Store) insertBatch(ctx context.Context, batch []LogEvent) error {
	if len(batch) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO request_log
			(request_id, user_id, api_key_id, provider_id, connection_id, endpoint, model,
			 status, error_code, attempts, prompt_tokens, completion_tokens, latency_ms, user_agent, started_at,
			 routing_rule_id, resolved_model, client_ip, ttft_ms)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range batch {
		attempts := e.Attempts
		if attempts < 1 {
			attempts = 1
		}
		if attempts > 3 {
			attempts = 3
		}
		if _, err := stmt.ExecContext(ctx,
			e.RequestID, e.UserID, e.APIKeyID, nullID(e.ProviderID), nullID(e.ConnectionID),
			e.Endpoint, e.Model, e.Status, e.ErrorCode, attempts,
			nullInt(e.PromptTokens), nullInt(e.CompletionTokens), max(e.LatencyMS, 0),
			nullStr(e.UserAgent), platform.FormatTS(e.StartedAt),
			nullID(e.RoutingRuleID), nullStr(e.ResolvedModel), nullStr(e.ClientIP), nullInt(e.TTFTMS),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func nullID(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullInt(v int) any {
	if v < 0 {
		return nil
	}
	return v
}

func nullStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// PurgeOnce deletes rows older than the retention, in batches of 500, and
// returns how many rows it removed. It never deletes a row younger than the
// window (cutoff computed from one clock read).
func (s *Store) PurgeOnce(ctx context.Context) (int64, error) {
	cutoff := platform.FormatTS(time.Now().Add(-s.cfg.Retention))
	var total int64
	for {
		res, err := s.db.ExecContext(ctx, `
			DELETE FROM request_log WHERE request_id IN
				(SELECT request_id FROM request_log WHERE started_at < ? LIMIT ?)`, cutoff, purgeBatchLimit)
		if err != nil {
			return total, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		total += n
		if n < purgeBatchLimit {
			return total, nil
		}
	}
}

// Query is O8: filtered, newest-first, keyset pagination by
// (started_at, request_id) encoded in an opaque cursor.
func (s *Store) Query(ctx context.Context, f QueryFilter) (Page, error) {
	if f.Limit == 0 {
		f.Limit = 50
	}
	if f.Limit < 1 || f.Limit > 200 {
		return Page{}, fmt.Errorf("%w: limit must be 1-200", ErrValidation)
	}
	if _, _, err := windowWhere(f.From, f.To, true); err != nil {
		return Page{}, err
	}

	var where []string
	var args []any
	if f.UserID != 0 {
		where = append(where, "user_id = ?")
		args = append(args, f.UserID)
	}
	if f.Model != "" {
		where = append(where, "model = ?")
		args = append(args, f.Model)
	}
	if f.Status != 0 {
		where = append(where, "status = ?")
		args = append(args, f.Status)
	} else {
		switch f.StatusGroup {
		case "":
		case "success":
			where = append(where, "status = 200 AND error_code = ''")
		case "error":
			where = append(where, "(status <> 200 OR error_code <> '')")
		default:
			return Page{}, fmt.Errorf("%w: status_group must be success or error", ErrValidation)
		}
	}
	if f.ErrorCode != "" {
		where = append(where, "error_code = ?")
		args = append(args, f.ErrorCode)
	}
	if w, wargs, err := windowWhere(f.From, f.To, true); err == nil && w != "" {
		where = append(where, w)
		args = append(args, wargs...)
	}
	if f.Cursor != "" {
		ts, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return Page{}, fmt.Errorf("%w: bad cursor", ErrValidation)
		}
		where = append(where, "(started_at < ? OR (started_at = ? AND request_id < ?))")
		args = append(args, ts, ts, id)
	}
	q := `SELECT request_id, user_id, api_key_id, provider_id, connection_id, endpoint, model,
	             status, error_code, attempts, prompt_tokens, completion_tokens, latency_ms, user_agent, started_at,
	             routing_rule_id, resolved_model, client_ip, ttft_ms
	      FROM request_log`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY started_at DESC, request_id DESC LIMIT ?"
	args = append(args, f.Limit+1) // one extra row tells us there is a next page

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return Page{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	var out []LogRow
	for rows.Next() {
		var r LogRow
		var providerID, connectionID, prompt, completion, routingRuleID *int64
		var ua, resolvedModel, clientIP *string
		var ttftMS *int64
		var started string
		if err := rows.Scan(&r.RequestID, &r.UserID, &r.APIKeyID, &providerID, &connectionID, &r.Endpoint, &r.Model,
			&r.Status, &r.ErrorCode, &r.Attempts, &prompt, &completion, &r.LatencyMS, &ua, &started,
			&routingRuleID, &resolvedModel, &clientIP, &ttftMS); err != nil {
			return Page{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		r.ProviderID, r.ConnectionID = providerID, connectionID
		r.RoutingRuleID, r.ResolvedModel = routingRuleID, resolvedModel
		r.ClientIP = clientIP
		if ttftMS != nil {
			v := int(*ttftMS)
			r.TTFTMS = &v
		}
		if prompt != nil {
			v := int(*prompt)
			r.PromptTokens = &v
		}
		if completion != nil {
			v := int(*completion)
			r.CompletionTokens = &v
		}
		r.UserAgent = ua
		r.StartedAt, _ = platform.ParseTS(started)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	page := Page{Rows: out}
	if len(out) > f.Limit {
		page.Rows = out[:f.Limit]
		last := page.Rows[len(page.Rows)-1]
		cur := encodeCursor(last.StartedAt, last.RequestID)
		page.NextCursor = &cur
	}
	if page.Rows == nil {
		page.Rows = []LogRow{}
	}
	return page, nil
}

// Summary aggregates the request log rows with started_at >= from: total
// requests, successful requests, average latency (over all in-window rows,
// 0 when none), total tokens (NULL tokens count as 0), p95 latency
// (nearest-rank) and the prompt/completion token split (ADR-11).
// SummaryWindow is Summary over the half-open window [from, to): started_at
// >= from and, when to is non-zero, started_at < to. A zero bound is open.
func (s *Store) SummaryWindow(ctx context.Context, from, to time.Time) (Summary, error) {
	return s.SummaryWindowWithP95(ctx, from, to, true)
}

// windowWhere builds the shared started_at predicate for a half-open or
// closed window: started_at >= from and started_at < to (or <= to when
// toInclusive). Zero bounds are open. It validates from <= to, returning
// ErrValidation ("from is after to") like every caller before R12-10.
func windowWhere(from, to time.Time, toInclusive bool) (string, []any, error) {
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return "", nil, fmt.Errorf("%w: from is after to", ErrValidation)
	}
	where := ""
	var args []any
	if !from.IsZero() {
		where += "started_at >= ?"
		args = append(args, platform.FormatTS(from))
	}
	if !to.IsZero() {
		if where != "" {
			where += " AND "
		}
		if toInclusive {
			where += "started_at <= ?"
		} else {
			where += "started_at < ?"
		}
		args = append(args, platform.FormatTS(to))
	}
	return where, args, nil
}

// summaryAggregateSQL is the SummaryWindow aggregate. Every column it reads
// is in idx_rl_cover (plan v15 H9), so the window is counted from the index
// without a table lookup per row.
const summaryAggregateSQL = `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN status = 200 AND error_code = '' THEN 1 ELSE 0 END), 0),
		       AVG(latency_ms),
		       COALESCE(SUM(COALESCE(prompt_tokens, 0) + COALESCE(completion_tokens, 0)), 0),
		       COALESCE(SUM(COALESCE(prompt_tokens, 0)), 0),
		       COALESCE(SUM(COALESCE(completion_tokens, 0)), 0)
		FROM request_log`

// DashboardWindow is O12's dashboard read: the aggregate over [from, to) and
// the aggregate over the equally long window before it, in one query. The
// dashboard needs both for its comparison line; two SummaryWindow calls cost
// two aggregate scans plus the p95 scan, and a conditional SUM(CASE …) returns
// both aggregates from one pass (plan v16 K13).
type DashboardWindow struct {
	Current  Summary
	Previous Summary
}

// dashboardAggregateSQL reads both windows in one pass over the covering
// index: every column it touches is in idx_rl_cover (plan v15 H9).
const dashboardAggregateSQL = `
		SELECT
		       COALESCE(SUM(CASE WHEN started_at >= ? THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN started_at >= ? AND status = 200 AND error_code = '' THEN 1 ELSE 0 END), 0),
		       AVG(CASE WHEN started_at >= ? THEN latency_ms END),
		       COALESCE(SUM(CASE WHEN started_at >= ? THEN COALESCE(prompt_tokens, 0) + COALESCE(completion_tokens, 0) ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN started_at >= ? THEN COALESCE(prompt_tokens, 0) ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN started_at >= ? THEN COALESCE(completion_tokens, 0) ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN started_at < ? THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN started_at < ? AND status = 200 AND error_code = '' THEN 1 ELSE 0 END), 0),
		       AVG(CASE WHEN started_at < ? THEN latency_ms END),
		       COALESCE(SUM(CASE WHEN started_at < ? THEN COALESCE(prompt_tokens, 0) + COALESCE(completion_tokens, 0) ELSE 0 END), 0)
		FROM request_log
		WHERE started_at >= ? AND started_at < ?`

// DashboardSummary returns the aggregate for [from, to) and for the window
// [from-window, from) in one query, plus the current window's p95 (nearest
// rank) in a second. The previous window's p95 is not computed: O12's
// comparison line only reads its aggregates.
func (s *Store) DashboardSummary(ctx context.Context, from, to time.Time) (DashboardWindow, error) {
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return DashboardWindow{}, fmt.Errorf("%w: from is after to", ErrValidation)
	}
	if from.IsZero() || to.IsZero() {
		return DashboardWindow{}, fmt.Errorf("%w: dashboard needs both bounds", ErrValidation)
	}
	prevFrom := from.Add(-(to.Sub(from)))
	fromArg, toArg, prevArg := platform.FormatTS(from), platform.FormatTS(to), platform.FormatTS(prevFrom)

	var out DashboardWindow
	var curAvg, prevAvg *float64
	err := s.db.QueryRowContext(ctx, dashboardAggregateSQL,
		fromArg, fromArg, fromArg, fromArg, fromArg, fromArg,
		fromArg, fromArg, fromArg, fromArg,
		prevArg, toArg,
	).Scan(
		&out.Current.TotalRequests, &out.Current.SuccessRequests, &curAvg,
		&out.Current.TotalTokens, &out.Current.PromptTokens, &out.Current.CompletionTokens,
		&out.Previous.TotalRequests, &out.Previous.SuccessRequests, &prevAvg,
		&out.Previous.TotalTokens,
	)
	if err != nil {
		return DashboardWindow{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if curAvg != nil {
		out.Current.AvgLatencyMS = int64(*curAvg + 0.5)
	}
	if prevAvg != nil {
		out.Previous.AvgLatencyMS = int64(*prevAvg + 0.5)
	}
	if out.Current.TotalRequests > 0 {
		p95, err := s.p95Latency(ctx, from, to, out.Current.TotalRequests)
		if err != nil {
			return DashboardWindow{}, err
		}
		out.Current.P95LatencyMS = p95
	}
	return out, nil
}

// p95Latency is the nearest-rank p95 over [from, to): index ceil(0.95*n)-1 in
// latency_ms order. INDEXED BY pins the read to the (latency_ms, started_at)
// index: without ANALYZE, SQLite prefers idx_rl_started and sorts the whole
// window (2.5 s at 1M rows vs 67 ms in index order). The index is created by
// schema v8 and by migrateV7toV8 (#21).
func (s *Store) p95Latency(ctx context.Context, from, to time.Time, total int64) (int64, error) {
	where, args, err := windowWhere(from, to, false)
	if err != nil {
		return 0, err
	}
	if where == "" {
		where = "1=1"
	}
	rank := (95*total + 99) / 100 // 1-based rank
	if rank < 1 {
		rank = 1
	}
	var p95 int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT latency_ms FROM request_log INDEXED BY idx_rl_latency_started WHERE `+where+`
		ORDER BY latency_ms ASC LIMIT 1 OFFSET ?`, append(args, rank-1)...).
		Scan(&p95); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return p95, nil
}

// SummaryWindowWithP95 is SummaryWindow with the p95 latency scan optional;
// callers that only need aggregates (e.g. the previous-window comparison)
// pass false to skip the extra query and leave P95LatencyMS at 0.
func (s *Store) SummaryWindowWithP95(ctx context.Context, from, to time.Time, withP95 bool) (Summary, error) {
	where, args, err := windowWhere(from, to, false)
	if err != nil {
		return Summary{}, err
	}
	if where == "" {
		where = "1=1"
	}
	var out Summary
	var avg *float64
	err = s.db.QueryRowContext(ctx, summaryAggregateSQL+` WHERE `+where, args...).
		Scan(&out.TotalRequests, &out.SuccessRequests, &avg, &out.TotalTokens, &out.PromptTokens, &out.CompletionTokens)
	if err != nil {
		return Summary{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if avg != nil {
		out.AvgLatencyMS = int64(*avg + 0.5)
	}
	if withP95 && out.TotalRequests > 0 {
		p95, err := s.p95Latency(ctx, from, to, out.TotalRequests)
		if err != nil {
			return Summary{}, err
		}
		out.P95LatencyMS = p95
	}
	return out, nil
}

// Count is O32: the number of request_log rows in the half-open window
// [from, to). Zero bounds are open.
func (s *Store) Count(ctx context.Context, from, to time.Time) (int64, error) {
	where, args, err := windowWhere(from, to, false)
	if err != nil {
		return 0, err
	}
	if where == "" {
		where = "1=1"
	}
	var n int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM request_log WHERE `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return n, nil
}

func encodeCursor(ts time.Time, id string) string {
	raw := platform.FormatTS(ts) + "|" + id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(c string) (string, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return "", "", err
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	if !ok || ts == "" || id == "" {
		return "", "", errors.New("malformed cursor")
	}
	if _, err := platform.ParseTS(ts); err != nil {
		return "", "", err
	}
	return ts, id, nil
}
