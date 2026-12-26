# 2. Validate API keys locally in the hot path; use Auth0 only for the admin console

- Status: accepted
- Date: 2026-12-21
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [domain.md](../../domain.md), [contracts.md](../../contracts.md), [data.md](../../data.md), [ADR-7](ADR-7-google-signin-only.md)
- Note: the Auth0-for-admin-console part is superseded by [ADR-7](ADR-7-google-signin-only.md) (2026-12-26) — the admin console uses direct Google sign-in and the Auth0 adapter is removed; local API key validation for clients is unchanged.

## Context

Clients (opencode, claude code, codex) authenticate to Goga with a Goga-issued API key on every request. Admin identity uses Auth0 (email + password, reset password via link) on the free tier. Goga's rank-1 quality goal is proxy latency overhead p99 ≤ 50 ms, and the owner accepted an explicit failure mode in which Auth0 being down makes the console unusable while proxy traffic continues. Peak volume is ~70 rps. API keys have expiry dates and can be revoked. Quality scenarios and constraints are in `quality-attributes.md` and `constraints.md`.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. Local hash-lookup validation in Access | Hot path resolves `Authorization: Bearer <apikey>` against `api_keys.key_hash` in SQLite; Auth0 only gates the admin console | Must implement revocation/expiry checks and key issuance ourselves | DB unavailable → 503 `apikey_store_unavailable`; hot path depends on SQLite availability | Medium — changing auth strategy touches every request path and data rows |
| B. Validate API keys through Auth0 introspection | Every client request calls Auth0 to check the token | Network round trip on the hot path, Auth0 rate limits on free tier | Adds latency and couples client traffic to an external free-tier service | Medium — same |
| C. Stateless signed API keys (JWT/HMAC) verified without storage | Key carries user id and expiry, validated with a local secret | Revocation needs a denylist or short expiry; key format couples Goga to signing scheme | Leaked key usable until expiry unless denylist is checked anyway | Medium |

## Decision

Gateway Proxy authenticates each client request by calling `Access.ValidateAPIKey`, which hashes the presented key and looks it up in the local `api_keys` table, enforcing `status` and `expires_at`; Auth0 is used only by Admin Console for admin login and password reset, and no Auth0 call sits in the client request path.

## Consequences

- Easier: p99 overhead budget stays achievable without an external call; when Auth0 is down, proxy traffic and existing admin sessions' API calls keep working; key revocation is immediate via local row status.
- Harder: Goga owns key generation, hashing, expiry and revocation logic and its tests; admin account list is bounded by the Auth0 free-tier MAU; password-reset flow depends on Auth0 availability.
- Forbidden: calling Auth0 from `internal/proxy` or `internal/access` hot path; storing plaintext API keys; adding a second identity provider for clients.
- Must be checked at: `contracts.md` O2 (failure codes `invalid_api_key`/`api_key_expired`/`apikey_store_unavailable`); `scripts/arch-check.sh` R3 (only proxy/console import Access); `scripts/contract-check.sh` (error shape); integration tests with clock past `expires_at`; Auth0 session/mapping lives only in `internal/console` (arch-check R1/R3).

## Rejected options

- B. Auth0 introspection — per-request external call violates the latency budget and puts a free-tier service on the hot path.
- C. Stateless signed keys — revocation is a stated requirement (immediate reject after admin revoke), and a denylist lookup brings back the same local storage dependency plus signing complexity.
