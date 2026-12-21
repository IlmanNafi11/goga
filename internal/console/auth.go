package console

// Admin session (v2, ADR-6): password-local primary, Auth0 optional secondary.
// CookieSession verifies the HMAC-signed goga_session cookie against the
// admins table; Auth0Session keeps verifying RS256 bearer tokens against the
// tenant JWKS and maps `sub` to the admins table. No other package knows
// about either mechanism.

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"goga/internal/access"
)

// Auth0Config is what the adapter needs; empty Domain disables it.
type Auth0Config struct {
	Domain   string // e.g. tenant.eu.auth0.com (issuer is https://<domain>/)
	Audience string // the API identifier the access token must target
	JWKSURL  string // override; default https://<domain>/.well-known/jwks.json
	Access   *access.Store
}

// Auth0Session verifies Auth0 access tokens (Bearer JWT).
type Auth0Session struct {
	cfg  Auth0Config
	keys *jwksCache
}

// NewAuth0Session builds the adapter.
func NewAuth0Session(cfg Auth0Config) *Auth0Session {
	url := cfg.JWKSURL
	if url == "" && cfg.Domain != "" {
		url = "https://" + strings.TrimSuffix(cfg.Domain, "/") + "/.well-known/jwks.json"
	}
	return &Auth0Session{cfg: cfg, keys: &jwksCache{url: url, client: &http.Client{Timeout: 5 * time.Second}}}
}

// Enabled reports whether Auth0 verification is configured.
func (s *Auth0Session) Enabled() bool { return s.cfg.Domain != "" && s.cfg.Access != nil }

// Authenticate verifies the token and checks admin membership. The row must
// exist in admins (seeded or created by an operator); auth0_sub is stored on
// it so the next login maps back to the same row.
func (s *Auth0Session) Authenticate(c fiber.Ctx) (Admin, error) {
	raw, ok := strings.CutPrefix(c.Get("Authorization"), "Bearer ")
	if !ok || strings.Count(raw, ".") != 2 {
		return Admin{}, ErrUnauthorizedAdmin
	}
	claims, err := s.verify(c.Context(), raw)
	if err != nil {
		return Admin{}, ErrUnauthorizedAdmin
	}
	sub, _ := claims["sub"].(string)
	email, _ := claims["email"].(string)
	if sub == "" {
		return Admin{}, ErrUnauthorizedAdmin
	}
	a, err := s.cfg.Access.GetAdminByEmail(c.Context(), email)
	if err != nil {
		return Admin{}, ErrForbiddenAdmin
	}
	if a.Auth0Sub != nil && *a.Auth0Sub != sub {
		return Admin{}, ErrForbiddenAdmin
	}
	if a.Auth0Sub == nil {
		if err := s.cfg.Access.LinkAuth0(c.Context(), a.ID, sub); err != nil {
			return Admin{}, ErrUnauthorizedAdmin
		}
	}
	return Admin{Subject: sub, Email: email, ID: a.ID, MustChangePassword: a.MustChangePassword}, nil
}

// CookieSession authenticates the goga_session cookie (HMAC-signed admin id
// + expiry). Password-primary console login (ADR-6).
type CookieSession struct {
	access *access.Store
	secret []byte
}

// NewCookieSession builds the cookie verifier.
func NewCookieSession(store *access.Store, secret []byte) *CookieSession {
	return &CookieSession{access: store, secret: secret}
}

// Session token: <adminID>.<unixExpiry>.<hmac(sha256, secret)> over the first
// two fields. Compact, stateless; revocation = TTL 12 h.
type sessionClaims struct {
	ID    int64
	Exp   int64
	First bool // first-login scope: only auth/password allowed
}

func signPayload(secret []byte, payload string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func encodeSession(secret []byte, cl sessionClaims) string {
	payload := strconv.FormatInt(cl.ID, 10) + "." + strconv.FormatInt(cl.Exp, 10) + "." + boolStr(cl.First)
	return payload + "." + signPayload(secret, payload)
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func decodeSession(secret []byte, token string) (sessionClaims, error) {
	var cl sessionClaims
	parts := strings.Split(token, ".")
	if len(parts) != 4 {
		return cl, errors.New("session: bad shape")
	}
	payload := parts[0] + "." + parts[1] + "." + parts[2]
	if !hmac.Equal([]byte(signPayload(secret, payload)), []byte(parts[3])) {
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
	cl.First = parts[2] == "1"
	return cl, nil
}

// SessionCookieName is the console session cookie.
const SessionCookieName = "goga_session"

// SessionTTL is how long a full session lives.
const SessionTTL = 12 * time.Hour

// Issue writes the session cookie for the admin.
func Issue(c fiber.Ctx, secret []byte, a access.Admin) {
	first := a.MustChangePassword || a.PasswordHash == nil
	token := encodeSession(secret, sessionClaims{ID: a.ID, Exp: time.Now().Add(SessionTTL).Unix(), First: first})
	c.Cookie(&fiber.Cookie{
		Name: SessionCookieName, Value: token, Path: "/",
		HTTPOnly: true, SameSite: "Strict", MaxAge: int(SessionTTL.Seconds()),
	})
}

// Clear drops the session cookie.
func Clear(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{Name: SessionCookieName, Value: "", Path: "/", HTTPOnly: true, SameSite: "Strict", MaxAge: -1})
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
	a, err := s.access.GetAdmin(c.Context(), cl.ID)
	if err != nil {
		return Admin{}, ErrUnauthorizedAdmin
	}
	first := a.MustChangePassword || a.PasswordHash == nil
	if first != cl.First {
		// Row state changed since issue; re-derive scope from the row.
		return Admin{}, ErrUnauthorizedAdmin
	}
	return Admin{ID: a.ID, Email: a.Email, Subject: "local", MustChangePassword: first}, nil
}

// verify checks header alg/kid, signature, exp/nbf, iss and aud.
func (s *Auth0Session) verify(ctx context.Context, raw string) (map[string]any, error) {
	parts := strings.Split(raw, ".")
	header, err := decodeJSON(parts[0])
	if err != nil {
		return nil, err
	}
	if header["alg"] != "RS256" {
		return nil, errors.New("auth0: alg must be RS256")
	}
	kid, _ := header["kid"].(string)
	key, err := s.keys.key(ctx, kid)
	if err != nil {
		return nil, err
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return nil, fmt.Errorf("auth0: signature: %w", err)
	}

	claims, err := decodeJSON(parts[1])
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	if exp, ok := claims["exp"].(float64); !ok || int64(exp) <= now {
		return nil, errors.New("auth0: token expired")
	}
	if nbf, ok := claims["nbf"].(float64); ok && int64(nbf) > now {
		return nil, errors.New("auth0: token not yet valid")
	}
	if iss, _ := claims["iss"].(string); iss != "https://"+strings.TrimSuffix(s.cfg.Domain, "/")+"/" {
		return nil, errors.New("auth0: wrong issuer")
	}
	if !audienceMatches(claims["aud"], s.cfg.Audience) {
		return nil, errors.New("auth0: wrong audience")
	}
	return claims, nil
}

func audienceMatches(aud any, want string) bool {
	switch v := aud.(type) {
	case string:
		return v == want
	case []any:
		for _, a := range v {
			if s, _ := a.(string); s == want {
				return true
			}
		}
	}
	return false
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

// jwksCache fetches the tenant keys, refreshing on unknown kid and at most
// once per minute (a rotated key is picked up without hammering the tenant).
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
		return nil, errors.New("auth0: unknown kid")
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
	return nil, errors.New("auth0: unknown kid")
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
		return fmt.Errorf("auth0: jwks status %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kty, Kid, N, E, Alg string
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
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
