package registry

// Provider models (ADR-8): manual model list per provider with a context
// window and four manual costs, stored as integer micro-USD per 1M tokens so
// money never touches a float. Owned by Provider Registry (O14-O17).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"time"

	"goga/internal/platform"
	"goga/pkg/paging"
)

// ErrModelNotFound is returned when a model id does not exist under the
// provider named in the request (O16/O17 -> 404 not_found).
var ErrModelNotFound = errors.New("registry: model not found")

// CostUSD is a USD-per-1M-token price as an integer number of micro-USD.
// It marshals as a JSON number with up to 6 decimal places (exact, no float).
type CostUSD int64

func (c CostUSD) MarshalJSON() ([]byte, error) {
	if c < 0 {
		return nil, fmt.Errorf("negative cost %d", int64(c))
	}
	whole, frac := int64(c)/1_000_000, int64(c)%1_000_000
	out := strconv.FormatInt(whole, 10)
	if frac != 0 {
		f := strings.TrimRight(strconv.FormatInt(frac+1_000_000, 10), "0")
		out += "." + f[1:]
	}
	return []byte(out), nil
}

// ModelView is the console-facing provider model (O14-O16 output).
type ModelView struct {
	ID             int64    `json:"id"`
	ProviderID     int64    `json:"provider_id"`
	Model          string   `json:"model"`
	ContextTokens  *int64   `json:"context_tokens"`
	InputCost      *CostUSD `json:"input_cost"`
	OutputCost     *CostUSD `json:"output_cost"`
	CacheReadCost  *CostUSD `json:"cache_read_cost"`
	CacheWriteCost *CostUSD `json:"cache_write_cost"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

// ModelsPage is O14's output.
type ModelsPage struct {
	Models   []ModelView `json:"models"`
	Total    int64       `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

// ModelInput is the write body of O15/O16. Costs are decimal USD strings
// ("2.5", "0", "0.000001"); nil means NULL ("-"), "" is invalid when provided.
type ModelInput struct {
	Model          string
	ContextTokens  *int64
	InputCost      *string
	OutputCost     *string
	CacheReadCost  *string
	CacheWriteCost *string
}

const (
	modelNameMax = 200
	// maxCostRawText bounds the decimal text accepted before scaling; it
	// allows values up to ~9e10 USD per 1M tokens, far past any real price.
	maxCostRawText = 16
)

// parseCost converts a decimal USD string (max 6 decimals) to micro-USD
// without float arithmetic. Negative, malformed or too-precise values are
// ErrValidation.
func parseCost(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("%w: cost is empty", ErrValidation)
	}
	if len(raw) > maxCostRawText {
		return 0, fmt.Errorf("%w: cost is too large", ErrValidation)
	}
	if strings.HasPrefix(raw, "+") {
		raw = raw[1:]
	}
	if strings.HasPrefix(raw, "-") {
		return 0, fmt.Errorf("%w: cost must be >= 0", ErrValidation)
	}
	whole, frac, hasDot := strings.Cut(raw, ".")
	if hasDot && strings.Contains(frac, ".") {
		return 0, fmt.Errorf("%w: cost is not a decimal number", ErrValidation)
	}
	if whole == "" && frac == "" {
		return 0, fmt.Errorf("%w: cost is not a decimal number", ErrValidation)
	}
	if whole == "" {
		whole = "0"
	}
	if strings.Trim(whole, "0123456789") != "" || strings.Trim(frac, "0123456789") != "" {
		return 0, fmt.Errorf("%w: cost is not a decimal number", ErrValidation)
	}
	if len(frac) > 6 {
		return 0, fmt.Errorf("%w: cost allows at most 6 decimal places", ErrValidation)
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: cost is out of range", ErrValidation)
	}
	f := int64(0)
	if frac != "" {
		f, err = strconv.ParseInt(frac+strings.Repeat("0", 6-len(frac)), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: cost is not a decimal number", ErrValidation)
		}
	}
	if w > (math.MaxInt64-f)/1_000_000 {
		return 0, fmt.Errorf("%w: cost is out of range", ErrValidation)
	}
	return w*1_000_000 + f, nil
}

// parseCostPtr maps nil to NULL and a non-nil string through parseCost.
func parseCostPtr(p *string) (*int64, error) {
	if p == nil {
		return nil, nil
	}
	v, err := parseCost(*p)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// normalizeModelName trims a model name and checks the shared bounds
// (non-empty, at most modelNameMax runes). Callers keep their own error
// mapping (prefix, role) around this helper.
func normalizeModelName(model string) (string, error) {
	name := strings.TrimSpace(model)
	if name == "" {
		return "", fmt.Errorf("model is required")
	}
	if len([]rune(name)) > modelNameMax {
		return "", fmt.Errorf("model must be at most %d characters", modelNameMax)
	}
	return name, nil
}

// modelRegistered reports whether model (case-insensitive) is registered
// under providerID. DB failures surface as ErrStoreUnavailable.
func (s *Store) modelRegistered(ctx context.Context, providerID int64, model string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM provider_models WHERE provider_id = ? AND model = ? COLLATE NOCASE`,
		providerID, model).Scan(&n); err != nil {
		return false, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return n > 0, nil
}

// validateModelInput normalises the model name and validates every field.
func validateModelInput(in ModelInput) (string, error) {
	name, err := normalizeModelName(in.Model)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if in.ContextTokens != nil && *in.ContextTokens <= 0 {
		return "", fmt.Errorf("%w: context_tokens must be > 0", ErrValidation)
	}
	return name, nil
}

func (s *Store) providerExists(ctx context.Context, providerID int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM providers WHERE id = ?`, providerID).Scan(&n); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// providerModelTotal reads the provider's model count and its existence in
// one statement: a missing provider row yields no row (ErrNotFound) instead
// of a separate existence check (plan v16 K8).
func (s *Store) providerModelTotal(ctx context.Context, providerID int64) (int64, error) {
	var total int64
	err := s.db.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM provider_models WHERE provider_id = p.id) FROM providers p WHERE p.id = ?`,
		providerID).Scan(&total)
	if errors.Is(err, platform.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return total, nil
}

const modelCols = `id, provider_id, model, context_tokens, input_cost_usd, output_cost_usd, cache_read_usd, cache_write_usd, created_at, updated_at`

func scanModel(sc interface{ Scan(...any) error }) (ModelView, error) {
	var m ModelView
	var ctxTok, inCost, outCost, cacheRead, cacheWrite *int64
	if err := sc.Scan(&m.ID, &m.ProviderID, &m.Model, &ctxTok, &inCost, &outCost, &cacheRead, &cacheWrite, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return ModelView{}, err
	}
	m.ContextTokens = ctxTok
	if inCost != nil {
		v := CostUSD(*inCost)
		m.InputCost = &v
	}
	if outCost != nil {
		v := CostUSD(*outCost)
		m.OutputCost = &v
	}
	if cacheRead != nil {
		v := CostUSD(*cacheRead)
		m.CacheReadCost = &v
	}
	if cacheWrite != nil {
		v := CostUSD(*cacheWrite)
		m.CacheWriteCost = &v
	}
	return m, nil
}

// ListModels is O14: paginated models of one provider, ORDER BY id.
func (s *Store) ListModels(ctx context.Context, providerID int64, page, pageSize int) (ModelsPage, error) {
	if _, _, err := paging.Normalize(page, pageSize, 100); err != nil {
		return ModelsPage{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	total, err := s.providerModelTotal(ctx, providerID)
	if err != nil {
		return ModelsPage{}, err
	}
	offset := paging.Offset(page, pageSize)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+modelCols+` FROM provider_models WHERE provider_id = ? ORDER BY id LIMIT ? OFFSET ?`,
		providerID, pageSize, offset)
	if err != nil {
		return ModelsPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	models := make([]ModelView, 0)
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return ModelsPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		models = append(models, m)
	}
	if err := rows.Err(); err != nil {
		return ModelsPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return ModelsPage{Models: models, Total: total, Page: page, PageSize: pageSize}, nil
}

// ListModelsBatch is O36's read: every model of the given providers in one
// query, ordered by provider_id then id. Unknown provider ids are silently
// skipped (the caller renders what exists), so a dialog listing models for
// every provider costs one request instead of one per provider (plan v16 K6).
func (s *Store) ListModelsBatch(ctx context.Context, providerIDs []int64) ([]ModelView, error) {
	out := make([]ModelView, 0)
	if len(providerIDs) == 0 {
		return out, nil
	}
	in, args := platform.InClause(providerIDs)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+modelCols+` FROM provider_models WHERE provider_id IN (`+in+`) ORDER BY provider_id, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return out, nil
}

// ModelRef is the minimal identity of a provider model row: what a virtual
// key grant (api_key_provider_models.provider_model_id) resolves through.
type ModelRef struct {
	ID         int64
	ProviderID int64
	Model      string
}

// FindModelID resolves one model name under a provider to provider_models.id
// (case-insensitive, like the table's NOCASE unique). Unknown provider ->
// ErrNotFound; unknown model -> ErrModelNotFound.
func (s *Store) FindModelID(ctx context.Context, providerID int64, model string) (int64, error) {
	var id *int64
	err := s.db.QueryRowContext(ctx, `
		SELECT m.id
		FROM providers p
		LEFT JOIN provider_models m ON m.provider_id = p.id AND m.model = ? COLLATE NOCASE
		WHERE p.id = ?`, model, providerID).Scan(&id)
	if errors.Is(err, platform.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if id == nil {
		return 0, ErrModelNotFound
	}
	return *id, nil
}

// ProviderModelRefsByID returns every registered provider model identity keyed
// by provider_models.id, for resolving virtual key model grants (ADR-10).
// Lookup is by id so grants are immune to model renames and treat a deleted
// model as dangling. The map is cached per registry generation (loaded once
// until Invalidate) and shared read-only, like Snapshot(): a reload builds a
// new map and swaps it, so callers must not mutate it (#32, plan v14 G8).
func (s *Store) ProviderModelRefsByID() (map[int64]ModelRef, error) {
	return s.refs.getErr(s.generationNow())
}

func (s *Store) loadModelRefs(ctx context.Context) (map[int64]ModelRef, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, provider_id, model FROM provider_models ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[int64]ModelRef)
	for rows.Next() {
		var r ModelRef
		if err := rows.Scan(&r.ID, &r.ProviderID, &r.Model); err != nil {
			return nil, err
		}
		byID[r.ID] = r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return byID, nil
}

// AddModel is O15.
func (s *Store) AddModel(ctx context.Context, providerID int64, in ModelInput) (ModelView, error) {
	name, err := validateModelInput(in)
	if err != nil {
		return ModelView{}, err
	}
	inCost, err := parseCostPtr(in.InputCost)
	if err != nil {
		return ModelView{}, err
	}
	outCost, err := parseCostPtr(in.OutputCost)
	if err != nil {
		return ModelView{}, err
	}
	cacheRead, err := parseCostPtr(in.CacheReadCost)
	if err != nil {
		return ModelView{}, err
	}
	cacheWrite, err := parseCostPtr(in.CacheWriteCost)
	if err != nil {
		return ModelView{}, err
	}
	ts := platform.FormatTS(time.Now())
	// The provider's existence rides on the insert itself: WHERE EXISTS makes
	// a missing provider insert nothing instead of costing a COUNT(*) first
	// (plan v16 K8).
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO provider_models
			(provider_id, model, context_tokens, input_cost_usd, output_cost_usd, cache_read_usd, cache_write_usd, created_at, updated_at)
		SELECT ?,?,?,?,?,?,?,?,?
		WHERE EXISTS (SELECT 1 FROM providers WHERE id = ?)`,
		providerID, name, in.ContextTokens, inCost, outCost, cacheRead, cacheWrite, ts, ts, providerID)
	if err != nil {
		if platform.IsUniqueViolation(err) {
			return ModelView{}, fmt.Errorf("%w: model already exists for this provider", ErrConflict)
		}
		return ModelView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ModelView{}, ErrNotFound
	}
	id, err := res.LastInsertId()
	if err != nil {
		return ModelView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.Invalidate()
	return s.getModel(ctx, providerID, id)
}

// UpdateModel is O16: full replace of model name and all manual values.
func (s *Store) UpdateModel(ctx context.Context, providerID, modelID int64, in ModelInput) (ModelView, error) {
	name, err := validateModelInput(in)
	if err != nil {
		return ModelView{}, err
	}
	inCost, err := parseCostPtr(in.InputCost)
	if err != nil {
		return ModelView{}, err
	}
	outCost, err := parseCostPtr(in.OutputCost)
	if err != nil {
		return ModelView{}, err
	}
	cacheRead, err := parseCostPtr(in.CacheReadCost)
	if err != nil {
		return ModelView{}, err
	}
	cacheWrite, err := parseCostPtr(in.CacheWriteCost)
	if err != nil {
		return ModelView{}, err
	}
	ts := platform.FormatTS(time.Now())
	res, err := s.db.ExecContext(ctx, `
		UPDATE provider_models
		SET model = ?, context_tokens = ?, input_cost_usd = ?, output_cost_usd = ?, cache_read_usd = ?, cache_write_usd = ?, updated_at = ?
		WHERE id = ? AND provider_id = ?`,
		name, in.ContextTokens, inCost, outCost, cacheRead, cacheWrite, ts, modelID, providerID)
	if err != nil {
		if platform.IsUniqueViolation(err) {
			return ModelView{}, fmt.Errorf("%w: model already exists for this provider", ErrConflict)
		}
		return ModelView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Nothing matched: tell an unknown provider (404 provider_not_found)
		// from an unknown model under it (404 not_found). Only the failing
		// path pays for the lookup.
		if err := s.providerExists(ctx, providerID); err != nil {
			return ModelView{}, err
		}
		return ModelView{}, ErrModelNotFound
	}
	s.Invalidate()
	return s.getModel(ctx, providerID, modelID)
}

// DeleteModel is O17.
func (s *Store) DeleteModel(ctx context.Context, providerID, modelID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM provider_models WHERE id = ? AND provider_id = ?`, modelID, providerID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if err := s.providerExists(ctx, providerID); err != nil {
			return err
		}
		return ErrModelNotFound
	}
	s.Invalidate()
	return nil
}

// getModel reads one model row by id under a provider.
func (s *Store) getModel(ctx context.Context, providerID, modelID int64) (ModelView, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+modelCols+` FROM provider_models WHERE id = ? AND provider_id = ?`, modelID, providerID)
	m, err := scanModel(row)
	if errors.Is(err, platform.ErrNoRows) {
		return ModelView{}, ErrModelNotFound
	}
	if err != nil {
		return ModelView{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return m, nil
}

// ErrInvalidBody is returned by DecodeModelInput when the body is not a JSON
// object at all (console answers 400 invalid_request).
var ErrInvalidBody = errors.New("registry: invalid request body")

// DecodeModelInput parses an O15/O16 JSON body into ModelInput. Costs are
// kept as raw JSON numbers so precision is never lost through a float; a
// string or boolean is rejected (contract: number | null).
func DecodeModelInput(body []byte) (ModelInput, error) {
	var raw struct {
		Model          *string         `json:"model"`
		ContextTokens  *int64          `json:"context_tokens"`
		InputCost      json.RawMessage `json:"input_cost"`
		OutputCost     json.RawMessage `json:"output_cost"`
		CacheReadCost  json.RawMessage `json:"cache_read_cost"`
		CacheWriteCost json.RawMessage `json:"cache_write_cost"`
	}
	trimmedBody := strings.TrimSpace(string(body))
	if trimmedBody == "" || trimmedBody[0] != '{' {
		return ModelInput{}, ErrInvalidBody
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ModelInput{}, ErrInvalidBody
	}
	in := ModelInput{ContextTokens: raw.ContextTokens}
	if raw.Model != nil {
		in.Model = *raw.Model
	}
	for _, f := range []struct {
		raw json.RawMessage
		dst **string
	}{
		{raw.InputCost, &in.InputCost},
		{raw.OutputCost, &in.OutputCost},
		{raw.CacheReadCost, &in.CacheReadCost},
		{raw.CacheWriteCost, &in.CacheWriteCost},
	} {
		t := strings.TrimSpace(string(f.raw))
		if t == "" || t == "null" {
			continue
		}
		if t[0] != '-' && (t[0] < '0' || t[0] > '9') {
			return ModelInput{}, fmt.Errorf("%w: cost must be a number or null", ErrValidation)
		}
		var num json.Number
		if err := json.Unmarshal(f.raw, &num); err != nil {
			return ModelInput{}, fmt.Errorf("%w: cost must be a number or null", ErrValidation)
		}
		text := num.String()
		*f.dst = &text
	}
	return in, nil
}
