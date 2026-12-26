# F0 Console page

The web console a browser loads. Source: `cmd/goga/main.go` (routes),
`internal/console/pages.go`, `internal/console/static/{index.html,app.js,style.css}`.

## Sub-features

- `GET /admin` and `GET /admin/`: the embedded page, `text/html`, 200. Public
  on purpose: it holds no data, its `fetch` calls to `/admin/api` enforce the
  session.
- `GET /admin/static/*`: `app.js` (`text/javascript`), `style.css`
  (`text/css`), `Cache-Control: no-cache`. A missing file or a path traversal
  (`/admin/static/../console.go`) is 404.
- Page shell: Google sign-in view (Continue with Google → `/admin/api/auth/google`),
  sidebar with Management User, Provider, Request Log, per-menu data tables,
  create dialogs, user-detail page with the publish-once key box.
- No token/key prompt, no `auth0_sub` field (ADR-6), and no password form (ADR-7).

## How to get to it (user POV)

Open `http://127.0.0.1:<port>/admin/` in a browser.

## Driving it with the harness

`.verify/drives/f0-page.sh`:

```sh
curl -s -D hdr -o page.html $U/admin/                 # 200 text/html
curl -s -o /dev/null -w '%{http_code}' $U/admin       # 200 (no trailing slash)
curl -s -o style.css $U/admin/static/style.css        # 200
curl -s -o app.js $U/admin/static/app.js              # 200, contains /admin/api
curl -s --path-as-is -o /dev/null -w '%{http_code}' $U/admin/static/../console.go  # 404
```

Stable handles checked in the page: `id="login-view"`, `Continue with Google`,
`/admin/api/auth/google`, `data-page="users|providers|logs"`,
`id="user-table"`, `id="provider-table"`, `id="log-table"`, `id="issue-form"`,
`name="expires_at"`, `/admin/static/app.js`.

## Gotchas

- Static assets are referenced absolutely (`/admin/static/...`), so both
  `/admin` and `/admin/` work.
- `--path-as-is` is required for the traversal check: otherwise curl
  normalizes `..` before sending.
- The page is not the proof of the API: every action goes through
  `/admin/api`, driven by F1-F5.
