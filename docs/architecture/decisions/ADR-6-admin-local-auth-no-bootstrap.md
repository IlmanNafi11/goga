# 6. Admin identity: local password auth with seeded admin; users carry no IdP identity; no bootstrap route

- Status: superseded by ADR-7
- Date: 2026-12-21
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [domain.md](../../domain.md), [contracts.md](../../contracts.md), [data.md](../../data.md), [ADR-2](ADR-2-local-apikey-auth-auth0-admin-only.md), [ADR-4](ADR-4-additive-contract-evolution.md)

## Context

Three defects in the shipped v1 concept, raised by the owner 2026-12-21 after exercising the beta:

1. `POST /admin/api/bootstrap` minted an admin API key to anyone when `GOGA_BOOTSTRAP_ADMIN` was set and the users table was empty — an unauthenticated endpoint that mints credentials (observed live on the beta deployment).
2. `users.auth0_sub` conflated two unrelated concepts: the console operator (admin) and the metered customer (user). Users are bookkeeping rows the admin creates; they never log in and must not require an identity-provider subject.
3. The console had no real login page: the browser prompt asked the operator to paste an Auth0 bearer token or a Goga API key — an API key must never be a console credential.

The owner's direction: only authenticated admins reach the console; admins are seeded once at deployment (email via env, skip if present); each admin sets their password at first login before anything else; users carry no `auth0_sub`; API keys are issued explicitly from a user's detail page, never from bootstrap.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. Seeded local admin + password (bcrypt) + first-login set-password; drop `users.auth0_sub`; delete bootstrap | `admins` rows seeded at startup from env email (skip when present), `must_change_password` flag forces set-password before any other call; session = signed cookie | Password hashing + session cookie + seeding logic to own; Auth0 adapter kept as optional secondary login | Password storage must be right (bcrypt, never logged); cookie session must be httpOnly + SameSite | Medium — new auth flow, but same single table |
| B. Keep Auth0 as the only admin login, seed admin email into Auth0, drop bootstrap and `users.auth0_sub` | Console depends on Auth0 availability for every login | First login depends on Auth0 tenant admin ops outside Goga; password reset depends on Auth0 email deliverability | Owner loses local access when Auth0 is down (rank 1 accepts proxy working, not console being unusable forever) | High — tenant configuration is outside the repo |
| C. Keep bootstrap route, add CSRF/secret header | Same shape as v1 | Extra secret to distribute and rotate | The mint-credentials-when-fresh class of hole stays; owner explicitly rejected this mechanism | Low |

## Decision

Admin console identity moves to the local `admins` table: rows are seeded exactly once at startup from `GOGA_BOOTSTRAP_ADMIN` (email only; existing rows are never touched); a seeded row starts with `must_change_password = 1` and no password hash. Login is `POST /admin/api/auth/login` (email + password, bcrypt compare); a first-login session may only call `POST /admin/api/auth/password` until the password is set. The session is an httpOnly, SameSite=Strict cookie holding a signed token (HMAC with `GOGA_SECRET_KEY`). The Auth0 JWT adapter remains as an optional secondary session when `AUTH0_DOMAIN` is set, but is no longer the primary mechanism. `users.auth0_sub` is dropped — User = customer bookkeeping (email, name, active), no IdP identity. The bootstrap route and `GOGA_BOOTSTRAP_ADMIN`-mints-a-key behavior are deleted; API keys are issued only via `POST /admin/api/users/{user_id}/apikeys` from the console, by an authenticated admin whose password is set.

## Consequences

- Easier: no unauthenticated endpoint can mint anything; first login is a normal UI flow instead of curl + token pasting; user CRUD needs no IdP field; the console works when Auth0 is down (password path is local).
- Harder: Goga owns password hashing, lockout-free login, and cookie sessions (free tier constraint respected: no paid IdP); an operator who loses the seeded admin's password must reset it directly in SQLite or re-seed a fresh admin row (runbook step, rare); `GOGA_SECRET_KEY` now protects both connection secrets and session tokens — rotating it invalidates admin sessions (documented, cheap to re-login).
- Forbidden: any unauthenticated route except `auth/login`, `auth/password` (first-login session only) and `healthz`; storing plaintext passwords; API keys as console credentials; bootstrap-style mint endpoints; putting IdP identity columns on `users`.
- Must be checked at: `contracts.md` O9–O11 + error codes (`invalid_credentials`, `password_required`); `data.md` invariant (password hash only, bcrypt prefix `$2`); `scripts/data-check.sh` (seed/negative inserts); `scripts/arch-check.sh` (R1/R3 unchanged); `tasks/plan.md` v2 units (migrate → seed/auth → API → UI).

## Rejected options

- B. Auth0-only login — first login and password reset depend on tenant availability and email deliverability outside Goga's control; the owner wants the console usable without Auth0.
- C. Bootstrap route with hardening — keeps the unauthenticated credential-mint shape the owner explicitly rejected.
- D. One-time setup token printed at first start — equivalent strength to seeded password flow but requires reading server logs to set up; the env-seeded email + first-login password is simpler and auditable in `admins`.

Changes to existing decisions: [ADR-2](ADR-2-local-apikey-auth-auth0-admin-only.md) stays (local apikey validation for clients; Auth0 only for console) — narrowed by this ADR to: Auth0 is optional for the console, password is primary. [ADR-4](ADR-4-additive-contract-evolution.md) classifies the removals (`bootstrap`, `users.auth0_sub`, `auth0_sub` on user create) as breaking-but-unconsumed (no production consumers yet).
