// Package proxy is the Gateway Proxy boundary: it authenticates the Goga key,
// picks a provider connection, forwards the OpenAI-compatible request, fails
// over on upstream errors before the first byte, and submits one usage-log row
// per request. Source of truth: docs/architecture/contracts.md O1.
// It may import access, registry, usagelog, openaiapi and fiber; never platform.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/internal/registry"
	"goga/internal/usagelog"
	"goga/pkg/openaiapi"
)

// Endpoint is the only client path the proxy serves.
const Endpoint = "/v1/chat/completions"

// ModelsEndpoint is the O25 model listing path.
const ModelsEndpoint = "/v1/models"

// maxBodyBytes caps a client request body and one upstream response body.
const maxBodyBytes = 32 << 20

// errBodyTooLarge marks an upstream response past maxBodyBytes: the attempt
// fails over like any other upstream error and ends as 502 if none succeed.
var errBodyTooLarge = errors.New("upstream body exceeds maxBodyBytes")

// defaults from O1: provider connect/header timeout 10 s, stream idle 120 s.
const (
	defaultConnectTimeout = 10 * time.Second
	defaultIdleTimeout    = 120 * time.Second
)

// Timeouts configures the per-attempt bounds; a zero or negative duration
// keeps the contract default (connect/response-header 10 s, stream idle 120 s).
type Timeouts struct {
	Connect time.Duration
	Idle    time.Duration
}

// Proxy is the gateway handler with its selection state.
type Proxy struct {
	access   *access.Store
	registry *registry.Store
	log      *usagelog.Store

	client         *http.Client
	fo             *failover
	limiter        *rateLimiter
	connectTimeout time.Duration
	idleTimeout    time.Duration
}

// New wires the proxy over the three core boundaries. timeouts is optional and
// taken by value; omitting it or passing zero fields uses the contract
// defaults.
func New(a *access.Store, r *registry.Store, l *usagelog.Store, timeouts ...Timeouts) *Proxy {
	p := &Proxy{access: a, registry: r, log: l, fo: newFailover(0), limiter: newRateLimiter(),
		connectTimeout: defaultConnectTimeout, idleTimeout: defaultIdleTimeout}
	if len(timeouts) > 0 {
		if timeouts[0].Connect > 0 {
			p.connectTimeout = timeouts[0].Connect
		}
		if timeouts[0].Idle > 0 {
			p.idleTimeout = timeouts[0].Idle
		}
	}
	p.client = &http.Client{
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: p.connectTimeout}).DialContext,
			ResponseHeaderTimeout: p.connectTimeout,
			MaxIdleConnsPerHost:   64,
			IdleConnTimeout:       90 * time.Second,
		},
		// Non-stream responses are bounded by the header timeout; a stream is
		// bounded per read by the idle timeout instead, so no global Timeout.
	}
	return p
}

// requestState carries what the log needs about one client request.
type requestState struct {
	id            string
	principal     access.Principal
	model         string
	stream        bool
	started       time.Time
	attempts      int
	conn          *registry.Connection // last attempted connection, nil if none
	status        int
	errCode       string
	latencyMS     int
	prompt        int
	completion    int
	hasUsage      bool
	routingRuleID int64  // 0 = no routing rule matched (NULL)
	resolvedModel string // "" = no hop answered (NULL)
	clientIP      string // peer socket IP (c.IP(), never X-Forwarded-For); "" = unknown
	ttftMS        int    // ms to provider first byte; -1 = not measured (no answer / pre-first-byte failure)
	userAgent     string // client User-Agent; "" = NULL
	// latencyOverride pins LatencyMS to the sentinel 0 (mid-stream SSE error:
	// first byte was sent, so wall time is not the request latency).
	latencyOverride bool
	// virtual key policy (ADR-10): limits for token accounting after the
	// response completes, and whether scope restricts provider candidates.
	policy         access.VirtualKeyPolicy
	scopeRawModel  string
	scopeProviders map[int64]struct{} // granted provider ids for a restricted raw model
}

// Handler serves the completions endpoint. Anything else is unsupported.
func (p *Proxy) Handler() fiber.Handler {
	return func(c fiber.Ctx) error {
		st := &requestState{id: requestID(c), started: time.Now(), ttftMS: -1}
		c.Set("X-Request-Id", st.id)

		if c.Path() != Endpoint {
			return writeError(c, st.id, openaiapi.CodeUnsupportedEndpoint, "endpoint tidak dikenal; gunakan POST "+Endpoint)
		}
		if c.Method() != fiber.MethodPost {
			c.Status(fiber.StatusMethodNotAllowed)
			return writeErrorBody(c, fiber.StatusMethodNotAllowed, openaiapi.NewError(st.id, openaiapi.CodeInvalidRequest, "metode tidak didukung; gunakan POST"))
		}

		principal, ok := p.authenticateFor(c, st.id)
		if !ok {
			return nil // response already written; nothing to log (no user row exists for it)
		}
		st.principal = principal
		st.clientIP = c.IP()
		// c.Get is zero-copy and backed by fasthttp's per-connection request
		// buffer, which the next request reuses; the log is written
		// asynchronously, so the value must own its bytes (like requestID).
		st.userAgent = strings.Clone(c.Get("User-Agent"))

		body := c.Body()
		if len(body) == 0 || len(body) > maxBodyBytes {
			st.status, st.errCode = 400, string(openaiapi.CodeInvalidRequest)
			p.submitLog(st)
			return writeError(c, st.id, openaiapi.CodeInvalidRequest, "body request kosong atau terlalu besar")
		}
		model, stream, ok := parseChatRequest(body)
		if !ok {
			st.status, st.errCode = 400, string(openaiapi.CodeInvalidRequest)
			p.submitLog(st)
			return writeError(c, st.id, openaiapi.CodeInvalidRequest, "body bukan chat completions valid (model dan messages wajib)")
		}
		st.model, st.stream = model, stream

		// Virtual key enforcement (ADR-10): allowed IP -> rate limits -> scope,
		// all before any snapshot/failover attempt.
		if pol, err := p.loadPolicy(c.Context(), principal.APIKeyID); err != nil {
			code := openaiapi.CodeAPIKeyStoreUnavailable
			msg := "penyimpanan apikey tidak tersedia"
			if errors.Is(err, access.ErrInvalidKey) {
				code, msg = openaiapi.CodeInvalidAPIKey, "API key tidak valid atau sudah kedaluwarsa"
			}
			return writeError(c, st.id, code, msg)
		} else {
			st.policy = pol
		}
		if status, code, msg := p.checkVirtualKey(c, principal.APIKeyID, st.policy); status != 0 {
			st.status, st.errCode = status, string(code)
			p.submitLog(st)
			return writeError(c, st.id, code, msg)
		}
		rules, _ := p.registry.RoutingSnapshot()
		if st.policy.Scope.Restricted {
			refs := p.registry.ProviderModelRefs()
			allowed, matchedRule, providers := p.scopeDecision(st.policy, st.model, refs, rules)
			if !allowed {
				st.status, st.errCode = 403, string(openaiapi.CodeModelNotAllowed)
				p.submitLog(st)
				return writeError(c, st.id, openaiapi.CodeModelNotAllowed, "model atau rule tidak ada di scope API key ini")
			}
			if !matchedRule {
				st.scopeRawModel = st.model
				st.scopeProviders = providers
			}
		}

		conns, _ := p.registry.Snapshot()
		candidates := p.candidates(st, conns, rules)
		if len(candidates) == 0 {
			st.status, st.errCode = 503, string(openaiapi.CodeNoProviderConfigured)
			p.submitLog(st)
			return writeError(c, st.id, openaiapi.CodeNoProviderConfigured, "belum ada provider/connection aktif")
		}

		if st.stream {
			return p.forwardStream(c, st, body, candidates)
		}
		return p.forwardNonStream(c, st, body, candidates)
	}
}

// parseChatRequest validates only the OpenAI fields the proxy needs: a
// non-empty string model, a non-empty messages array of objects, and an
// optional boolean stream. Message contents are intentionally left as raw
// JSON: real OpenAI-compatible clients send content as a string, an array of
// content parts, or null alongside tool_calls, and the raw body is forwarded
// verbatim to the provider (with only "model" rewritten for routing hops).
func parseChatRequest(body []byte) (model string, stream bool, ok bool) {
	// Top-level scan only (#E3): decoding a 4 MB prompt into a struct cost
	// 4.2 MB and 8 ms per request; the proxy needs three fields.
	i := skipJSONSpace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return "", false, false
	}
	i++
	var haveModel, haveMessages bool
	var modelStart, modelEnd, messagesStart, messagesEnd int
	for {
		i = skipJSONSpace(body, i)
		if i >= len(body) {
			return "", false, false
		}
		if body[i] == '}' {
			break
		}
		keyStart := i
		keyEnd, ok := skipJSONString(body, i)
		if !ok {
			return "", false, false
		}
		i = skipJSONSpace(body, keyEnd)
		if i >= len(body) || body[i] != ':' {
			return "", false, false
		}
		i = skipJSONSpace(body, i+1)
		valStart := i
		valEnd, ok := skipJSONValue(body, i)
		if !ok {
			return "", false, false
		}
		raw := body[keyStart:keyEnd]
		switch {
		case isModelKey(raw):
			modelStart, modelEnd, haveModel = valStart, valEnd, true
		case isStringKey(raw, "messages"):
			messagesStart, messagesEnd, haveMessages = valStart, valEnd, true
		case isStringKey(raw, "stream"):
			switch string(body[valStart:valEnd]) {
			case "true":
				stream = true
			case "false":
				stream = false
			default:
				return "", false, false
			}
		}
		i = skipJSONSpace(body, valEnd)
		if i >= len(body) {
			return "", false, false
		}
		switch body[i] {
		case ',':
			i = skipJSONSpace(body, i+1)
			if i >= len(body) || body[i] == '}' {
				return "", false, false // trailing comma
			}
		case '}':
			goto done
		default:
			return "", false, false
		}
	}
done:
	if !haveModel || !haveMessages {
		return "", false, false
	}
	if err := json.Unmarshal(body[modelStart:modelEnd], &model); err != nil || strings.TrimSpace(model) == "" {
		return "", false, false
	}
	if !isNonEmptyObjectArray(body[messagesStart:messagesEnd]) {
		return "", false, false
	}
	return model, stream, true
}

// isStringKey reports whether a raw JSON string token decodes to key.
func isStringKey(raw []byte, key string) bool {
	if string(raw) == `"`+key+`"` {
		return true
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		return false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return false
	}
	return s == key
}

// isNonEmptyObjectArray reports whether raw is a JSON array with at least one
// object element; the elements are not decoded.
func isNonEmptyObjectArray(raw []byte) bool {
	i := skipJSONSpace(raw, 0)
	if i >= len(raw) || raw[i] != '[' {
		return false
	}
	i = skipJSONSpace(raw, i+1)
	if i >= len(raw) || raw[i] == ']' {
		return false
	}
	if raw[i] != '{' {
		return false
	}
	// Every element must be an object, matching the old decode of
	// []map[string]json.RawMessage.
	for {
		end, ok := skipJSONValue(raw, i)
		if !ok {
			return false
		}
		i = skipJSONSpace(raw, end)
		if i >= len(raw) {
			return false
		}
		switch raw[i] {
		case ',':
			i = skipJSONSpace(raw, i+1)
			if i >= len(raw) || raw[i] != '{' {
				return false
			}
		case ']':
			return true
		default:
			return false
		}
	}
}

// candidate is one upstream attempt target: a connection plus the model to
// send (the matched routing rule hop's model; "" means the client body is
// forwarded verbatim).
type candidate struct {
	conn  registry.Connection
	model string
}

// candidates builds the ordered attempt list for one request. A routing rule
// identifier wins over a raw model name: when st.model matches a rule
// (case-insensitive exact identifier), the list is the rule's hops in position
// order, each using its provider's enabled connections ordered by the shared
// weighted round-robin/cooldown state, and st.routingRuleID is set. Hops whose
// provider is deleted, disabled or has no enabled connections contribute no
// candidates, so the proxy naturally moves to the next hop. When no rule
// matches, every enabled connection is a candidate with no model rewrite
// (current behaviour unchanged).
func (p *Proxy) candidates(st *requestState, conns []registry.Connection, rules []registry.RoutingRule) []candidate {
	want := strings.ToLower(strings.TrimSpace(st.model))
	for _, rule := range rules {
		if strings.ToLower(rule.Identifier) != want {
			continue
		}
		st.routingRuleID = rule.ID
		out := make([]candidate, 0)
		for _, hop := range rule.Hops {
			subset := make([]registry.Connection, 0)
			for _, c := range conns {
				if c.ProviderID == hop.ProviderID {
					subset = append(subset, c)
				}
			}
			p.fo.orderEach(subset, conns, func(c registry.Connection) {
				out = append(out, candidate{conn: c, model: hop.Model})
			})
		}
		return out
	}
	filtered := conns
	if st.scopeRawModel != "" {
		filtered = make([]registry.Connection, 0, len(conns))
		for _, c := range conns {
			if _, ok := st.scopeProviders[c.ProviderID]; ok {
				filtered = append(filtered, c)
			}
		}
	}
	out := make([]candidate, 0, len(filtered))
	p.fo.orderEach(filtered, conns, func(c registry.Connection) {
		out = append(out, candidate{conn: c})
	})
	return out
}

// rewriteModel replaces only the model field in the JSON request body sent to
// the upstream hop, preserving every other field byte for byte. The body is
// not decoded and re-encoded: the top-level "model" value span is located by
// scanning and spliced, so cost is O(body) with one allocation (#19: the
// decode+marshal path took 11.6 ms and 14 MB for a 4 MB prompt).
func rewriteModel(body []byte, model string) []byte {
	start, end, ok := modelValueSpan(body)
	if !ok {
		return body
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return body
	}
	out := make([]byte, 0, len(body)-(end-start)+len(encoded))
	out = append(out, body[:start]...)
	out = append(out, encoded...)
	return append(out, body[end:]...)
}

// modelValueSpan returns the byte span of the value of the top-level "model"
// key in a JSON object. ok is false when the body is not a well-formed object
// with a top-level model key; callers then forward the body as-is. The whole
// object is scanned, so a malformed tail is never rewritten.
func modelValueSpan(body []byte) (start, end int, ok bool) {
	i := skipJSONSpace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return 0, 0, false
	}
	i++
	found := false
	for {
		i = skipJSONSpace(body, i)
		if i >= len(body) {
			return 0, 0, false
		}
		if body[i] == '}' {
			if !found {
				return 0, 0, false
			}
			return start, end, true
		}
		keyStart := i
		keyEnd, ok := skipJSONString(body, i)
		if !ok {
			return 0, 0, false
		}
		i = skipJSONSpace(body, keyEnd)
		if i >= len(body) || body[i] != ':' {
			return 0, 0, false
		}
		i = skipJSONSpace(body, i+1)
		valStart := i
		valEnd, ok := skipJSONValue(body, i)
		if !ok {
			return 0, 0, false
		}
		if isModelKey(body[keyStart:keyEnd]) {
			start, end, found = valStart, valEnd, true
		}
		i = skipJSONSpace(body, valEnd)
		if i >= len(body) {
			return 0, 0, false
		}
		switch body[i] {
		case ',':
			i = skipJSONSpace(body, i+1)
			if i >= len(body) || body[i] == '}' {
				return 0, 0, false // trailing comma
			}
		case '}':
			if !found {
				return 0, 0, false
			}
			return start, end, true
		default:
			return 0, 0, false
		}
	}
}

// isModelKey reports whether a raw JSON string token is the key "model".
func isModelKey(raw []byte) bool {
	return isStringKey(raw, "model")
}

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// skipJSONString returns the index just past the string starting at i, or
// ok=false when the string is unterminated. Quotes are located with
// bytes.IndexByte so a 4 MB prompt is skipped at memory speed rather than
// byte by byte (#19).
func skipJSONString(b []byte, i int) (int, bool) {
	if i >= len(b) || b[i] != '"' {
		return 0, false
	}
	i++
	for i <= len(b) {
		q := bytes.IndexByte(b[i:], '"')
		if q < 0 {
			return 0, false
		}
		// An odd number of backslashes before the quote escapes it.
		bs := 0
		for j := i + q - 1; j >= i && b[j] == '\\'; j-- {
			bs++
		}
		if bs%2 == 1 {
			i = i + q + 1
			continue
		}
		return i + q + 1, true
	}
	return 0, false
}

// skipJSONValue returns the index just past the JSON value starting at i.
func skipJSONValue(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '"':
		return skipJSONString(b, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				end, ok := skipJSONString(b, i)
				if !ok {
					return 0, false
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return 0, false
	default:
		start := i
		for i < len(b) && b[i] != ',' && b[i] != '}' && b[i] != ']' && b[i] != ' ' && b[i] != '\t' && b[i] != '\n' && b[i] != '\r' {
			i++
		}
		if i == start {
			return 0, false
		}
		return i, true
	}
}

// ModelsHandler serves GET /v1/models (O25): the OpenAI-compatible list of
// every routing rule identifier (sorted ascending) followed by every
// registered provider model id (sorted ascending), deduplicated. It uses the
// same API-key auth as O1 and never writes request_log.
func (p *Proxy) ModelsHandler() fiber.Handler {
	return func(c fiber.Ctx) error {
		id := requestID(c)
		c.Set("X-Request-Id", id)
		if c.Method() != fiber.MethodGet {
			c.Status(fiber.StatusMethodNotAllowed)
			return writeErrorBody(c, fiber.StatusMethodNotAllowed, openaiapi.NewError(id, openaiapi.CodeInvalidRequest, "metode tidak didukung; gunakan GET"))
		}
		principal, ok := p.authenticateFor(c, id)
		if !ok {
			return nil // response already written
		}
		pol, err := p.loadPolicy(c.Context(), principal.APIKeyID)
		if err != nil {
			code := openaiapi.CodeAPIKeyStoreUnavailable
			if errors.Is(err, access.ErrInvalidKey) {
				code = openaiapi.CodeInvalidAPIKey
			}
			return writeError(c, id, code, "penyimpanan apikey tidak tersedia")
		}
		var ids []string
		if pol.Scope.Restricted {
			rules, _ := p.registry.RoutingSnapshot()
			ids = p.scopedModelIDs(pol, p.registry.ProviderModelRefs(), rules)
		} else {
			ids, err = p.registry.ListAvailableModels()
			if err != nil {
				return writeError(c, id, openaiapi.CodeInternalError, "gagal membaca daftar model")
			}
		}
		now := time.Now().Unix()
		data := make([]openaiapi.Model, 0, len(ids))
		for _, s := range ids {
			data = append(data, openaiapi.Model{ID: s, Object: "model", Created: now, OwnedBy: "goga"})
		}
		return c.JSON(openaiapi.ModelList{Object: "list", Data: data})
	}
}

func requestID(c fiber.Ctx) string {
	// c.Get returns a zero-copy string backed by fasthttp's request buffer,
	// which is reused for the next request. The id is kept until the async log
	// writer flushes, so it must own its bytes.
	if id := strings.TrimSpace(c.Get("X-Request-Id")); id != "" && len(id) <= 128 {
		return strings.Clone(id)
	}
	return openaiapi.NewRequestID()
}

// authenticateFor is the shared API-key auth path for O1 and O25: it writes
// the 401/503 envelope on failure and returns the principal on success.
func (p *Proxy) authenticateFor(c fiber.Ctx, id string) (access.Principal, bool) {
	h := c.Get("Authorization")
	raw, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || raw == "" {
		writeError(c, id, openaiapi.CodeInvalidAPIKey, "API key tidak valid atau sudah kedaluwarsa")
		return access.Principal{}, false
	}
	principal, err := p.access.ValidateAPIKey(c.Context(), raw)
	switch {
	case err == nil:
		return principal, true
	case errors.Is(err, access.ErrKeyExpired), errors.Is(err, access.ErrKeyRevoked):
		writeError(c, id, openaiapi.CodeAPIKeyExpired, "API key sudah kedaluwarsa atau dicabut")
		return access.Principal{}, false
	case errors.Is(err, access.ErrStoreUnavailable):
		writeError(c, id, openaiapi.CodeAPIKeyStoreUnavailable, "penyimpanan apikey tidak tersedia")
		return access.Principal{}, false
	default:
		writeError(c, id, openaiapi.CodeInvalidAPIKey, "API key tidak valid atau sudah kedaluwarsa")
		return access.Principal{}, false
	}
}

// upstreamResult is one attempt's outcome.
type upstreamResult struct {
	conn   registry.Connection
	status int
	header http.Header
	body   []byte
	ttftMS int // ms from request start to first upstream body byte; -1 = unmeasured
	err    error
}

// retryable says whether an attempt may be failed over: connect/read error,
// 401, 429 or 5xx (error-only, ADR-3).
func retryable(status int, err error) bool {
	if err != nil {
		return true
	}
	return status == 401 || status == 429 || status >= 500
}

// buildUpstreamRequest builds the provider request for one candidate:
// POST <base_url>/chat/completions, model rewritten only when the candidate
// came from a routing rule hop, bearer provider secret, content type, the
// client User-Agent (when present), X-Request-Id, and Accept for streams.
func buildUpstreamRequest(ctx context.Context, st *requestState, body []byte, cand candidate, stream bool) (*http.Request, error) {
	conn := cand.conn
	url := strings.TrimRight(conn.BaseURL, "/") + "/chat/completions"
	payload := body
	if cand.model != "" {
		payload = rewriteModel(body, cand.model)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+conn.Secret)
	req.Header.Set("Content-Type", "application/json")
	if st.userAgent != "" {
		req.Header.Set("User-Agent", st.userAgent)
	}
	req.Header.Set("X-Request-Id", st.id)
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	return req, nil
}

// attempt sends the request to one candidate connection, rewriting only the
// model field when the candidate came from a routing rule hop. Only errors
// happen here; the caller decides failover from the status.
func (p *Proxy) attempt(c fiber.Ctx, st *requestState, body []byte, cand candidate) upstreamResult {
	conn := cand.conn
	st.attempts++
	st.conn = &conn
	req, err := buildUpstreamRequest(c.Context(), st, body, cand, false)
	if err != nil {
		return upstreamResult{conn: conn, err: err}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		p.fo.fail(conn.ID)
		return upstreamResult{conn: conn, err: err}
	}
	defer resp.Body.Close()
	// First byte of the upstream body marks TTFT for the non-stream path too
	// (the whole body is buffered below). Measured from the request start.
	firstByteAt := time.Time{}
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	limited := io.LimitReader(resp.Body, maxBodyBytes+1)
	truncated := false
	for {
		n, rerr := limited.Read(tmp)
		if n > 0 {
			if firstByteAt.IsZero() {
				firstByteAt = time.Now()
			}
			buf = append(buf, tmp[:n]...)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			p.fo.fail(conn.ID)
			return upstreamResult{conn: conn, status: resp.StatusCode, err: rerr}
		}
		if int64(len(buf)) > maxBodyBytes {
			// One byte past the cap means the body was cut off: drain the
			// rest so the connection is reusable, then report an error
			// rather than relaying a truncated 200 (plan v13 E5).
			truncated = true
			break
		}
	}
	if truncated {
		buf = buf[:maxBodyBytes]
		_, _ = io.Copy(io.Discard, resp.Body)
		p.fo.fail(conn.ID)
		return upstreamResult{conn: conn, status: resp.StatusCode, err: errBodyTooLarge}
	}
	if !firstByteAt.IsZero() {
		ttft := int(firstByteAt.Sub(st.started).Milliseconds())
		if ttft < 0 {
			ttft = 0
		}
		// Recorded on the result so failover keeps only the final attempt's value.
		res := upstreamResult{conn: conn, status: resp.StatusCode, header: resp.Header.Clone(), body: buf}
		res.ttftMS = ttft
		if retryable(resp.StatusCode, nil) {
			p.fo.fail(conn.ID)
		} else {
			p.fo.succeed(conn.ID)
		}
		return res
	}
	if retryable(resp.StatusCode, nil) {
		p.fo.fail(conn.ID)
	} else {
		p.fo.succeed(conn.ID)
	}
	return upstreamResult{conn: conn, status: resp.StatusCode, header: resp.Header.Clone(), body: buf}
}

// forwardNonStream relays a buffered completion with failover.
func (p *Proxy) forwardNonStream(c fiber.Ctx, st *requestState, body []byte, cands []candidate) error {
	var last upstreamResult
	for _, cand := range cands {
		if st.attempts >= maxAttempts {
			break
		}
		last = p.attempt(c, st, body, cand)
		if last.err == nil && last.status == 200 && cand.model != "" {
			st.resolvedModel = cand.model
		}
		if retryable(last.status, last.err) {
			// Observable: which connection dropped and why, before the next hop.
			slog.Debug("proxy: attempt failed, trying next connection",
				"request_id", st.id, "connection_id", cand.conn.ID,
				"provider_id", cand.conn.ProviderID, "status", last.status, "err", last.err)
			continue
		}
		break
	}
	if last.ttftMS >= 0 {
		st.ttftMS = last.ttftMS
	}

	if last.err != nil || retryable(last.status, nil) || last.status == 0 {
		st.status, st.errCode = 502, string(openaiapi.CodeProviderUnavailable)
		slog.Warn("proxy: all connections failed",
			"request_id", st.id, "attempts", st.attempts, "status", last.status, "err", last.err)
		p.submitLog(st)
		return writeError(c, st.id, openaiapi.CodeProviderUnavailable, "semua connection provider gagal; coba lagi dengan backoff")
	}

	st.status = last.status
	if last.status == 200 {
		st.errCode = ""
		if u, ok := parseUsage(last.body); ok {
			st.prompt, st.completion, st.hasUsage = u.PromptTokens, u.CompletionTokens, true
			p.limiter.addTokens(st.principal.APIKeyID, st.policy.Limits, u.PromptTokens+u.CompletionTokens)
		}
	} else {
		st.errCode = codeForStatus(last.status)
	}
	p.submitLog(st)

	if ct := last.header.Get("Content-Type"); ct != "" {
		c.Set("Content-Type", ct)
	}
	c.Status(last.status)
	return c.Send(last.body)
}

// codeForStatus maps an upstream HTTP status passed to the client onto the
// closed machine-code list (request_log requires non-empty for non-200).
func codeForStatus(status int) string {
	switch {
	case status == 400:
		return string(openaiapi.CodeInvalidRequest)
	case status == 401:
		return string(openaiapi.CodeInvalidAPIKey)
	case status == 403:
		return string(openaiapi.CodeForbiddenAdmin)
	case status == 404:
		return string(openaiapi.CodeNotFound)
	case status == 429:
		return string(openaiapi.CodeRateLimited)
	default:
		return string(openaiapi.CodeProviderUnavailable)
	}
}

// parseUsage extracts token usage when the provider reported it. Only the
// top-level "usage" object is decoded; a 4 MB choices array is skipped by
// scanning, not unmarshalled (plan v13 E4).
func parseUsage(body []byte) (openaiapi.Usage, bool) {
	raw, ok := topLevelValue(body, "usage")
	if !ok || len(raw) == 0 || raw[0] != '{' {
		return openaiapi.Usage{}, false
	}
	var u openaiapi.Usage
	if err := json.Unmarshal(raw, &u); err != nil {
		return openaiapi.Usage{}, false
	}
	return u, true
}

// topLevelValue returns the raw JSON value of a top-level key in a JSON
// object. The whole object is scanned for well-formedness; a malformed body
// or a non-object returns ok=false.
func topLevelValue(body []byte, key string) ([]byte, bool) {
	i := skipJSONSpace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return nil, false
	}
	i++
	var found []byte
	for {
		i = skipJSONSpace(body, i)
		if i >= len(body) {
			return nil, false
		}
		if body[i] == '}' {
			if found == nil {
				return nil, false
			}
			return found, true
		}
		keyStart := i
		keyEnd, ok := skipJSONString(body, i)
		if !ok {
			return nil, false
		}
		i = skipJSONSpace(body, keyEnd)
		if i >= len(body) || body[i] != ':' {
			return nil, false
		}
		i = skipJSONSpace(body, i+1)
		valStart := i
		valEnd, ok := skipJSONValue(body, i)
		if !ok {
			return nil, false
		}
		if isStringKey(body[keyStart:keyEnd], key) {
			found = body[valStart:valEnd]
		}
		i = skipJSONSpace(body, valEnd)
		if i >= len(body) {
			return nil, false
		}
		switch body[i] {
		case ',':
			i = skipJSONSpace(body, i+1)
			if i >= len(body) || body[i] == '}' {
				return nil, false // trailing comma
			}
		case '}':
			if found == nil {
				return nil, false
			}
			return found, true
		default:
			return nil, false
		}
	}
}

// submitLog writes exactly one row per request, after auth, outside the
// response path. A log failure never fails the client (rank 2).
func (p *Proxy) submitLog(st *requestState) {
	if st.status == 0 {
		st.status = 502
	}
	if st.status != 200 && st.errCode == "" {
		st.errCode = codeForStatus(st.status)
	}
	// A 200 normally has no error code, but a mid-stream SSE error keeps it
	// (contract O4: status 200 + error_code, latency sentinel 0).
	if !st.latencyOverride {
		st.latencyMS = int(time.Since(st.started).Milliseconds())
	}
	ev := usagelog.LogEvent{
		RequestID:        st.id,
		UserID:           st.principal.UserID,
		APIKeyID:         st.principal.APIKeyID,
		Endpoint:         Endpoint,
		Model:            st.model,
		Status:           st.status,
		ErrorCode:        st.errCode,
		Attempts:         st.attempts,
		LatencyMS:        st.latencyMS,
		StartedAt:        st.started.UTC(),
		PromptTokens:     -1,
		CompletionTokens: -1,
		RoutingRuleID:    st.routingRuleID,
		ResolvedModel:    st.resolvedModel,
		ClientIP:         st.clientIP,
		TTFTMS:           st.ttftMS,
		UserAgent:        st.userAgent,
	}
	if st.hasUsage {
		ev.PromptTokens, ev.CompletionTokens = st.prompt, st.completion
	}
	if st.conn != nil {
		ev.ProviderID, ev.ConnectionID = st.conn.ProviderID, st.conn.ID
	}
	_ = p.log.Submit(ev) // never fails the request; drops are counted in usagelog
}

// writeError writes the single error envelope with the code's HTTP status.
func writeError(c fiber.Ctx, requestID string, code openaiapi.Code, message string) error {
	return writeErrorBody(c, openaiapi.Status(code), openaiapi.NewError(requestID, code, message))
}

func writeErrorBody(c fiber.Ctx, status int, env *openaiapi.Envelope) error {
	c.Status(status)
	c.Set("Content-Type", "application/json")
	return c.Send(openaiapi.MarshalEnvelope(env))
}
