package console

// Admin session (v3, ADR-7): direct Google OAuth 2.0 / OIDC sign-in with
// Goga's own OAuth client, Authorization Code + PKCE.
//
// Flow:
//   GET /admin/api/auth/google   -> signed state cookie + 302 to accounts.google.com
//   GET /admin/api/auth/callback -> exchange code at oauth2.googleapis.com, verify
//                                    the RS256 ID token against Google's JWKS,
//                                    check the admins allowlist, bind google_sub,
//                                    issue Goga's own goga_session cookie.
//
// The session stays Goga's HMAC-signed cookie; Google's ID token is verified
// and never stored as the session. No other package knows about the flow.

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
	"goga/pkg/openaiapi"
)

// failCode writes the one error envelope with the code's HTTP status. Used by
// the Google auth flow before the Console (and its method) exists.
func failCode(c fiber.Ctx, status int, code openaiapi.Code, message string) error {
	reqID := c.Get("X-Request-Id")
	if reqID == "" {
		reqID = openaiapi.NewRequestID()
		c.Set("X-Request-Id", reqID)
	}
	c.Status(status)
	c.Set("Content-Type", "application/json")
	return c.Send(openaiapi.MarshalEnvelope(openaiapi.NewError(reqID, code, message)))
}

// Default Google endpoints (ADR-7).
const (
	GoogleAuthorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	GoogleTokenURL     = "https://oauth2.googleapis.com/token"
	GoogleJWKSURL      = "https://www.googleapis.com/oauth2/v3/certs"
)

// GoogleConfig is what the direct Google OAuth flow needs (ADR-7).
type GoogleConfig struct {
	ClientID     string // GOOGLE_CLIENT_ID
	ClientSecret string // GOOGLE_CLIENT_SECRET
	RedirectURI  string // GOOGLE_REDIRECT_URI (default <GOGA_PUBLIC_URL>/admin/api/auth/callback)
	Access       *access.Store
	// Endpoint overrides; empty = Google production endpoints. Tests point
	// these at a local fake Google server.
	AuthorizeURL string
	TokenURL     string
	JWKSURL      string
	Secret       []byte // HMAC key for state cookie and session cookie (GOGA_SECRET_KEY)
	// OnAdminWrite is called after an admin row changes, so the session
	// admin-row cache drops its entry (plan v16 K10).
	OnAdminWrite func(adminID int64)
}

// GoogleAuth is the direct Google OAuth start/callback implementation.
type GoogleAuth struct {
	cfg  GoogleConfig
	keys *jwksCache
	// secure marks cookies Secure when the public deployment is HTTPS
	// (GOGA_PUBLIC_URL or GOOGLE_REDIRECT_URI starts with https://).
	// Local http:// development keeps Secure=false so cookies still work.
	secure bool
}

// NewGoogleAuth builds the Google auth flow.
func NewGoogleAuth(cfg GoogleConfig) *GoogleAuth {
	if cfg.AuthorizeURL == "" {
		cfg.AuthorizeURL = GoogleAuthorizeURL
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = GoogleTokenURL
	}
	if cfg.JWKSURL == "" {
		cfg.JWKSURL = GoogleJWKSURL
	}
	return &GoogleAuth{
		cfg:    cfg,
		keys:   &jwksCache{url: cfg.JWKSURL, client: &http.Client{Timeout: 5 * time.Second}},
		secure: isHTTPS(cfg.RedirectURI),
	}
}

// isHTTPS reports whether a configured public URL uses the https scheme.
func isHTTPS(rawURL string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "https://")
}

// Enabled reports whether the Google client is configured.
func (g *GoogleAuth) Enabled() bool {
	return g.cfg.ClientID != "" && g.cfg.ClientSecret != "" && g.cfg.RedirectURI != "" && g.cfg.Access != nil
}

// oauthStateCookie carries the signed OAuth state between start and callback.
// State is HMAC-signed and expires after 10 minutes.
const (
	oauthStateCookieName = "goga_oauth_state"
	oauthStateTTL        = 10 * time.Minute
)

type oauthState struct {
	Exp      int64
	State    string
	Nonce    string
	Verifier string
	ReturnTo string
}

func randomToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (g *GoogleAuth) encodeState(st oauthState) string {
	parts := []string{
		strconv.FormatInt(st.Exp, 10),
		st.State,
		st.Nonce,
		st.Verifier,
		base64.RawURLEncoding.EncodeToString([]byte(st.ReturnTo)),
	}
	payload := strings.Join(parts, ".")
	return payload + "." + signPayload(g.cfg.Secret, payload)
}

func (g *GoogleAuth) decodeState(raw string) (oauthState, error) {
	var st oauthState
	parts := strings.Split(raw, ".")
	if len(parts) != 6 {
		return st, errors.New("oauth state: bad shape")
	}
	sig := parts[5]
	payload := strings.Join(parts[:5], ".")
	if !hmac.Equal([]byte(signPayload(g.cfg.Secret, payload)), []byte(sig)) {
		return st, errors.New("oauth state: bad signature")
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return st, errors.New("oauth state: bad expiry")
	}
	if time.Now().Unix() >= exp {
		return st, errors.New("oauth state: expired")
	}
	ret, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil {
		return st, errors.New("oauth state: bad return path")
	}
	st.Exp = exp
	st.State = parts[1]
	st.Nonce = parts[2]
	st.Verifier = parts[3]
	st.ReturnTo = string(ret)
	return st, nil
}

// pkceChallenge is BASE64URL(SHA256(verifier)) per RFC 7636 S256.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Start is GET /admin/api/auth/google (O9): create state/nonce/PKCE verifier,
// store them in a signed cookie, and redirect 302 to Google's authorize URL.
func (g *GoogleAuth) Start(c fiber.Ctx) error {
	if !g.Enabled() {
		return failCode(c, 503, openaiapi.CodeInternalError, "Google sign-in belum dikonfigurasi")
	}
	state, err := randomToken(16)
	if err != nil {
		return failCode(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
	}
	nonce, err := randomToken(16)
	if err != nil {
		return failCode(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
	}
	verifier, err := randomToken(32)
	if err != nil {
		return failCode(c, 500, openaiapi.CodeInternalError, "kesalahan internal")
	}
	st := oauthState{
		Exp:      time.Now().Add(oauthStateTTL).Unix(),
		State:    state,
		Nonce:    nonce,
		Verifier: verifier,
		ReturnTo: safeReturnPath(c.Query("return_to")),
	}
	c.Cookie(&fiber.Cookie{
		Name:     oauthStateCookieName,
		Value:    g.encodeState(st),
		Path:     "/",
		HTTPOnly: true,
		Secure:   g.secure,
		SameSite: "Lax", // the redirect back from Google is a cross-site top-level GET
		MaxAge:   int(oauthStateTTL.Seconds()),
	})
	q := url.Values{}
	q.Set("client_id", g.cfg.ClientID)
	q.Set("redirect_uri", g.cfg.RedirectURI)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "select_account")
	c.Set("Cache-Control", "no-store")
	return c.Redirect().Status(fiber.StatusFound).To(g.cfg.AuthorizeURL + "?" + q.Encode())
}

// Callback is GET /admin/api/auth/callback (O10): validate state, exchange
// code, verify the ID token, resolve the admin allowlist, bind google_sub,
// issue the session cookie, redirect to /admin/.
func (g *GoogleAuth) Callback(c fiber.Ctx) error {
	if !g.Enabled() {
		return failCode(c, 503, openaiapi.CodeInternalError, "Google sign-in belum dikonfigurasi")
	}
	// The state cookie is single-use: clear it whatever happens next.
	rawState := c.Cookies(oauthStateCookieName)
	c.Cookie(&fiber.Cookie{
		Name: oauthStateCookieName, Value: "", Path: "/",
		HTTPOnly: true, Secure: g.secure, SameSite: "Lax", MaxAge: -1,
	})

	if errCode := c.Query("error"); errCode != "" {
		return failCode(c, 401, openaiapi.CodeOAuthDenied, "Login Google dibatalkan atau ditolak")
	}
	if rawState == "" {
		return failCode(c, 401, openaiapi.CodeOAuthStateInvalid, "state OAuth tidak ada atau kedaluwarsa; ulangi login")
	}
	st, err := g.decodeState(rawState)
	if err != nil {
		return failCode(c, 401, openaiapi.CodeOAuthStateInvalid, "state OAuth tidak valid atau kedaluwarsa; ulangi login")
	}
	if c.Query("state") == "" || !hmac.Equal([]byte(c.Query("state")), []byte(st.State)) {
		return failCode(c, 401, openaiapi.CodeOAuthStateInvalid, "state OAuth tidak cocok; ulangi login")
	}
	code := c.Query("code")
	if code == "" {
		return failCode(c, 400, openaiapi.CodeInvalidRequest, "parameter code wajib")
	}

	idToken, err := g.exchange(c.Context(), code, st.Verifier)
	if err != nil {
		return failCode(c, 401, openaiapi.CodeUnauthorizedAdmin, "penukaran kode Google gagal")
	}
	claims, err := g.verifyIDToken(c.Context(), idToken)
	if err != nil {
		return failCode(c, 401, openaiapi.CodeUnauthorizedAdmin, "ID token Google tidak valid")
	}
	if nonce, _ := claims["nonce"].(string); nonce != st.Nonce {
		return failCode(c, 401, openaiapi.CodeUnauthorizedAdmin, "nonce ID token tidak cocok")
	}
	if verified, _ := claims["email_verified"].(bool); !verified {
		return failCode(c, 401, openaiapi.CodeUnauthorizedAdmin, "email Google belum terverifikasi")
	}
	email, _ := claims["email"].(string)
	sub, _ := claims["sub"].(string)
	if email == "" || sub == "" {
		return failCode(c, 401, openaiapi.CodeUnauthorizedAdmin, "klaim email/sub Google tidak lengkap")
	}

	// Allowlist: the email must be in admins. Binding:
	//  - row with google_sub NULL -> bind this sub (first login)
	//  - row with the same sub     -> ok
	//  - row bound to another sub -> forbidden
	a, err := g.cfg.Access.GetAdminByEmail(c.Context(), email)
	if err != nil {
		return failCode(c, 403, openaiapi.CodeForbiddenAdmin, "email Google ini tidak ada di allowlist admin")
	}
	if a.GoogleSub != nil && *a.GoogleSub != sub {
		return failCode(c, 403, openaiapi.CodeForbiddenAdmin, "akun Google ini tidak cocok dengan admin yang terdaftar")
	}
	if a.GoogleSub == nil {
		if err := g.cfg.Access.BindGoogleSub(c.Context(), a.ID, sub); err != nil {
			return failCode(c, 403, openaiapi.CodeForbiddenAdmin, "google_sub sudah terikat ke admin lain")
		}
		if g.cfg.OnAdminWrite != nil {
			g.cfg.OnAdminWrite(a.ID)
		}
	}
	g.Issue(c, a)
	return c.Redirect().Status(fiber.StatusFound).To(st.ReturnTo)
}

// safeReturnPath keeps only local paths ("/..." but not "//..." or a full URL).
func safeReturnPath(p string) string {
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return "/admin/"
	}
	// Browsers normalize "\" to "/", so "/\evil.com" would become the
	// protocol-relative "//evil.com". Reject any backslash (E10).
	if strings.ContainsRune(p, '\\') {
		return "/admin/"
	}
	return p
}

// exchange trades the authorization code for tokens at Google's token
// endpoint and returns the ID token.
func (g *GoogleAuth) exchange(ctx context.Context, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", g.cfg.ClientID)
	form.Set("client_secret", g.cfg.ClientSecret)
	form.Set("redirect_uri", g.cfg.RedirectURI)
	form.Set("grant_type", "authorization_code")
	form.Set("code_verifier", verifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("google token endpoint status %d", resp.StatusCode)
	}
	var body struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", err
	}
	if body.IDToken == "" {
		return "", errors.New("google token response has no id_token")
	}
	return body.IDToken, nil
}

// verifyIDToken checks header alg/kid, RS256 signature against Google's
// JWKS, exp, iss and aud (ADR-7).
func (g *GoogleAuth) verifyIDToken(ctx context.Context, raw string) (map[string]any, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errors.New("google id token: bad shape")
	}
	header, err := decodeJSON(parts[0])
	if err != nil {
		return nil, err
	}
	if header["alg"] != "RS256" {
		return nil, errors.New("google id token: alg must be RS256")
	}
	kid, _ := header["kid"].(string)
	key, err := g.keys.key(ctx, kid)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return nil, fmt.Errorf("google id token: signature: %w", err)
	}
	claims, err := decodeJSON(parts[1])
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	if exp, ok := claims["exp"].(float64); !ok || int64(exp) <= now {
		return nil, errors.New("google id token: expired")
	}
	if nbf, ok := claims["nbf"].(float64); ok && int64(nbf) > now {
		return nil, errors.New("google id token: not yet valid")
	}
	iss, _ := claims["iss"].(string)
	if iss != "https://accounts.google.com" && iss != "accounts.google.com" {
		return nil, errors.New("google id token: wrong issuer")
	}
	aud, _ := claims["aud"].(string)
	if aud != g.cfg.ClientID {
		return nil, errors.New("google id token: wrong audience")
	}
	azp, _ := claims["azp"].(string)
	if azp != "" && azp != g.cfg.ClientID {
		return nil, errors.New("google id token: wrong authorized party")
	}
	return claims, nil
}

// CookieSession authenticates the goga_session cookie (HMAC-signed admin id
// + expiry). ADR-7: the cookie is Goga's own session; the Google ID token is
// verified at callback and never stored.
type CookieSession struct {
	access *access.Store
	secret []byte

	// adminCache holds the admin row per admin id for adminCacheTTL: every
	// console request authenticates, and an admin row changes only through
	// BindGoogleSub, which drops its entry (plan v16 K10).
	adminMu    sync.RWMutex
	adminCache map[int64]adminCacheEntry
}

// adminCacheTTL is how long an authenticated admin row stays cached.
const adminCacheTTL = 30 * time.Second

type adminCacheEntry struct {
	admin   Admin
	expires time.Time
}

// NewCookieSession builds the cookie verifier.
func NewCookieSession(store *access.Store, secret []byte) *CookieSession {
	return &CookieSession{access: store, secret: secret, adminCache: map[int64]adminCacheEntry{}}
}

// invalidateAdmin drops one admin's cached row (after BindGoogleSub writes).
func (s *CookieSession) invalidateAdmin(id int64) {
	if s.adminCache == nil {
		return
	}
	s.adminMu.Lock()
	delete(s.adminCache, id)
	s.adminMu.Unlock()
}

// Session token: <adminID>.<unixExpiry>.<hmac(sha256, secret)> over the first
// two fields. Compact, stateless; revocation = TTL 12 h.
type sessionClaims struct {
	ID  int64
	Exp int64
}

func signPayload(secret []byte, payload string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func encodeSession(secret []byte, cl sessionClaims) string {
	payload := strconv.FormatInt(cl.ID, 10) + "." + strconv.FormatInt(cl.Exp, 10)
	return payload + "." + signPayload(secret, payload)
}

func decodeSession(secret []byte, token string) (sessionClaims, error) {
	var cl sessionClaims
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return cl, errors.New("session: bad shape")
	}
	payload := parts[0] + "." + parts[1]
	if !hmac.Equal([]byte(signPayload(secret, payload)), []byte(parts[2])) {
		return cl, errors.New("session: bad signature")
	}
	id, err1 := strconv.ParseInt(parts[0], 10, 64)
	exp, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil {
		return cl, errors.New("session: bad fields")
	}
	if time.Now().Unix() >= exp {
		return cl, errors.New("session: expired")
	}
	cl.ID, cl.Exp = id, exp
	return cl, nil
}

// SessionCookieName is the console session cookie.
const SessionCookieName = "goga_session"

// SessionTTL is how long a full session lives.
const SessionTTL = 12 * time.Hour

// Issue writes the session cookie for the admin. Secure follows the
// configured public scheme (E9): HTTPS deployments only, local http:// stays
// usable in development.
func (g *GoogleAuth) Issue(c fiber.Ctx, a access.Admin) {
	token := encodeSession(g.cfg.Secret, sessionClaims{ID: a.ID, Exp: time.Now().Add(SessionTTL).Unix()})
	c.Cookie(&fiber.Cookie{
		Name: SessionCookieName, Value: token, Path: "/",
		HTTPOnly: true, Secure: g.secure, SameSite: "Strict", MaxAge: int(SessionTTL.Seconds()),
	})
}

// Clear drops the session cookie.
func (g *GoogleAuth) Clear(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{Name: SessionCookieName, Value: "", Path: "/", HTTPOnly: true, Secure: g.secure, SameSite: "Strict", MaxAge: -1})
}

// Authenticate verifies the cookie and loads the admin row.
func (s *CookieSession) Authenticate(c fiber.Ctx) (Admin, error) {
	token := c.Cookies(SessionCookieName)
	if token == "" {
		return Admin{}, ErrUnauthorizedAdmin
	}
	cl, err := decodeSession(s.secret, token)
	if err != nil {
		return Admin{}, ErrUnauthorizedAdmin
	}
	if cached, ok := s.cachedAdmin(cl.ID); ok {
		return cached, nil
	}
	a, err := s.access.GetAdmin(c.Context(), cl.ID)
	if err != nil {
		return Admin{}, ErrUnauthorizedAdmin
	}
	sub := "local"
	if a.GoogleSub != nil {
		sub = *a.GoogleSub
	}
	out := Admin{ID: a.ID, Email: a.Email, Subject: sub}
	s.storeAdmin(cl.ID, out)
	return out, nil
}

// cachedAdmin returns the admin row when the cache holds a fresh entry.
func (s *CookieSession) cachedAdmin(id int64) (Admin, bool) {
	s.adminMu.RLock()
	entry, ok := s.adminCache[id]
	s.adminMu.RUnlock()
	if !ok || !entry.expires.After(time.Now()) {
		return Admin{}, false
	}
	return entry.admin, true
}

// storeAdmin caches one admin row for adminCacheTTL.
func (s *CookieSession) storeAdmin(id int64, a Admin) {
	s.adminMu.Lock()
	s.adminCache[id] = adminCacheEntry{admin: a, expires: time.Now().Add(adminCacheTTL)}
	s.adminMu.Unlock()
}

func decodeJSON(seg string) (map[string]any, error) {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// jwksCache fetches Google's public keys, refreshing on unknown kid and at
// most once per minute (a rotated key is picked up without hammering Google).
type jwksCache struct {
	url    string
	client *http.Client

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

const jwksTTL = time.Minute

func (j *jwksCache) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if k, ok := j.keys[kid]; ok && time.Since(j.fetchedAt) < jwksTTL {
		return k, nil
	}
	if time.Since(j.fetchedAt) < time.Second && j.keys != nil {
		// Just fetched; a miss is not a rotation, do not refetch.
		if k, ok := j.keys[kid]; ok {
			return k, nil
		}
		return nil, errors.New("google: unknown kid")
	}
	if err := j.fetch(ctx); err != nil {
		if k, ok := j.keys[kid]; ok { // serve stale on outage
			return k, nil
		}
		return nil, err
	}
	if k, ok := j.keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("google: unknown kid")
}

func (j *jwksCache) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.url, nil)
	if err != nil {
		return err
	}
	resp, err := j.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("google: jwks status %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kty, Kid, N, E, Alg string
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return err
	}
	keys := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || (k.Alg != "" && k.Alg != "RS256") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	j.keys = keys
	j.fetchedAt = time.Now()
	return nil
}
