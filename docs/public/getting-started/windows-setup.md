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

See [Local binaries](../run-locally/local-binaries.md) and
[Local MCP](../run-locally/mcp-local.md) for the full local workflow.

## Recommended: Docker Desktop with `eshu-deploy` (full stack)

If you want the full HTTP API, Console UI, MCP server, Postgres, and Neo4j
without building Go binaries on Windows, run Docker Desktop (with the WSL2
backend enabled) from an [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
checkout:

```powershell
git clone https://github.com/eshu-hq/eshu-deploy.git
cd eshu-deploy
docker compose up -d
```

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
.\eshu.exe mcp setup --hosted --service-url http://localhost:8080 --shared-key --verify
```

For a hosted deployment using personal tokens instead of a shared key, set
`$env:ESHU_MCP_TOKEN` and omit `--shared-key`.

If you want to run `eshu` without a path prefix, add the directory containing
`eshu.exe` to your Windows `PATH`.
