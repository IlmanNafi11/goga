# 14. Branch-gated CI on the dev → staging → main flow and GHCR images per channel
- Status: accepted
- Date: 2027-01-02
- Deciders: pemilik repo (solo)
- Related: [fitness.md](../../fitness.md), [ci-cd.md](../../ci-cd.md), [constraints.md](../../constraints.md), [ADR-1](ADR-1-sqlite-single-binary.md), [ADR-13](ADR-13-boundary-hardening-v16.md)
## Context
CI ran `.github/workflows/ci.yml` on every push to every branch and on every pull request, and ran only the three fitness scripts plus a reset-periods grep — not the full gate (`scripts/verify.sh`) the README calls the one proof. The image was built locally only (`docker build -t goga .`); there was no registry, so every user built on their own machine. The branch policy (main and staging protected; dev → PR → staging → PR → main, all checks green before merge) existed only as an owner intention; the repo had no workflow shaped for it and the Dockerfile build stage could not cross-compile, so an arm64 image was impossible.

Constraints ([constraints.md](../../constraints.md)): solo maintainer, 10 h/week; single binary + docker; no paid services (GHCR is free for public packages); the one gate is `scripts/verify.sh` and must stay runnable on a laptop.
## Options
| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. One verify job per trigger + publish workflow (this ADR) | `ci.yml` triggers on push `dev` and PR into `staging`/`main`; the single `Verify` job installs Go (from `go.mod`), Bun 1.5.0 and runs `scripts/verify.sh` unchanged. `publish.yml` runs on push `staging`/`main`: calls `ci.yml` as a reusable workflow, builds amd64 image, runs `.verify/docker-smoke.sh` against the real container, then pushes the multi-arch manifest to GHCR. Tags: `beta` + `sha-<7>` (staging), `stable` + `latest` + `sha-<7>` (main). Dockerfile builds on `$BUILDPLATFORM` and cross-compiles with `GOOS=$TARGETOS GOARCH=$TARGETARCH` | One workflow file to maintain; image smoke adds ~1–2 min to a publish run | Layout stage depends on runner Chromium at `/usr/bin/chromium`; if the runner image changes path, the stage fails visibly (no silent skip) | High — files are additive; revert restores the old trigger |
| B. Split jobs (lint / ui / go test / smoke parallel) | Faster wall clock per run | More YAML, drift between what CI runs and what `verify.sh` runs | Two ways to run the gate; a stage can be missing from one | Medium |
| C. Publish from tags only (`v*`) | Explicit version tags | dev/staging release flow needs manual tagging; no beta channel from staging | Beta image lags staging; a tag can point at an untested commit unless the workflow re-verifies | Medium |
| D. Keep local builds, document only | No workflow work | Users still build locally; the CI issue stays open | None fixed | — |
## Decision
1. **Triggers are the branch policy.** `ci.yml` runs on `push` to `dev`, `pull_request` into `staging` or `main`, and `workflow_call`. Nothing else triggers it. `staging` and `main` accept changes only through a PR from `dev` (owner enforces in GitHub settings; see `ci-cd.md`). PRs from other branches are not gated and not merged.
2. **One job, one command.** Job `Verify` sets up Go 1.27 (from `go.mod`, latest patch), Bun 1.5.0, installs UI deps with `bun install --frozen-lockfile --ignore-scripts`, then runs `./scripts/verify.sh` — the same command as on a laptop. No stage is re-implemented in YAML. The check name to require in branch protection is `Verify`.
3. **Publish after the gate.** `publish.yml` runs on push `staging` or `main`. It calls `ci.yml` as a reusable workflow first; the image job depends on it. The amd64 image is built and loaded locally, then `.verify/docker-smoke.sh` drives it (fresh DB, stub Google login, provider, chat, kill -9, restart on the same volume). Only after that does the multi-arch (`linux/amd64,linux/arm64`) image push to `ghcr.io/<owner>/goga`.
4. **Tags by branch only.** Staging → `beta`, `sha-<7>`. Main → `stable`, `latest`, `sha-<7>`. A ref that is neither fails the job; `workflow_call` and manual dispatch cannot publish. `sha-<7>` is the immutable rollback tag.
5. **Dockerfile cross-compiles.** Build stage is `FROM --platform=$BUILDPLATFORM golang:1.27`, emits `GOOS=$TARGETOS GOARCH=$TARGETARCH` (CGO off, static). Runtime stage unchanged (distroless nonroot).
6. **Credentials.** Publish logs in to GHCR with the workflow's own `GITHUB_TOKEN` (`packages: write` scoped to the image job, `contents: read` top-level); no secret appears in a workflow file.
## Consequences
- Easier: every push to dev and PR into staging/main runs the full gate, not a subset; an image exists only after `verify.sh` and the container smoke pass; users `docker pull` instead of building; `sha-<7>` gives a tagged rollback.
- Harder: the UI layout stage needs `/usr/bin/chromium` on the runner (the runner image ships it as a symlink; if not, `ui-layout-check.sh` fails the job rather than skipping — `verify.sh` only skips when bun/playwright/chromium are all missing its precondition, so on CI install fails loudly); the publish run costs two image builds (smoke amd64 + multi-arch push) cached by `type=gha`.
- Forbidden: publishing from `dev`; publishing an image from a commit that failed the gate; a CI command that differs from `scripts/verify.sh`; a static credential in the workflow.
- Must be checked at: `.github/workflows/ci.yml`, `.github/workflows/publish.yml` (`actionlint` exits 0); `Dockerfile` (`docker buildx build --platform linux/amd64,linux/arm64` exits 0; `.verify/docker-smoke.sh` passes against `goga:smoke`); `./scripts/verify.sh`; GitHub branch protection settings set by the owner (`ci-cd.md`).
## Rejected options
- B. Split jobs — rejected: the one-gate rule is the point; parallelizing re-creates the "two definitions of the gate" problem.
- C. Publish on `v*` tags — rejected: the flow is branch-based (beta from staging, stable from main); tags add a manual step and an extra way to ship an unverified commit.
- D. Document local builds only — rejected: leaves the issue open and keeps the arm64 gap.
## Assumptions
- A1: Branch protection (required check `Verify`, one approval, no force-push, no direct push on `main`/`staging`) is set by the owner in GitHub — the repo files cannot enforce it. Steps are in `docs/architecture/ci-cd.md`.
- A2: `GHCR` package is created on first push; the workflow's `GITHUB_TOKEN` has package write permission because the repo is the package owner. Public packages are free.
- A3: Ubuntu runner image provides `/usr/bin/chromium`; `playwright-core` remains a devDependency so no browser download step is needed.
- A4: `stable`/`latest` images are not GitHub Releases; no release artifacts are produced by this workflow (binaries are built inside the image).
