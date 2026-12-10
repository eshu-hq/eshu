# `go/cmd/console`

Minimal static HTTP server for the built Eshu Console SPA (`apps/console/dist`),
packaged as `ghcr.io/eshu-hq/eshu-console` via `docker/console/Dockerfile`.

## Contract

- **Startup validation:** Fails closed at boot if `-dist` does not exist or does
  not contain a readable regular `index.html`.
- **Flags:**
  - `-addr` (default `:8080`): TCP listen address.
  - `-dist` (default `/srv/console`): Directory containing built Vite assets.
  - `--version` / `-v`: Prints binary version via `internal/buildinfo`.
- **Routes:**
  - `GET`/`HEAD /healthz` and `/readyz`: `200 OK` JSON (`{"status":"ok"}`) with
    `Cache-Control: no-store`.
  - For `GET`/`HEAD`, `/api`, `/api/*`, `/eshu-api`, `/eshu-api/*`: `404 Not Found`
    with `Cache-Control: no-store` so misrouted API requests never fall back to
    `index.html`.
  - Existing files under `-dist`: Served directly with `http.ServeContent`.
    Hashed Vite assets under `/assets/` receive
    `Cache-Control: public, max-age=31536000, immutable`; `index.html` receives
    `Cache-Control: no-cache`; other static files receive
    `Cache-Control: public, max-age=3600`.
  - Missing paths under `/assets/`: `404 Not Found` (never `index.html`).
  - All other `GET`/`HEAD` paths: SPA fallback serving `index.html` with
    `Cache-Control: no-cache` (including dotted routes such as repository names).
  - Non-`GET`/`HEAD` methods: `405 Method Not Allowed` with `Allow: GET, HEAD`.
- **Security headers:** Sets `X-Content-Type-Options: nosniff`,
  `X-Frame-Options: DENY`, and
  `Referrer-Policy: strict-origin-when-cross-origin` on every response.
- **Signals and logs:** Emits structured JSON logs to `stderr` via `log/slog`
  for startup, server errors, and graceful shutdown (`SIGINT`/`SIGTERM`).

## Verification

```bash
cd go && go test -race -count=1 ./cmd/console
```
