package registry

// Provider probe (O18, ADR-8): one operator-triggered, synchronous, minimal
// non-streaming chat completion to a provider through one enabled connection,
// measuring TTFT and total latency. It never writes request_log and never
// touches the proxy's cooldown state; there is no background prober (ADR-3).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"time"

	"goga/pkg/weighted"
)

// defaultProbeTimeout is the O18 server-side timeout for the provider call.
const defaultProbeTimeout = 30 * time.Second

// probeMaxBody caps how much of a provider response the probe reads; the
// probe only needs to know a completion arrived, not to keep it.
const probeMaxBody = 32 << 10

// ProbeResult is O18's output: always HTTP 200 from the console, with OK
// false and a closed-list ErrorCode for operational upstream failures.
type ProbeResult struct {
	OK         bool   `json:"ok"`
	Model      string `json:"model"`
	TTFTMS     int    `json:"ttft_ms"`
	LatencyMS  int    `json:"latency_ms"`
	HTTPStatus int    `json:"http_status"`
	ErrorCode  string `json:"error_code"`
	Message    string `json:"message"`
}

// ProbeModel is O18: verify the provider and model exist, pick one enabled
// connection by weight, send a minimal chat completion, and classify the
// result. Unknown provider -> ErrNotFound, unknown model -> ErrModelNotFound;
// every operational outcome is a ProbeResult with a nil error.
func (s *Store) ProbeModel(ctx context.Context, providerID int64, model string) (ProbeResult, error) {
	model, err := normalizeModelName(model)
	if err != nil {
		return ProbeResult{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	// One statement answers both "does the provider exist" and "is the model
	// registered under it", so a probe of an unknown provider costs one query
	// instead of two (plan v16 K8).
	var providerOK, modelOK bool
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM providers WHERE id = ?),
		       EXISTS (SELECT 1 FROM provider_models WHERE provider_id = ? AND model = ? COLLATE NOCASE)`,
		providerID, providerID, model).Scan(&providerOK, &modelOK); err != nil {
		return ProbeResult{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if !providerOK {
		return ProbeResult{}, ErrNotFound
	}
	if !modelOK {
		return ProbeResult{}, ErrModelNotFound
	}

	conns, err := s.probeConnections(ctx, providerID)
	if err != nil {
		return ProbeResult{}, err
	}
	if len(conns) == 0 {
		return ProbeResult{
			OK: false, Model: model, HTTPStatus: 0,
			ErrorCode: "no_provider_configured",
			Message:   "No enabled connection on this provider.",
		}, nil
	}
	picked := s.pickWeighted(conns, s.probeLiveConnections())
	return s.probeOnce(ctx, model, picked), nil
}

// probeLiveConnections returns every enabled connection of every enabled
// provider, for weight-state pruning. It is the cached snapshot (the proxy's
// own view of "live"), not a second query: one loader for all callers (#33).
func (s *Store) probeLiveConnections() []Connection {
	snap, _ := s.Snapshot()
	return snap
}

// probeConnections reads the enabled connections of an enabled provider.
// A disabled provider has no enabled connections for probing either.
func (s *Store) probeConnections(ctx context.Context, providerID int64) ([]Connection, error) {
	return s.loadConnections(ctx, &providerID)
}

// pickWeighted chooses one connection proportionally to weight using the
// shared smooth weighted round-robin helper, with its own state so the probe
// never touches the proxy's selection state. Weight <= 0 counts as 1.
func (s *Store) pickWeighted(conns []Connection, live []Connection) Connection {
	if len(conns) == 1 {
		return conns[0]
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.probeWeights == nil {
		s.probeWeights = make(map[int64]int)
	}
	livemap := make(map[int64]bool, len(live))
	for _, c := range live {
		livemap[c.ID] = true
	}
	ids := make([]int64, len(conns))
	weights := make([]int, len(conns))
	for i, c := range conns {
		ids[i], weights[i] = c.ID, c.Weight
	}
	idx := weighted.PickIndex(ids, weights, livemap, s.probeWeights, nil)
	if idx < 0 {
		return conns[0]
	}
	return conns[idx]
}

// probeOnce performs the single upstream attempt. Never retries.
func (s *Store) probeOnce(ctx context.Context, model string, c Connection) ProbeResult {
	timeout := s.probeTimeout
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	payload, err := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		"max_tokens": 1,
		"stream":     false,
	})
	if err != nil {
		return ProbeResult{OK: false, Model: model, ErrorCode: "provider_unavailable", Message: "Probe request could not be built."}
	}

	url := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(pctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return ProbeResult{OK: false, Model: model, ErrorCode: "provider_unavailable", Message: "Probe request could not be built."}
	}
	req.Header.Set("Authorization", "Bearer "+c.Secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "goga-probe/1.0")

	var firstByteAt time.Time
	trace := &httptrace.ClientTrace{
		GotFirstResponseByte: func() { firstByteAt = time.Now() },
	}
	req = req.WithContext(httptrace.WithClientTrace(pctx, trace))

	client := &http.Client{
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: timeout}).DialContext,
			ResponseHeaderTimeout: timeout,
			DisableKeepAlives:     true,
		},
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		elapsed := int(time.Since(start).Milliseconds())
		if errors.Is(err, context.DeadlineExceeded) || pctx.Err() == context.DeadlineExceeded {
			return ProbeResult{
				OK: false, Model: model, TTFTMS: 0, LatencyMS: elapsed,
				HTTPStatus: 0, ErrorCode: "provider_unavailable",
				Message: "No response within 30s.",
			}
		}
		return ProbeResult{
			OK: false, Model: model, TTFTMS: 0, LatencyMS: elapsed,
			HTTPStatus: 0, ErrorCode: "provider_unavailable",
			Message: "Could not connect to the provider.",
		}
	}
	defer resp.Body.Close()

	// Read the body fully so latency measures the complete response.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, probeMaxBody))
	latency := int(time.Since(start).Milliseconds())
	ttft := 0
	if !firstByteAt.IsZero() {
		ttft = int(firstByteAt.Sub(start).Milliseconds())
		if ttft > latency {
			ttft = latency
		}
	}

	if resp.StatusCode == http.StatusOK {
		return ProbeResult{
			OK: true, Model: model, TTFTMS: ttft, LatencyMS: latency,
			HTTPStatus: 200, ErrorCode: "", Message: "OK",
		}
	}

	code, message := classifyUpstreamStatus(resp.StatusCode, "Model not found at this provider.")
	return ProbeResult{
		OK: false, Model: model, TTFTMS: 0, LatencyMS: latency,
		HTTPStatus: resp.StatusCode, ErrorCode: code, Message: message,
	}
}

// classifyUpstreamStatus maps a non-200 upstream status to the closed error
// code list shared by probe (O18) and model discovery (O34). The 404 message
// differs per context on purpose, so the caller passes its own (plan v15 H6).
func classifyUpstreamStatus(status int, notFoundMessage string) (code, message string) {
	switch status {
	case http.StatusUnauthorized:
		return "invalid_api_key", "API key rejected."
	case http.StatusNotFound:
		return "not_found", notFoundMessage
	case http.StatusTooManyRequests:
		return "rate_limited", "Rate limited by provider."
	default:
		return "provider_unavailable", fmt.Sprintf("Upstream returned %d.", status)
	}
}
