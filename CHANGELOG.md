# Changelog

Eshu's user- and operator-facing change log. Pull requests add notable changes
under `## Unreleased`. Tagged release notes and artifact verification
instructions live in [docs/public/releases/index.md](docs/public/releases/index.md).

## Unreleased

Release-ready summary preparing for `v0.1.0`, grouped for users and operators.
Commit-level pre-release engineering history remains in `git log`.

### Architecture and deployment

- **Standalone `eshu-api` reads Postgres and Neo4j directly.** Query,
  authentication, Ask Eshu, and canonical OpenAPI routes now execute directly
  in `eshu-api` against Postgres and Neo4j with no outbound HTTP relay to a
  core read server. Core retired `go/internal/query`, `go/internal/mcp`, and
  `go/coreserve`; `eshu-core-api` runs headless for admin bootstrap, OIDC
  session refresh, and health probes.
- **Standalone `eshu-workflow` and `eshu-cli` extractions complete.** The
  in-tree workflow coordinator and planners have been removed from core
  ([#13287](https://github.com/eshu-hq/eshu/pull/13287)) — `eshu-workflow` is
  now the standalone workflow planning and scheduling service. Superseded
  user CLI commands have been retired from core
  ([#13288](https://github.com/eshu-hq/eshu/pull/13288)), and standalone
  `eshu-cli` (`v0.2.3+`, installed by `scripts/install.sh`) now ships full user
  CLI parity: `mcp setup`, `mcp tools`, `demo`, `demo-benchmark`, `docs verify`
  (backed by core's versioned `specs/docs-truth-surface.v1.json`, with
  `--persist` failing closed as core-internal), `vuln-scan` (`provider-parity`,
  configured-service `repo`, and automatic local-runtime `repo` startup over
  core's redacted `local-host/v1` subprocess protocol with no database
  credentials or raw DSNs crossing into `eshu-cli`), plus all 10 remaining user
  command families (`scan`, `first-run`, `first-run-benchmark`, `hosted-setup`,
  `hosted-onboard`, `assistant`, `investigation`, `evidence`,
  `evidence-packet-dogfood`, and `competitive-parity`). Zero deferred user CLI
  commands remain; only the 4 core-retained stubs (`admin`, `graph`, `watch`,
  `w`) point back to the core `eshu` binary alongside `index`, `mcp start`, and
  `component`.
- **Newly extracted satellites.** The Console (`eshu-console`), public website
  (`eshu-website`), end-to-end suites (`eshu-e2e`), workspace-local SQLite
  companion (`eshu-local`), and the document/media import collectors
  (`eshu-collector-document-import`, `eshu-collector-media-import`) now live
  in their own repositories; see [REPOSITORIES.md](REPOSITORIES.md).
- **Deployment assets moved to `eshu-deploy`.** The Helm chart, Docker Compose
  stacks, and Kubernetes deployment guides live in
  [eshu-hq/eshu-deploy](https://github.com/eshu-hq/eshu-deploy). The default
  local stack runs pre-built images with
  `docker compose -f compose/docker-compose.yaml up -d`; local source builds
  use `compose/docker-compose.neo4j.yml` with `ESHU_REPO_ROOT` pointing at
  your `eshu` checkout.
- **Neo4j is the canonical deployed graph backend.** Production and shared
  deployments run against Neo4j (`compose/docker-compose.neo4j.yml` on Compose
  or Neo4j via Helm); embedded local storage is limited to single-workspace
  development.
- **GA Go SDK modules published in `eshu-sdk`.** Standalone
  [eshu-hq/eshu-sdk](https://github.com/eshu-hq/eshu-sdk) published GA tags
  (`apicontract/v0.1.0`, `collector/v0.2.0`, `factschema/v0.1.0`,
  `runtimecontract/v0.1.0`, and `wirecontract/v0.1.0`, pinned by `eshu-api`,
  `eshu-mcp`, and `eshu-cli`) for all new external collectors and clients.

### AI assistants and MCP

- **Verified 221-tool core MCP catalog and `eshu-mcp` `v0.3.0` default stack.**
  Core's verified catalog (`go/internal/runtime/apicontract/toolcatalog`) defines 221
  read-only tools. The default Compose stack pins
  `ghcr.io/eshu-hq/eshu-mcp:0.3.0`, which serves the 228-tool registry (all
  228 advertised by default, or 224 when opt-in
  `ESHU_MCP_QUERY_PROFILE=production` is set to hide 4 experimental
  code-divergence tools) over Streamable HTTP (`POST /mcp`, `DELETE /mcp`)
  and legacy HTTP+SSE (`GET /sse`, `POST /mcp/message`), with
  `batch_call_tools` included in the 3-tool router (`find_tool`, `call_tool`,
  `batch_call_tools`).
- **Router surface and single-copy `structured` shape.** The default MCP tool
  surface is `full`; setting `ESHU_MCP_TOOL_SURFACE=router` advertises the
  compact router (`find_tool` and `call_tool` in `v0.2.18`, plus
  `batch_call_tools` in `v0.3.0`), and `core_router` pairs it with 10
  high-traffic core tools. Clients such as Claude Code and Codex can opt into
  `ESHU_MCP_RESULT_SHAPE=structured` (or `?shape=structured`) to avoid
  duplicating payloads in context.
- **Leaner MCP responses by default.** `get_service_story`,
  `get_service_context`, `get_workload_context`, and `trace_deployment_chain`
  default to compact `handles` mode over MCP so large services stay within the
  64 KiB response budget while exposing drill-down tools for full detail.

### Supply-chain intelligence and security

- **More accurate vulnerability and VEX evaluation.** A VEX statement naming
  one alias now suppresses the entire advisory group, retracted findings report
  their retracted state in priority output, and rejected-only findings no
  longer inherit CVSS scores from rejected records.
- **Sharded security-alert collection for large organizations.** Organizations
  with more than 100 repositories collect in shards so one failing repository
  no longer blocks the rest, and empty reads wait for reconciliation instead of
  reporting "no alerts".
- **Expanded package and runtime coverage.** Dependency extraction now covers
  Gradle version catalogs, NuGet central package management files, `uv.lock`,
  pip constraints files, Scala `build.sbt`, `.npmrc` registry URLs, and
  declared runtime versions (`package.json` `engines`/`packageManager`,
  `go.mod` `go`/`toolchain`). Dynamic Gradle version selectors are no longer
  treated as exact pinned versions.
- **Catalog and asset-owned impact evaluation.** Supply-chain impact reduction
  now uses normalized catalog and asset key indexes with coalesced dirty
  triggers for bounded incremental updates.

### Authentication, privacy, and hardening

- **Core API degraded startup without an encryption key.** When
  `ESHU_AUTH_SECRET_ENC_KEY(_FILE)` is unset, `eshu-core-api` now starts in
  degraded mode (`auth.provider_config.keyring_unconfigured`) instead of
  crashing on startup — except for fresh generated-credential seed mode (with
  no existing identity and no `ESHU_ADMIN_USERNAME`/`ESHU_ADMIN_PASSWORD`),
  which still requires a DEK. Sealed-secret writes, DB-backed OIDC/GitHub/SAML
  provider logins, and TOTP enrollment/verification fail closed until a key is
  configured, while env-file providers and recovery codes keep working.
- **SAML authentication reliability.** SAML sign-in links upstream
  `crewjam/saml` again and no longer panics or misreads NameID on incomplete
  assertions.
- **Stricter admin input validation.** Admin JSON request bodies reject unknown
  fields and trailing tokens, and `eshu admin facts` flags match the HTTP admin
  API (`list`, `dead-letter`, `skip`, `backfill`).
- **Redacted stored content and sanitized error replies.** `.yarnrc.yml` files
  are stored marker-redacted, `*.tfvars` / `*.tfvars.json` files are stored as
  allowlist skeletons, and database or graph failures no longer leak raw query
  text, hostnames, or internal server messages to API callers.
- **Collision-safe reducer work-item IDs.** Work-item IDs append a short hash
  suffix of the raw scope, generation, domain, and entity tuple so names that
  differ only in punctuation (`:`, `/`, `_`) never coalesce into the same row.

### Documentation and developer experience

- **Front-door, visuals, and Diátaxis documentation overhaul.** Refreshed
  `README.md`, `REPOSITORIES.md`, architecture and MCP evidence visuals,
  Console demo screenshots, and persona entry points including
  [Eshu for engineering leaders](docs/public/why-eshu.md),
  [Sizing](docs/public/operate/health-checks.md), and
  [Backup and restore](docs/public/operate/graph-rebuild-from-facts.md).
- **Copy-paste MCP setup for major clients.** Added direct HTTP+SSE client
  configurations for Claude Code, Cursor, VS Code, and Antigravity against the
  pinned `0.2.18` Compose stack alongside the `eshu mcp setup` CLI flow.

### Operator upgrade and migration notes

- **Required PostgreSQL grants before upgrading (`attempt_count` & `EXECUTE`).**
  Grant `SELECT (attempt_count)` on `fact_work_items` to the `refinalize` and
  `recover_generations` roles (and drop `UPDATE (attempt_count)`) before
  rolling forward; projector claims are now fenced on the work row and no
  writer lowers `attempt_count` ([#11185](https://github.com/eshu-hq/eshu/issues/11185)).
  This grant is safe to apply while older binaries are still running. Reader
  roles executing corpus-wide substring probes also support `EXECUTE` function
  grants (such as `eshu_require_content_substring_indexes_ready()`,
  [#9669](https://github.com/eshu-hq/eshu/issues/9669)).
- **Resumable backfill and audit cursors (migrations 335 & 348).** Apply core
  schema migrations before or alongside matching `eshu-api` releases.
  Supply-chain supports backfill verification now runs in resumable 20,000-row
  slices stored in the marker row (migration 348,
  [#10880](https://github.com/eshu-hq/eshu/issues/10880)), and staged winners
  audits persist range cursors in migration 335 so reducer restarts resume
  without restarting from scratch.
- **Degraded boot and secret-key handling.** Running `eshu-core-api` without
  `ESHU_AUTH_SECRET_ENC_KEY(_FILE)` is supported only for degraded startup
  where env-file auth suffices; fresh generated-credential bootstrapping and
  all DB-backed SSO/TOTP workflows require the encryption key to be mounted
  ([#11713](https://github.com/eshu-hq/eshu/issues/11713)).
- **Embedded PostgreSQL 18.6.1 upgrade and standalone CLI parity.** Core
  `eshu mcp start` / `eshu graph start` now run embedded PostgreSQL 18.6.1
  (existing local PostgreSQL 16 data directories fail closed with manual reset
  instructions rather than auto-deleting). `scripts/install.sh` downloads
  4-target standalone `eshu-cli` releases (`v0.2.3+`) with `SHA256SUMS` (and
  `SHA256SUMS.txt` fallback for pinned older releases). All user CLI commands
  now ship in standalone `eshu-cli` — including `docs verify`, automatic
  local-runtime `vuln-scan repo` over core's redacted `local-host/v1` protocol,
  and the onboarding, evidence, assistant, scan, and benchmark families — with
  no fallback to pinned pre-release builds required.
