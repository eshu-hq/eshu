# Windows Setup

To run Eshu locally on Windows, use WSL2 (for local binaries and stdio MCP) or
Docker Desktop with [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) (for
the full Compose stack). Native Windows builds are suitable only for a
client-only `eshu` CLI talking to a remote or Docker-hosted API.

## Recommended: WSL2 (local binaries and stdio MCP)

WSL2 gives you the same Linux workflow as macOS and Linux, including embedded
storage and local stdio MCP:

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

4. Generate an MCP client snippet or start a workspace-local service:

```bash
eshu mcp setup --platform claude   # or cursor, vscode, codex
eshu graph start --workspace-root "$PWD"
```

`eshu mcp setup` is owned by standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install) (`v0.2.2+`), not the
core binary this step builds. `eshu graph start` runs embedded PostgreSQL
18.6.1 and embedded NornicDB; if an existing workspace still has a PostgreSQL
16 data directory from an earlier build, startup fails closed and prints manual
reset instructions. `hosted-setup` remains available only in the pinned
`v0.0.3-pre-release-21` release
([#13312](https://github.com/eshu-hq/eshu/issues/13312)).

See [Local binaries](../run-locally/local-binaries.md) and
[Local MCP](../run-locally/mcp-local.md) for the full local workflow.

## Recommended: Docker Desktop with `eshu-deploy` (full stack)

If you want the full HTTP API, Console UI, MCP server, and Postgres without
building Go binaries on Windows, run Docker Desktop (with the WSL2 backend
enabled). You need two checkouts:
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) holds the Compose files
under `compose/`, and [eshu](https://github.com/eshu-hq/eshu) holds the
`Dockerfile` the images build from. The default stack runs a local development
graph store; Neo4j, the supported deployed backend, uses
`compose/docker-compose.neo4j.yml`.

```powershell
git clone https://github.com/eshu-hq/eshu.git
git clone https://github.com/eshu-hq/eshu-deploy.git
$env:ESHU_API_KEY = "<a long random string>"
cd eshu-deploy
# Set the eshu checkout path and host repository directory in .env
# (see the eshu-deploy Docker Compose guide linked below), then start:
docker compose -f compose/docker-compose.yaml up -d --build
```

The HTTP API listens on `http://localhost:8080` and the MCP server on
`http://localhost:8081`. This stack is for local development only: it publishes
ports on all interfaces with placeholder passwords.

Follow
[Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
for repository mount variables and readiness checks, or
[Console First Five Minutes](console-first-five-minutes.md) to sign in to the
Console UI.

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

`mcp setup` belongs to standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install) (`v0.2.2+`); the
`eshu.exe` built above from core doesn't include it. In `eshu-cli v0.2.2+`,
`eshu mcp setup --hosted` defaults to `http://localhost:8081/mcp` and supports
`--platform antigravity` (alias `agy`) alongside `claude`, `cursor`, `vscode`,
`codex`, and `generic`. For the local Compose stack's embedded `0.2.18`
HTTP+SSE endpoint (`/sse`), paste the inline client snippets from
[Connect MCP](../mcp/index.md#copy-paste-client-configs). `hosted-setup`
remains available only in the pinned `v0.0.3-pre-release-21` release
([#13312](https://github.com/eshu-hq/eshu/issues/13312)).

For a hosted deployment using personal tokens instead of a shared key, set
`$env:ESHU_MCP_TOKEN` and pass `--auth token` instead of `--auth shared-key`.

If you want to run `eshu` without a path prefix, add the directory containing
`eshu.exe` to your Windows `PATH`.
