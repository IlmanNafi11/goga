# F0 Console page

The web console a browser loads. Source: `cmd/goga/main.go` (routes),
`internal/console/pages.go`, `internal/console/ui/src/**` (React + Vite +
Tailwind + shadcn/ui source; built output is embedded from
`internal/console/static/{index.html,assets/}`).

## Sub-features

- `GET /admin` and `GET /admin/`: the embedded page, `text/html`, 200. Public
  on purpose: it holds no data, its `fetch` calls to `/admin/api` enforce the
  session.
- `GET /admin/*` (catch-all in `cmd/goga/main.go`): SPA deep links
  (`/admin/providers`, `/admin/routing-rules`, `/admin/virtual-keys`,
  `/admin/logs`, `/admin/login`) serve the same `index.html`. A path whose last
  segment contains a dot (e.g. `/admin/console.go`, `/admin/nope.html`) is 404
  (`internal/console/pages.go` `UI.Page`).
- `GET /admin/static/*`: the hashed Vite bundles referenced by the built
  `index.html` (`/admin/static/assets/index-<hash>.js`,
  `/admin/static/assets/index-<hash>.css`, Geist `.woff2` fonts),
  `Cache-Control: no-cache`. A missing file or path traversal
  (`/admin/static/../console.go`) is 404.
- Page shell (all inside `internal/console/ui/src/**`):
  - Sign in screen at `/admin/login` (`pages/SignIn.tsx`): **Continue with
    Google** anchor (`href="/admin/api/auth/google"`), optional
    `?reason=expired` banner ("Your session has expired. Sign in again to
    continue.") and `?error=<code>` alert copy.
  - Authenticated shell (`layouts/AppShell.tsx`): five fixed destinations —
    **Dashboard** (`/`), **Providers** (`/providers`), **Routing rules**
    (`/routing-rules`), **Virtual keys** (`/virtual-keys`), **Logs**
    (`/logs`) — plus theme menu (Light/Dark/System) and account menu
    (Sign out → `POST /admin/api/auth/logout`).
  - Screens: Dashboard (4 stat cards + recent requests table), Providers
    (provider list/detail, enabled switches, keys table, add/edit/delete),
    Routing rules (explicit coming-from-backend empty state + disabled dialog;
    no Go endpoint), Virtual keys (user list + API key issue/list/revoke and
    publish-once secret block; scope/rate-limit/allowed-IP fields disabled
    coming-from-backend), Logs (Status/Time range filters, table, detail
    sheet).
- No token/key prompt, no `auth0_sub` field (ADR-6), and no password form
  (ADR-7).

## How to get to it (user POV)

Open `http://127.0.0.1:<port>/admin/` in a browser.

## Driving it with the harness

`.verify/drives/f0-page.sh`:

```sh
U=http://127.0.0.1:<port>
curl -s -D hdr -o page.html $U/admin/                 # 200 text/html
curl -s -o /dev/null -w '%{http_code}' $U/admin       # 200 (no trailing slash)
for p in providers routing-rules virtual-keys logs login; do
  curl -s -o /dev/null -w '%{http_code}' $U/admin/$p   # 200 (SPA deep link)
done
curl -s -o app.js $U$(grep -o '/admin/static/[^"]*\.js' page.html | head -1)   # 200
curl -s -o style.css $U$(grep -o '/admin/static/[^"]*\.css' page.html | head -1) # 200
# hashed asset names change on every UI rebuild: read them from page.html, never hardcode.
curl -s --path-as-is -o /dev/null -w '%{http_code}' $U/admin/static/../console.go  # 404
```

Stable handles (source: `internal/console/ui/src/**`, built into the bundle):

- mount: `id="root"` in `internal/console/static/index.html`.
- auth flow: `Sign in to Goga`, `Continue with Google`, `href="/admin/api/auth/google"`,
  `Your session has expired. Sign in again to continue.`, `/admin/login?reason=expired`.
- shell destinations: `Dashboard`, `Providers`, `Routing rules`, `Virtual keys`,
  `Logs`; account menu `Sign out`.
- page anchors/ids: `#logs-status`, `#logs-range`, `#provider-name`,
  `#provider-base-url`, `#provider-enabled`, `#key-secret`, `#vk-user`,
  `#vk-email`, `#vk-name`, `#vk-expires`, `#vk-ips`, `#rule-id`,
  `#rule-target-provider`, `#rule-target-model`.
- labels/copy checked in the bundle: `Add new provider`, `Refresh models`,
  `Add model`, `Probe`, `Status`, `Time range`, `Reset filters`,
  `Request details`, `Create rule`, `Create virtual key`,
  `Store this key now. It will not be shown again.`, `No routing rules yet.`.
- design tokens in the built CSS: `--color-primary`, `--color-background`,
  `--color-foreground`, `--color-muted-foreground`, `--color-sidebar`, `.dark`.

## Gotchas

- Static assets are referenced absolutely (`/admin/static/assets/...`), so both
  `/admin` and `/admin/` work. Asset filenames are content-hashed and change
  on `bun run build`; extract them from the served `page.html`.
- `--path-as-is` is required for the traversal check: otherwise curl
  normalizes `..` before sending.
- The drive checks that the bundle contains the UI strings and tokens; it does
  not render the page in a browser (no headless browser is part of the harness).
  Rendering behavior is covered by the React source and the Go UI tests in
  `internal/console/ui_test.go`.
- The page is not the proof of the API: every action goes through
  `/admin/api`, driven by F1-F6.
