# Run locally

Use this page to run Eshu on macOS, Linux, or Windows. **Docker Compose with
Neo4j** (via [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)) is the
supported local setup for both evaluation and local development.

If this is your first time with Eshu, start with
[First Successful Run](../getting-started/first-successful-run.md) to close the
loop from startup to one indexed repository and one useful answer.

| Path | Status | Start here when | Runtime shape |
| --- | --- | --- | --- |
| [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) | Supported | Evaluating Eshu, developing Eshu locally, or running the full API, Console, and MCP stack. | Containers for Neo4j, Postgres, schema migration, bootstrap indexing, API (`:8080`), MCP (`:8081`), ingester, reducer, and projector. Use `compose/docker-compose.yaml` (published images) or `compose/docker-compose.neo4j.yml` (local source build). |
| [Local binaries (unvalidated)](#local-binaries-unvalidated) | Unvalidated (embedded graph backend) | Installing host CLI helpers (`eshu index`, `eshu-admin`) or explicitly qualifying an embedded graph backend. | Workspace-local `eshu` owner starting embedded Postgres, an embedded graph backend, `eshu-ingester`, and `eshu-reducer`. Do not use for routine development. |

## Prebuilt CLI installer vs. checkout source build

| Installer | Needs Go | What it installs | When to use it |
| --- | --- | --- | --- |
| Release installer (`scripts/install.sh`) | No | Standalone prebuilt [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`, `~/.local/bin/eshu`, SHA256-verified) for Linux/macOS (`x86_64`, `arm64`) | All user CLI commands: querying Compose/hosted stacks, `eshu demo up`, `eshu docs verify`, `eshu first-run`, `eshu vuln-scan`, `eshu hosted-setup`, `eshu evidence`, `eshu mcp setup`. |
| Checkout installer (`./scripts/install-local-binaries.sh`) | Yes (Go 1.26+; pure Go, no C compiler) | Core `eshu-admin` plus `eshu-api`, `eshu-mcp-server`, `eshu-ingester`, `eshu-reducer`, `eshu-bootstrap-index`, and operator helpers | Host helpers against Compose stores (`eshu index`, `eshu-admin`), local `vuln-scan` subprocess tests, or qualifying the unvalidated embedded owner. |

Install standalone `eshu-cli` without cloning or installing Go (downloads the
platform binary plus `SHA256SUMS` from GitHub Releases and aborts on checksum
mismatch; see `scripts/install.sh` for pinning a specific release tag and
[Release Publication](../releases/index.md#release-publication)):

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
```

## Windows setup

Use **Docker Desktop (WSL2 backend) with
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy)** for the full local
stack (API on `:8080`, MCP Streamable HTTP on `:8081/mcp`, Console UI,
Postgres, and Neo4j):

```powershell
git clone https://github.com/eshu-hq/eshu-deploy.git
$env:ESHU_API_KEY = "<a long random string>"
cd eshu-deploy
# Set the host repository directory in .env or your shell, then start:
docker compose -f compose/docker-compose.yaml up -d
```

For developing Eshu itself on Windows, also clone `eshu`, configure its path
per the [eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md),
and run `compose/docker-compose.neo4j.yml` with `--build`. Both Compose stacks
are for local development only (`compose/docker-compose.yaml` binds `127.0.0.1`;
`compose/docker-compose.neo4j.yml` publishes on all interfaces; both use
placeholder passwords).

### Native Windows CLI-only build (remote or Docker API)

A native Windows `eshu.exe` build does not run the embedded local owner
(`eshu graph start`, embedded Postgres/graph backend, or `eshu-bootstrap-index`).
Use it only as a thin CLI client against a Docker Desktop or hosted API (note
that `hosted-setup` and `mcp setup` belong to standalone `eshu-cli` `v0.2.3+`,
not the core `eshu` binary):

```powershell
git clone https://github.com/eshu-hq/eshu.git
cd eshu\go
go build -o ..\eshu.exe .\cmd\eshu
cd ..
```

With standalone `eshu-cli` (`v0.2.3+`), point `hosted-setup` at the HTTP API
(`:8080`) and `mcp setup --hosted` at the MCP server (`:8081`; use
`$env:ESHU_MCP_TOKEN` with `--auth token` for personal-token deployments):

```powershell
$env:ESHU_API_KEY = "<your-api-token>"
eshu hosted-setup --service-url http://localhost:8080
eshu mcp setup --hosted --service-url http://localhost:8081 --auth shared-key --verify
```

For WSL2 testing of the unvalidated embedded owner, install Ubuntu via
`wsl --install -d Ubuntu`, install Git and Go 1.26+, and clone inside the Linux
filesystem (never `/mnt/c`) before running `./scripts/install-local-binaries.sh`.

## Local binaries (unvalidated)

!!! warning "Embedded local mode is not currently validated — use Docker Compose for now"
    Neo4j is Eshu's only validated graph backend. `eshu graph start` and
    workspace-local `eshu mcp start` rely on embedded PostgreSQL 18.6.1 and
    an embedded graph backend, which is **not currently validated**. Use Docker Compose
    with Neo4j for routine local development. (Workspaces with a legacy
    PostgreSQL 16 data directory fail closed with manual reset instructions.)

Do not use `go install github.com/eshu-hq/eshu/go/cmd/eshu-admin@latest` — the
user-facing `eshu` CLI ships from [`eshu-cli`](https://github.com/eshu-hq/eshu-cli)
(`scripts/install.sh`), and plain `go install` omits the `eshu-`-prefixed
runtime binaries on `PATH`. From a checkout (requires outbound GitHub access to
build pinned `eshu-api` and `eshu-mcp-server` satellites into `GOBIN` or
`$(go env GOPATH)/bin`):

```bash
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

Installed binaries:

- Owner & API: `eshu-admin` (`eshu-admin status` renders the status
  report), plus pinned satellites `eshu-api` (which also
  runs the auth/session lifecycle) and `eshu-mcp-server`.
- Ingestion & pipeline: `eshu-bootstrap-index`, `eshu-ingester` (including
  the retired projector role, `:8089` commit intake, and webhook intake),
  `eshu-reducer`.
- Control plane & helpers: `eshu-collector-component-extension`,
  `eshu-derived-planner`, `eshu-bootstrap-data-plane`.

Every installed binary supports a safe version probe before opening stores or
listeners (`eshu-admin --version`, `eshu-api --version`,
`eshu-ingester -v`, `eshu-reducer -v`). Build-tag and build-version overrides
are documented in
[Runtime & Storage Environment](../reference/environment-variables.md#subsystem-contracts)
and [Graph Backend Operations](../reference/graph-backend-operations.md).

For local Postgres-only MCP mode (without a graph backend):

```bash
eshu mcp start --profile local_lightweight --workspace-root "$PWD"
eshu mcp start --profile local_lightweight --transport http --host 127.0.0.1 --port 8081 --workspace-root "$PWD"
eshu config validate
```

Managed local graph startup is not supported for Neo4j (`eshu graph start` and
default `local_authoritative` fail closed without modifying workspace state).
Full graph-backed local workflows and read-side CLI commands (`eshu list`,
`eshu stats`, `eshu analyze ...`) use Docker Compose or an external Neo4j
instance with Postgres.

## Next steps

- [Run Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
- [Console First Five Minutes](../getting-started/console-first-five-minutes.md)
- [Local MCP](mcp-local.md)
- [Index repositories](../use/index-repositories.md)
