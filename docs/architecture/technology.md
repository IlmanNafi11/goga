# Technology — admin sign-in for Goga

Decision record: [ADR-7](decisions/ADR-7-google-signin-only.md). Constraint source: [constraints.md](constraints.md). Quality source: [quality-attributes.md](quality-attributes.md). Chosen candidate: **direct Google OAuth/OIDC with Goga's own client**.

## Job statement

Let the single Goga admin (an operator with a Google account) sign in to the admin console at `/admin/` with Google, inside the existing single Go binary and a single SQLite file, with no extra service to run and no password stored by Goga — and keep the client `/v1` API key path untouched.

## Criteria (written before scoring, weights sum to 100)

| Criterion | Weight | Source | What a good score means |
|---|---|---|---|
| Fit for the job | 25 | `constraints.md` (OpenAI-compatible client surface unchanged; Go + Fiber + SQLite single binary); ADR-7 owner request "direct google auth" | Google-only sign-in works with Goga's own Go code, no separate identity service to deploy, no password form in the console |
| Operational load | 20 | `constraints.md` (satu maintainer, 10 jam/minggu); `quality-attributes.md` rank 5 (0 langkah operasi manual rutin) | Nobody has to maintain a tenant, renew a subscription, or rotate credentials outside Goga beyond one OAuth client |
| Cost at current and 3x volume | 20 | `constraints.md` (semua dependency open-source + gratis; free tier only); owner decision 2026-12-26 | US$0 licence at 1 admin and at 3x (3 admins), no paid tier needed |
| Security posture | 15 | `quality-attributes.md` rank 3 (unauth ditolak 100%, tidak ada key bocor); ADR-6 (no unauthenticated credential-mint) | Google verifies the human; Goga verifies the ID token (issuer, audience, expiry, nonce) and an allowlist; Goga still owns only the session cookie |
| Maintainability / code surface | 10 | `constraints.md` (solo maintainer); `building-blocks.md` (Admin Console owns auth adapters) | Fewest moving parts in Go: standard library `crypto/rsa`/`encoding/json` for JWKS, no vendor SDK |
| Exit cost / lock-in | 10 | `quality-attributes.md` maintainability; `constraints.md` | Admin allowlist and sessions stay in SQLite; swapping Google for something else touches only `internal/console` |

## Candidates

- **A. Direct Google OAuth/OIDC with Goga's own OAuth client** — `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URI`; Authorization Code + PKCE to `https://accounts.google.com/o/oauth2/v2/auth`, token exchange at `https://oauth2.googleapis.com/token`, ID token verified (RS256) against JWKS `https://www.googleapis.com/oauth2/v3/certs`; allowlist in `admins`; session stays Goga's `goga_session` cookie.
- **B. Auth0 as a generic OIDC broker in front of Google** — Auth0 tenant with a Google social connection; Goga verifies Auth0's token (current optional adapter).
- **C. Firebase Authentication (Google provider)** — Firebase project and web SDK in the console; Goga verifies Firebase ID tokens against Firebase JWKS.
- **Boring option: Auth0 broker (B)** — the identity service already present in the repo's v2 code (`AUTH0_DOMAIN`, `AUTH0_AUDIENCE`, `Auth0Session` in `internal/console/auth.go`). It wins ties per the technology-selection rule, so the others must beat it on the weighted score, not on taste.

## Scoring table

Scores 1–5 (5 best). Weighted total = sum(weight × score) / 5, max 100.

| Criterion | Weight | A. Direct Google OIDC | B. Auth0 broker (boring) | C. Firebase Auth | Evidence |
|---|---|---|---|---|---|
| Fit for the job | 25 | 5 | 4 | 4 | A: Google authorization, token and JWKS endpoints are plain HTTP called from `internal/console` (`docs/architecture/plan.md` W5); B: adds a second login hop and tenant configuration outside the repo (`docs/architecture/decisions/ADR-2-local-apikey-auth-auth0-admin-only.md`, `constraints.md`); C: needs a Firebase project and client config in the console UI (`docs/architecture/plan.md` W8 sign-in page) |
| Operational load | 20 | 5 | 3 | 3 | A: one Google Cloud OAuth client to create once, `README.md` already documents deploying with env only; B: Auth0 tenant + Google connection + its free-tier limits (existing `docs/architecture/decisions/ADR-6-admin-local-auth-no-bootstrap.md` rejected Auth0-only for this reason); C: Firebase project + SDK config to keep current |
| Cost at current and 3x volume | 20 | 5 | 5 | 5 | All US$0 for 1–3 admins: Google OAuth for sign-in is free (`https://developers.google.com/identity/protocols/oauth2`), Auth0 free tier (`https://auth0.com/pricing`), Firebase Auth free tier for Google sign-in (`https://firebase.google.com/pricing`) |
| Security posture | 15 | 5 | 4 | 4 | A: Google owns credentials/2FA/recovery; Goga verifies RS256 ID token against Google JWKS and checks email against the `admins` allowlist, issues its own HMAC cookie (W5); B: adds a third party in the trust chain; C: adds Firebase project credentials alongside Google's |
| Maintainability / code surface | 10 | 4 | 3 | 2 | A: Go stdlib for JWT/JWKS, ~3 handler paths in `internal/console/auth.go`; B: existing JWKS cache + Auth0 config to keep; C: adds JS SDK and Firebase config to the embedded frontend |
| Exit cost / lock-in | 10 | 5 | 4 | 3 | A/B/C: `admins` allowlist and `goga_session` are Goga-owned in SQLite (`docs/architecture/data.md`); C additionally embeds the SDK in the UI bundle |
| **Weighted total** | 100 | **95.0** | **75.0** | **72.0** | (A: 5·25+5·20+5·20+5·15+4·10+5·10 = 475/5; B: 4·25+3·20+5·20+4·15+3·10+4·10 = 375/5; C: 4·25+3·20+5·20+4·15+2·10+3·10 = 360/5) |

- **What won:** A (direct Google OIDC), by 20 points over the boring option B, driven by fit (owner asked for direct Google sign-in, `tasks/plan.md` §Routing v3) and operational load (no Auth0 tenant to maintain, no Firebase SDK).
- **What would flip it:** if Google OAuth client secret management or the redirect-URI setup became impossible in the deployment environment, B would win because it keeps the Google client inside a hosted tenant; or if a non-Google IdP were later required, B (broker) or a generic OIDC option would score higher on fit.
- **Scores in the noise?** No: the gap on fit and operational load is a criterion-level gap, not a tie; the owner also decided directly for on 2026-12-26 (`docs/architecture/decisions/ADR-7-google-signin-only.md`).

## Five-year cost (US$)

Assumptions: 1 owner, 1–3 admins, self-hosted single instance, values from public pricing pages above as of 2026-12-26.

| Item | Unit price | Volume | 5-year cost |
|---|---|---|---|
| Licence — A direct Google OIDC | US$0 | 1 OAuth client, 1–3 admins | US$0 |
| Licence — B Auth0 broker | US$0 on free tier | 1–3 MAU (free tier supports far more) | US$0 |
| Licence — C Firebase Auth | US$0 for Google provider | 1–3 admins | US$0 |
| Hosting | existing single container | 1 instance | US$0 incremental |
| Build and maintain A | ~2–4 h one-time + ~1 h/year | solo maintainer at 10 h/week | ~0.25–0.4 person-month |
| Build and maintain B (boring) | ~1 h one-time (adapter exists) + ~1 h/year tenant upkeep | solo maintainer | ~0.2–0.3 person-month |
| Build and maintain C | ~4–6 h one-time (project + SDK) + ~1 h/year | solo maintainer | ~0.3–0.5 person-month |
| Exit / migration cost | A: ~2–4 h in `internal/console` only; B: ~2–4 h; C: ~4–8 h including UI bundle | — | — |

The licence cost is US$0 for all three; the deciding cost is maintainer time and the number of moving parts. The chosen option (A) has no recurring vendor relationship.

## Exit path

- **Data that leaves:** nothing outside Goga except the Google OAuth client registration. `admins` (email + `google_sub`), `goga_session` cookies and all console data stay in `goga.db`; no Google user data is stored beyond the subject and email already allowlisted.
- **How to leave:** keep `admins.email`; drop the Google endpoints in `internal/console/auth.go`, point the sign-in screen at another IdP adapter (Auth0, another OIDC provider) implementing the same session interface in `internal/console/console.go`; delete `GOOGLE_CLIENT_ID`/`GOOGLE_CLIENT_SECRET`/`GOOGLE_REDIRECT_URI` from env; revoke the OAuth client in Google Cloud Console.
- **Cost:** ~0.5–1 day of solo maintainer work, confined to `internal/console` (arch-check R1/R3 keeps the adapter isolated there).

## Decision

Use direct Google OAuth 2.0 / OIDC (Authorization Code + PKCE) with Goga's own client; record in [ADR-7](decisions/ADR-7-google-signin-only.md). Auth0 is removed from the admin path; client API key validation stays local ([ADR-2](decisions/ADR-2-local-apikey-auth-auth0-admin-only.md)).
