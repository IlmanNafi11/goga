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
	model = strings.TrimSpace(model)
	if model == "" {
		return ProbeResult{}, fmt.Errorf("%w: model is required", ErrValidation)
	}
	if len([]rune(model)) > modelNameMax {
		return ProbeResult{}, fmt.Errorf("%w: model must be at most %d characters", ErrValidation, modelNameMax)
	}
	if err := s.providerExists(ctx, providerID); err != nil {
		return ProbeResult{}, err
	}
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM provider_models WHERE provider_id = ? AND model = ? COLLATE NOCASE`,
		providerID, model).Scan(&n); err != nil {
		return ProbeResult{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n == 0 {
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
	live, err := s.probeLiveConnections(ctx)
	if err != nil {
		return ProbeResult{}, err
	}
	picked := s.pickWeighted(conns, live)
	return s.probeOnce(ctx, model, picked), nil
}

// probeLiveConnections returns every enabled connection of every enabled
// provider (id and weight only), for weight-state pruning.
func (s *Store) probeLiveConnections(ctx context.Context) ([]Connection, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.provider_id, c.weight
		FROM connections c JOIN providers p ON p.id = c.provider_id
		WHERE p.enabled = 1 AND c.enabled = 1
		ORDER BY c.id`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		var c Connection
		if err := rows.Scan(&c.ID, &c.ProviderID, &c.Weight); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// probeConnections reads the enabled connections of an enabled provider.
// A disabled provider has no enabled connections for probing either.
func (s *Store) probeConnections(ctx context.Context, providerID int64) ([]Connection, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.provider_id, p.base_url, c.secret_enc, c.enabled, c.weight
		FROM connections c JOIN providers p ON p.id = c.provider_id
		WHERE p.id = ? AND p.enabled = 1 AND c.enabled = 1
		ORDER BY c.id`, providerID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		var c Connection
		var sealed []byte
		var enabled int
		if err := rows.Scan(&c.ID, &c.ProviderID, &c.BaseURL, &sealed, &enabled, &c.Weight); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		plain, err := s.aead.open(sealed, aad(c.ID, c.ProviderID))
		if err != nil {
			return nil, err
		}
		c.Secret = string(plain)
		c.Enabled = enabled == 1
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// pickWeighted chooses one connection proportionally to weight using the
// same smooth weighted round-robin idea as the proxy's failover.order, with
// its own state so the probe never touches the proxy's selection state.
// Weight <= 0 counts as 1.
func (s *Store) pickWeighted(conns []Connection, live []Connection) Connection {
	if len(conns) == 1 {
		return conns[0]
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.probeWeights == nil {
		s.probeWeights = make(map[int64]int)
	}
	if len(s.probeWeights) > 0 {
		livemap := make(map[int64]struct{}, len(live))
		for _, c := range live {
			livemap[c.ID] = struct{}{}
		}
		for id := range s.probeWeights {
			if _, ok := livemap[id]; !ok {
				delete(s.probeWeights, id)
			}
		}
	}
	bestIdx, best := 0, 0
	total := 0
	for i, c := range conns {
		w := c.Weight
		if w <= 0 {
			w = 1
		}
		s.probeWeights[c.ID] += w
		total += w
		if i == 0 || s.probeWeights[c.ID] > best {
			bestIdx, best = i, s.probeWeights[c.ID]
		}
	}
	s.probeWeights[conns[bestIdx].ID] -= total
	return conns[bestIdx]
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

	code := "provider_unavailable"
	message := fmt.Sprintf("Upstream returned %d.", resp.StatusCode)
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		code = "invalid_api_key"
		message = "API key rejected."
	case http.StatusNotFound:
		code = "not_found"
		message = "Model not found at this provider."
	case http.StatusTooManyRequests:
		code = "rate_limited"
		message = "Rate limited by provider."
	}
	return ProbeResult{
		OK: false, Model: model, TTFTMS: 0, LatencyMS: latency,
		HTTPStatus: resp.StatusCode, ErrorCode: code, Message: message,
	}
}
