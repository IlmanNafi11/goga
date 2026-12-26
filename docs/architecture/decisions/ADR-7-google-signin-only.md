# 7. Admin sign-in is direct Google OAuth/OIDC only; no password, no Auth0

- Status: accepted
- Date: 2026-12-26
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [domain.md](../../domain.md), [contracts.md](../../contracts.md), [data.md](../../data.md), [ADR-2](ADR-2-local-apikey-auth-auth0-admin-only.md), [ADR-4](ADR-4-additive-contract-evolution.md), [ADR-6](ADR-6-admin-local-auth-no-bootstrap.md)

## Context

The admin console identity is currently owned by Goga's local `admins` table with an email + bcrypt password and a forced first-login password change ([ADR-6](ADR-6-admin-local-auth-no-bootstrap.md)); Auth0 remains wired as an optional secondary session ([ADR-2](ADR-2-local-apikey-auth-auth0-admin-only.md)). The seeded admin is `GOGA_BOOTSTRAP_ADMIN` (email only), and the session is an httpOnly, SameSite=Strict `goga_session` cookie signed with `GOGA_SECRET_KEY`.

On 2026-12-26 the owner decided the console should stop using email + password and accept only direct Google sign-in ("direct google auth"). Facts that shape the decision:

- The deployment is a single Go binary with SQLite ([ADR-1](ADR-1-sqlite-single-binary.md)); no extra infrastructure is desired.
- Only admins log in to the console; clients keep authenticating with Goga API keys ([ADR-2](ADR-2-local-apikey-auth-auth0-admin-only.md)), which this decision does not touch.
- The admin set is small and controlled by the owner; an allowlist is the existing `admins` table seeded from `GOGA_BOOTSTRAP_ADMIN`.
- The console UI is being rebuilt against the Goga design system; its sign-in screen needs one "Continue with Google" action, no password fields.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. Direct Google OAuth/OIDC with Goga's own client | Goga registers `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` / `GOOGLE_REDIRECT_URI`, runs Authorization Code + PKCE (`/admin/api/auth/google` → `/admin/api/auth/callback`), exchanges the code at Google, verifies the RS256 ID token against Google's JWKS, binds `google_sub` to an allowlisted `admins.email`, and issues Goga's own `goga_session` cookie | Goga owns the OAuth state/nonce/PKCE flow, token exchange and JWKS verification; one Google Cloud Console OAuth client to create | Goga holds the Google client secret; Google outage makes the console unusable (proxy traffic unaffected); JWKS handling must be correct | High — session and allowlist stay local; swapping the IdP touches `internal/console` only |
| B. Auth0 as a generic OIDC broker in front of Google | Admin logs in via Google hosted by Auth0; Goga verifies Auth0's token | Keeps the Auth0 tenant and its configuration; extra IdP hop and tenant admin surface | Console login depends on Auth0 tenant availability and its free-tier limits; two identity providers to configure and keep in sync | Medium — tenant configuration lives outside the repo |
| C. Firebase Authentication (Google provider) | Admin signs in through Firebase SDK; Goga verifies the Firebase ID token against Firebase JWKS | Extra SDK/web dependency and Firebase project configuration; UI must carry Firebase client config | Firebase client SDK becomes part of the console bundle; more moving parts for a single admin login | Medium — Firebase project outside the repo |
| D. Keep password login, add Google as a secondary option | Current ADR-6 flow plus a Google button | Two auth paths to build, test and keep secure; password storage and reset remain | Does not satisfy the owner's "Google only" direction; password surface stays exposed | High |

## Decision

The admin console accepts only direct Google sign-in using Goga's own OAuth client. Goga runs the OAuth 2.0 Authorization Code flow with PKCE: `GET /admin/api/auth/google` creates a signed, 10-minute state (plus nonce and code verifier) and redirects to Google's authorization endpoint; `GET /admin/api/auth/callback` exchanges the code at Google's token endpoint, verifies the returned RS256 ID token (issuer, audience, expiry, nonce) against Google's JWKS, resolves the admin by `email` in the `admins` allowlist (seeded from `GOGA_BOOTSTRAP_ADMIN`, email only), rejects emails not on the allowlist with 403, and binds `google_sub` on first successful login. The session stays Goga's own `goga_session` cookie (httpOnly, SameSite=Strict, HMAC-signed with `GOGA_SECRET_KEY`). `admins` has no password columns: email, optional `google_sub`, timestamps. The Auth0 adapter is removed entirely, including `AUTH0_DOMAIN` and `AUTH0_AUDIENCE`; the password login and set-password routes, and the `password_required` gate, are removed. Client API key authentication is unchanged.

## Consequences

- Easier: no password hashing, reset or first-login flow to own; admin access is governed by an explicit email allowlist plus Google's own account security (2FA, recovery); one sign-in button in the console.
- Harder: Goga must be registered as a Google OAuth client (OAuth consent screen, authorized redirect URI) and must safely hold `GOOGLE_CLIENT_SECRET`; the callback must verify state/nonce/PKCE and the ID token against Google's JWKS; a Google outage or misconfigured redirect URI locks admins out of the console (proxy traffic keeps working).
- Forbidden: password storage or password login routes in `admins`, the console or `pkg/openaiapi`; Auth0 configuration or imports anywhere in the codebase; accepting a Google email that is not in the `admins` allowlist; using an API key as a console credential; storing a plaintext ID token as a session.
- Must be checked at: `contracts.md` O9 (`GET /admin/api/auth/google`) and O10 (`GET /admin/api/auth/callback`), session cookie contract and error codes (`unauthorized_admin`, allowlist rejection); `data.md` + `schema.sql` v3 (`admins` without `password_hash`/`must_change_password`, unique `email`, unique nullable `google_sub`) and `scripts/data-check.sh`; `scripts/arch-check.sh` (Auth0 removed, console-only adapters); `internal/console` tests with a local fake Google server for authorize, token exchange and JWKS; `tasks/plan.md` v3 units W1–W12.

## Rejected options

- B. Auth0 as a generic OIDC broker — the owner asked for direct Google sign-in; Auth0 adds a second identity provider, a tenant to maintain and an availability dependency outside Goga's control for no capability Goga needs.
- C. Firebase Authentication — pulls a Firebase project and client SDK into a single-binary Go console for a login that Google's OAuth endpoints already provide directly.
- D. Password plus Google secondary — leaves the password surface (storage, first-login gate, reset) in place, contrary to the owner's Google-only direction.

Changes to existing decisions: [ADR-6](ADR-6-admin-local-auth-no-bootstrap.md) is superseded by this ADR (admin identity is Google sign-in; no password). [ADR-2](ADR-2-local-apikey-auth-auth0-admin-only.md) keeps local API key validation for clients; its Auth0-for-console part no longer applies — Auth0 is not in the admin path and its adapter is removed. [ADR-4](ADR-4-additive-contract-evolution.md) classifies the removal of password login routes and `password_required` as breaking-but-unconsumed (no production consumers yet).
