# 4. Evolve the /v1 OpenAI surface and admin API additively, with no version header in v1

- Status: accepted
- Date: 2026-12-21
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [contracts.md](../../contracts.md), [quality-attributes.md](../../quality-attributes.md)

## Context

Clients are third-party coding tools that speak the OpenAI chat completions API; Goga cannot ask them to change. There are no production consumers yet (empty repo, no releases). Each admin operation is internal to the single binary. The single binary deploys both sides together, so internal Go interfaces need no wire versioning. The repo already fixed an error envelope with `request_id` and machine `code`, and classified three real changes under the breaking-change test (`contracts.md`). The constraint "Permukaan API untuk client harus OpenAI-compatible apa adanya" forbids changing the client. One maintainer, unknown infra budget, low volume.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. Additive-only, no version number | New optional request fields and new response fields only; never rename/remove/retype an existing field; breaking change means new path (`/v2`) | Needs discipline and the contract check to catch renames | A strict consumer could choke on unknown response fields; no version tag to distinguish behavior | Easy for additive changes; hard for a breaking one (new path costs support) |
| B. URL version from day one (`/v1` and `/v2` parallel) | Ship a version prefix and keep old path alive on breaking changes | Two versions to run and test, documentation and discovery per version | Sings support cost before the first external change; does not prevent drift inside a version | Medium — two code paths and routing |
| C. Consumer-driven contract tests across teams | Each client team writes a contract test both sides run in CI | Needs external teams and shared CI | No external consumers exist yet; overhead now for hypothetical teams | Easy |

## Decision

Goga evolves `/v1` and `/admin/api` additively without a version header: consumers must ignore unknown JSON fields, producers never reuse a field name with a new meaning, and any change that makes a correct consumer stop working is a breaking change that must ship as a new path (`/v2`) while the old path stays alive for at least 90 days; internal Go interfaces change in lockstep because both sides deploy in the same binary.

## Consequences

- Easier: first release and incremental changes ship without version bookkeeping; the contract check enforces the rule mechanically; the OpenAI-compatible surface matches what clients already parse.
- Harder: a genuinely breaking change pays for a parallel path plus a 90-day deprecation window; every response field addition must be safe for strict parsers; the discovery step for unknown consumers relies on `user_agent` in the 1-day `request_log`.
- Forbidden: removing or renaming a response field in `/v1`; making an optional field required; reusing a field name with new meaning; adding a new error code without treating it as breaking for exhaustive callers; using `DisallowUnknownFields` in Goga's own JSON decoding of provider/client responses.
- Must be checked at: `contracts.md` "Aturan perubahan (breaking change)" and the classified past changes; `scripts/contract-check.sh` fails on field rename in producer examples; O1 consumer discovery row (distinct `user_agent` in `request_log`); `scripts/contract-check.sh` validates every JSON block.

## Rejected options

- B. URL version from day one — adds two deployable paths before there is any consumer or breaking change to justify them, and still needs the same additive discipline inside a version.
- C. Consumer-driven contract tests — no external teams or shared CI exist for a solo maintainer; the local contract check covers the known examples we control.
