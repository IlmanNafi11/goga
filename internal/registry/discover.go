package registry

// DiscoverModels (O34, ADR-12): full synchronisation of one provider's
// provider_models from its OpenAI-compatible /models endpoint.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"goga/internal/platform"
)

const (
	discoverTimeout = 10 * time.Second
	discoverMaxBody = 2 << 20
	discoverMaxIDs  = 1000
)

// ModelDiscovery is O34's output. Operational failures are reported in this
// body (HTTP 200 from the console), never as a new envelope code.
type ModelDiscovery struct {
	OK         bool   `json:"ok"`
	ProviderID int64  `json:"provider_id"`
	Fetched    int    `json:"fetched"`
	Added      int    `json:"added"`
	Removed    int    `json:"removed"`
	Existing   int    `json:"existing"`
	Skipped    int    `json:"skipped"`
	Total      int    `json:"total"`
	ErrorCode  string `json:"error_code"`
	Message    string `json:"message"`
}

func discoveryFailure(providerID int64, total int, code, message string) ModelDiscovery {
	return ModelDiscovery{
		OK: false, ProviderID: providerID, Total: total,
		ErrorCode: code, Message: message,
	}
}

func classifyDiscoveryStatus(status int) (string, string) {
	switch status {
	case http.StatusUnauthorized:
		return "invalid_api_key", "API key rejected."
	case http.StatusNotFound:
		return "not_found", "Model list not found at this provider."
	case http.StatusTooManyRequests:
		return "rate_limited", "Rate limited by provider."
	default:
		return "provider_unavailable", fmt.Sprintf("Upstream returned %d.", status)
	}
}

func modelTotal(ctx context.Context, s *Store, providerID int64) (int, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM provider_models WHERE provider_id = ?`, providerID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return int(n), nil
}

// DiscoverModels fetches one provider's /models through one enabled connection
// and fully synchronises provider_models in one transaction. Rows present on
// both sides are untouched, so manual context/costs survive. It never writes
// request_log and never changes proxy cooldown state.
func (s *Store) DiscoverModels(ctx context.Context, providerID int64) (ModelDiscovery, error) {
	if err := s.providerExists(ctx, providerID); err != nil {
		return ModelDiscovery{}, err
	}
	total, err := modelTotal(ctx, s, providerID)
	if err != nil {
		return ModelDiscovery{}, err
	}

	conns, err := s.probeConnections(ctx, providerID)
	if err != nil {
		return ModelDiscovery{}, err
	}
	if len(conns) == 0 {
		return discoveryFailure(providerID, total, "no_provider_configured", "No enabled connection on this provider."), nil
	}
	live, err := s.probeLiveConnections(ctx)
	if err != nil {
		return ModelDiscovery{}, err
	}
	picked := s.pickWeighted(conns, live)

	pctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()
	url := strings.TrimRight(picked.BaseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, url, nil)
	if err != nil {
		return discoveryFailure(providerID, total, "provider_unavailable", "Model list request could not be built."), nil
	}
	req.Header.Set("Authorization", "Bearer "+picked.Secret)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "goga-discovery/1.0")

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(pctx.Err(), context.DeadlineExceeded) {
			return discoveryFailure(providerID, total, "provider_unavailable", "No response within 10s."), nil
		}
		return discoveryFailure(providerID, total, "provider_unavailable", "Could not connect to the provider."), nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		code, message := classifyDiscoveryStatus(resp.StatusCode)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		return discoveryFailure(providerID, total, code, message), nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, discoverMaxBody+1))
	if err != nil || len(body) > discoverMaxBody {
		return discoveryFailure(providerID, total, "provider_unavailable", "Provider model list was too large or unreadable."), nil
	}
	var wire struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return discoveryFailure(providerID, total, "provider_unavailable", "Provider returned an invalid model list."), nil
	}

	seen := make(map[string]struct{}, len(wire.Data))
	ids := make([]string, 0, len(wire.Data))
	skipped := 0
	for _, item := range wire.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || len([]rune(id)) > modelNameMax {
			skipped++
			continue
		}
		key := strings.ToLower(id)
		if _, dup := seen[key]; dup {
			continue
		}
		if len(ids) >= discoverMaxIDs {
			skipped++
			continue
		}
		seen[key] = struct{}{}
		ids = append(ids, id)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ModelDiscovery{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer tx.Rollback()

	// One case-folded set of the provider's current rows (R12-8): keys are
	// lower-cased model names, values keep the stored casing for deletes.
	currentByFold := make(map[string]string)
	rows, err := tx.QueryContext(ctx, `SELECT model FROM provider_models WHERE provider_id = ?`, providerID)
	if err != nil {
		return ModelDiscovery{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			rows.Close()
			return ModelDiscovery{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		currentByFold[strings.ToLower(model)] = model
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ModelDiscovery{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	rows.Close()

	ts := platform.FormatTS(time.Now())
	// One multi-row INSERT for every fetched model not already present.
	var toAdd []string
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		fold := strings.ToLower(id)
		keep[fold] = true
		if _, ok := currentByFold[fold]; !ok {
			toAdd = append(toAdd, id)
		}
	}
	added := len(toAdd)
	if len(toAdd) > 0 {
		placeholders := make([]string, len(toAdd))
		args := make([]any, 0, 3*len(toAdd))
		for i, id := range toAdd {
			placeholders[i] = "(?,?,NULL,NULL,NULL,NULL,NULL,?,?)"
			args = append(args, providerID, id, ts, ts)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO provider_models
				(provider_id, model, context_tokens, input_cost_usd, output_cost_usd, cache_read_usd, cache_write_usd, created_at, updated_at)
			VALUES `+strings.Join(placeholders, ","), args...); err != nil {
			return ModelDiscovery{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}
	// One DELETE ... IN for every stored row whose folded name was not fetched.
	var toRemove []string
	for fold, stored := range currentByFold {
		if !keep[fold] {
			toRemove = append(toRemove, stored)
		}
	}
	removed := len(toRemove)
	if len(toRemove) > 0 {
		placeholders := make([]string, len(toRemove))
		args := make([]any, 0, len(toRemove)+1)
		args = append(args, providerID)
		for i, model := range toRemove {
			placeholders[i] = "?"
			args = append(args, model)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM provider_models WHERE provider_id = ? AND model IN (`+strings.Join(placeholders, ",")+`)`, args...); err != nil {
			return ModelDiscovery{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}
	newTotal := len(currentByFold) + added - removed
	if err := tx.Commit(); err != nil {
		return ModelDiscovery{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.Invalidate()
	return ModelDiscovery{
		OK: true, ProviderID: providerID, Fetched: len(ids), Added: added,
		Removed: removed, Existing: len(ids) - added, Skipped: skipped,
		Total: newTotal, ErrorCode: "", Message: "OK",
	}, nil
}
