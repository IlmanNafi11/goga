# CI/CD — Goga

Decisions: [ADR-14](decisions/ADR-14-branch-gated-ci-ghcr.md). The gate is always
`scripts/verify.sh` — the same command run on a laptop (`make verify` runs the
static part only).

## Pipeline

| Trigger | Workflow | What runs |
|---|---|---|
| push `dev` | `ci.yml` | job `Verify`: Go 1.27 (from `go.mod`), Bun 1.5.0, `bun install --frozen-lockfile --ignore-scripts`, `./scripts/verify.sh` |
| PR into `staging` | `ci.yml` | same |
| PR into `main` | `ci.yml` | same |
| push `staging` | `publish.yml` | `ci.yml` (reusable) → build linux/amd64 → `.verify/docker-smoke.sh` → push multi-arch to GHCR `beta`, `sha-<7>` |
| push `main` | `publish.yml` | `ci.yml` (reusable) → same smoke → push multi-arch to GHCR `stable`, `latest`, `sha-<7>` |

`dev` never publishes. Other branches and other PR targets do not trigger
anything. A ref that is neither `staging` nor `main` fails the publish job
before building.

## Images (GHCR)

```sh
docker pull ghcr.io/ilmannafi11/goga:stable   # from main
docker pull ghcr.io/ilmannafi11/goga:latest   # alias of stable
docker pull ghcr.io/ilmannafi11/goga:beta     # from staging
docker pull ghcr.io/ilmannafi11/goga:sha-<7>  # immutable, per publish
```

Platforms: `linux/amd64`, `linux/arm64` (one manifest). Run as before:

```sh
docker run --rm -d -p 8080:8080 \
  -e GOGA_SECRET_KEY=$(openssl rand -hex 32) \
  -e GOOGLE_CLIENT_ID=... -e GOOGLE_CLIENT_SECRET=... \
  -e GOOGLE_REDIRECT_URI=http://localhost:8080/admin/api/auth/callback \
  -v goga-data:/data ghcr.io/ilmannafi11/goga:stable
```

Rollback: run `ghcr.io/ilmannafi11/goga:sha-<previous>`; data on the volume is
untouched (schema changes are additive with `.bak-<version>` backup).

## GitHub settings — owner handoff (one-time, in the repo UI)

These cannot be set from repo files; do them once.

1. **Protect `main` and `staging`**
   Settings → Branches → Add branch protection rule (or Ruleset targeting both):
   - Require a pull request before merging: **on**, required approvals: **1**
   - Require status checks to pass: **on**, add check **`Verify`** (it appears
     after the first PR run; mark "Require branches to be up to date" on)
   - Do not allow bypassing the above settings: **on**
   - Allow force pushes: **off**; Allow deletions: **off**
   - Restrict direct pushes: **on** (or block direct pushes via the rule above)
2. **Allow the PR flow dev → staging → main**
   Setting: only `dev` PRs are expected; merge the PR (squash or merge commit,
   repo default) so the staging/main push triggers `publish.yml`.
3. **Actions permissions**
   Settings → Actions → General → Workflow permissions: **Read and write
   permissions** is not needed (publish scopes `packages: write` on its job
   with the repo token). Leave fork PRs needing approval (default).
4. **Packages visibility (first publish)**
   After the first successful `publish.yml` run, open the package `goga` under
   the repo → Package settings → Change visibility → **Public** (so anonymous
   `docker pull` works).
5. **Branch protection is the only thing that blocks merge.** The `Verify` check
   name comes from the job `verify` in `ci.yml` (display name `Verify`).

## What the owner can do without repo access to verify

- Push to `dev` → run `CI` green.
- Open PR `dev` → `staging` → `Verify` green; merge → `Publish image` runs
  `Verify`, smoke, then appears at `ghcr.io/ilmannafi11/goga:beta`.
- Open PR `staging` → `main` → `Verify` green; merge → `stable`/`latest` move.

## Reproduce locally

```sh
./scripts/verify.sh                                  # the gate
docker buildx build --platform linux/amd64,linux/arm64 -t goga:multi .
docker buildx build --platform linux/amd64 --load -t goga:smoke .
IMG=goga:smoke .verify/docker-smoke.sh local
docker run --rm -v "$PWD:/repo" -w /repo rhysd/actionlint:latest \
  .github/workflows/ci.yml .github/workflows/publish.yml
```
