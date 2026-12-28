# Eshu Cloudflare Pages Documentation Site

This repository publishes one static Cloudflare Pages surface: the
documentation site at `docs.geteshu.com`, the MkDocs Material site under
`docs/public/`, built into the gitignored docs/site directory and deployed by
`.github/workflows/deploy-root-docs.yml`.

The product site at `geteshu.com` moved to `eshu-hq/eshu-website` with the
frontend extraction; its build, review gate, and Pages settings live there.

## Product Site Cutover (`geteshu.com`)

#13493 extracted the marketing product site at `geteshu.com` — the former
root Vite app with its src and public trees, index.html entry, and
wrangler.jsonc — to `eshu-hq/eshu-website`, where its build, review gate,
and Pages settings now live.

Until the legacy Cloudflare Pages Git integration for the `eshu` project
is disconnected from `eshu-hq/eshu` and pointed at `eshu-hq/eshu-website`,
its external PR checks on this repository fail: no root web app remains
here to build. Disconnecting the old integration is an operator action in
the Cloudflare dashboard; nothing in this tree can turn that check green.

## Documentation Site (`docs.geteshu.com`)

The documentation site is built with MkDocs Material from `docs/mkdocs.yml`
(`site_url: https://docs.geteshu.com/`, output directory docs/site, which is gitignored).

### Local Build

```bash
uv run --with mkdocs --with mkdocs-material --with pymdown-extensions \
  mkdocs build --strict --clean --config-file docs/mkdocs.yml
```

### GitHub Actions Deploy (`eshu-docs`)

`.github/workflows/deploy-root-docs.yml` runs `mkdocs build --strict --clean` on
pushes to `main` touching `docs/**` (and on manual `workflow_dispatch`). Its
opt-in `deploy-cloudflare-pages` job publishes the built docs/site directory to the Cloudflare
Pages project `eshu-docs` via `cloudflare/wrangler-action@v4` when enabled:

| GitHub setting | Kind | Purpose |
| --- | --- | --- |
| `ESHU_CLOUDFLARE_DOCS_ENABLED` | Repository variable | Set to `true` to enable the `deploy-cloudflare-pages` job. |
| `CLOUDFLARE_API_TOKEN` | Repository secret | Cloudflare API token with **Cloudflare Pages: Edit** permission. |
| `CLOUDFLARE_ACCOUNT_ID` | Repository secret | Cloudflare account ID owning the `eshu-docs` Pages project. |

Bind the custom domain `docs.geteshu.com` to the `eshu-docs` Pages project in
Cloudflare Pages. The `geteshu.com` product site links here from
`eshu-hq/eshu-website`.

## Release Gate

Cloudflare Pages is the only Cloudflare deploy surface for this repository.
Workers Builds are not a release gate for Eshu.

Cloudflare's GitHub App is shared by Workers and Pages, and connected Workers
can emit `Workers Builds: <name>` check runs for commits and pull requests. If a
`Workers Builds: eshu` check appears on this repository, treat it as a
Cloudflare-side integration issue unless a future change intentionally adds a
Worker source and release gate.

Expected release signals:

- repo-owned GitHub Actions pass
- the Cloudflare Pages deployment/check passes when Pages is enabled
- no Cloudflare Workers build is required for Eshu release readiness

To fix recurring Workers build noise, inspect the Cloudflare Workers service
named `eshu` and disconnect, disable, or narrow its Git integration so it no
longer builds this repository. Do not add a dummy Worker just to make the
external check green; that would create a deployment surface Eshu does not
currently use.
