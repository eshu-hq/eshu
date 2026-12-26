# Windows Setup

To run Eshu locally on Windows, use **Docker Desktop with
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy)** (Docker Compose with
Neo4j and Postgres). Native Windows builds are suitable only for a client-only
`eshu` CLI talking to a remote or Docker-hosted API. The WSL2 embedded
local-binaries path (`eshu graph start` with embedded NornicDB) is **not
currently validated** until NornicDB or another embedded graph backend is
qualified.

## Recommended: Docker Desktop with `eshu-deploy` (full stack with Neo4j)

Run Docker Desktop (with the WSL2 backend enabled) to start the full HTTP API,
Console UI, MCP server, Postgres, and **Neo4j**. The default stack
(`compose/docker-compose.yaml`) pulls published pre-built images
(`ghcr.io/eshu-hq/eshu:0.1.0`, `ghcr.io/eshu-hq/eshu-api:0.7.0`,
`ghcr.io/eshu-hq/eshu-mcp:0.3.0`), so you only need an `eshu-deploy` checkout
and no source build:

```powershell
git clone https://github.com/eshu-hq/eshu-deploy.git
$env:ESHU_API_KEY = "<a long random string>"
cd eshu-deploy
# Set the host repository directory in .env or your shell
# (see the eshu-deploy Docker Compose guide linked below), then start:
docker compose -f compose/docker-compose.yaml up -d
```

If you are developing Eshu itself and want containers built from a local `eshu`
checkout, also clone `eshu`, configure its checkout path per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md),
and start `compose/docker-compose.neo4j.yml` with `--build`.

The HTTP API listens on `http://localhost:8080` and the MCP server on
`http://localhost:8081` (Streamable HTTP at `/mcp` on the default stack). This
stack is for local development only: `compose/docker-compose.yaml` binds host
ports to `127.0.0.1` by default, while `compose/docker-compose.neo4j.yml`
publishes on all interfaces, and both use placeholder passwords.

Follow
[Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
for repository mount variables and readiness checks, or
[Console First Five Minutes](console-first-five-minutes.md) to sign in to the
Console UI.

## Unvalidated: WSL2 (embedded local binaries and stdio MCP)

!!! warning "Embedded local mode is not currently validated"
    WSL2 local binary mode (`eshu graph start` / workspace-local
    `eshu mcp start`) runs embedded PostgreSQL 18.6.1 and embedded NornicDB,
    which is **not currently validated**. Use Docker Desktop (or Docker Engine
    in WSL2) with `eshu-deploy` above for routine local development until an
    embedded graph backend is qualified.

If you are explicitly testing or qualifying embedded local binaries in WSL2:

1. Install WSL2 with Ubuntu (`wsl --install -d Ubuntu`).
2. Inside Ubuntu, install Git and Go matching the version in `go/go.mod`
   (Go 1.26+).
3. Clone the repository inside the Linux filesystem (not `/mnt/c`, which is slow
   for Git and database I/O) and install the local binaries:

```bash
git clone https://github.com/eshu-hq/eshu.git
cd eshu
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

4. Start a workspace-local service (or generate a client snippet with
   standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install)):

```bash
eshu mcp setup --platform claude   # or cursor, vscode, codex
eshu graph start --workspace-root "$PWD"
```

`eshu mcp setup` and `eshu hosted-setup` are owned by standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install) (`v0.2.3+`), not the
core binary this step builds. If an existing workspace still has a PostgreSQL
16 data directory from an earlier build, startup fails closed and prints manual
reset instructions.

See [Local binaries](../run-locally/local-binaries.md) and
[Local MCP](../run-locally/mcp-local.md) for current status and details.

## Native Windows CLI-only build (remote or Docker API)

A native Windows `eshu.exe` build does not run the embedded local service stack
(`eshu graph start`, embedded Postgres/NornicDB, or `eshu-bootstrap-index`).
Use it only as a thin CLI client against an already-running Docker Desktop or
hosted Eshu API:

```powershell
git clone https://github.com/eshu-hq/eshu.git
cd eshu\go
go build -o ..\eshu.exe .\cmd\eshu
cd ..
```

Point the CLI at your running API endpoint with `--service-url` (see
[CLI Reference](../reference/cli-reference.md) for persistent endpoint and
profile settings) and verify connectivity against a shared-key stack:

```powershell
$env:ESHU_API_KEY = "<your-api-token>"
.\eshu.exe hosted-setup --service-url http://localhost:8080
.\eshu.exe mcp setup --hosted --service-url http://localhost:8081 --auth shared-key --verify
```

`hosted-setup` takes the HTTP API URL (port `8080` on the local stack), while
`mcp setup --hosted` takes the MCP server's base URL (port `8081` on the local
stack). Behind a hosted ingress both usually share one host.

`mcp setup` and `hosted-setup` belong to standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install) (`v0.2.3+`); the
`eshu.exe` built above from core doesn't include them. In `eshu-cli v0.2.3+`,
`eshu mcp setup --hosted` defaults to `http://localhost:8081/mcp` (matching the
default pre-built `compose/docker-compose.yaml` stack running
`ghcr.io/eshu-hq/eshu-mcp:0.3.0`) and supports `--platform antigravity` (alias
`agy`) alongside `claude`, `cursor`, `vscode`, `codex`, and `generic`. If you
run the source-build `compose/docker-compose.neo4j.yml` stack (whose
`eshu/Dockerfile` embeds `eshu-mcp` `0.2.18` over HTTP+SSE at `/sse`), see the
source-build `/sse` note in
[Connect MCP](../mcp/index.md#copy-paste-client-configs).

For a hosted deployment using personal tokens instead of a shared key, set
`$env:ESHU_MCP_TOKEN` and pass `--auth token` instead of `--auth shared-key`.

If you want to run `eshu` without a path prefix, add the directory containing
`eshu.exe` to your Windows `PATH`.
