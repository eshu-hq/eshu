<!-- docs-catalog
title: Local binaries
description: Builds and runs the workspace-local Eshu CLI, embedded storage, and helper binaries from a checkout.
type: how-to
audience: contributor, practitioner
entrypoint: true
landing: false
-->

# Local binaries

Use this path when you are developing Eshu, testing `eshu graph start`, or
running one workspace with a local Eshu service.

This mode starts embedded Postgres, embedded NornicDB, the ingester, the
reducer, and the local MCP helper under one local Eshu owner. It does not start
the full HTTP API unless you run that separately.

## Prebuilt CLI installer vs. checkout source build

Choose the installer that matches how you run Eshu:

| Installer | Needs Go toolchain | What it installs | When to use it |
| --- | --- | --- | --- |
| Release installer (`scripts/install.sh`) | No | Standalone prebuilt [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) binary (`v0.2.3+`, `~/.local/bin/eshu`, SHA256-verified) | All user CLI commands: querying Docker Compose or hosted Eshu stacks, running `eshu demo up`, `eshu docs verify`, `eshu first-run`, `eshu vuln-scan`, `eshu hosted-setup`, `eshu evidence`, and configuring MCP clients (`eshu mcp setup`) |
| Checkout installer (`./scripts/install-local-binaries.sh`) | Yes (Go 1.26+) | Core `eshu` with embedded NornicDB plus `eshu-ingester`, `eshu-reducer`, `eshu-mcp-server`, `eshu-core-api`, and helper binaries | Developing Eshu, running full local-service `eshu graph start` and `eshu mcp start` with supervised helper binaries, or backing automatic local-runtime `eshu vuln-scan repo` sessions over core's redacted `local-host/v1` protocol |

If you only need the standalone `eshu` CLI to query a Docker Compose or hosted
Eshu stack, configure MCP clients, or run `eshu demo up`, install the prebuilt
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli) release binary for Linux
(`x86_64`, `arm64`) or macOS (`x86_64`, `arm64`) without cloning this
repository or installing Go:

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
```

To pin a specific release tag instead of `latest`, pass `ESHU_VERSION` to `sh`
(or `export ESHU_VERSION=vX.Y.Z` beforehand):

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh | ESHU_VERSION=vX.Y.Z sh
```

The release installer downloads the platform binary and
`SHA256SUMS` from GitHub Releases and refuses to install on a checksum mismatch.
A tag release stays a draft, invisible to the installer, until all of its assets
are attached. See [Release Publication](../releases/index.md#release-publication).
For local embedded `eshu graph start` and `eshu mcp start` development, use the
checkout source build below instead.

## Full local end-to-end

```bash
git clone https://github.com/eshu-hq/eshu.git
cd eshu

./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"

eshu graph start --workspace-root "$PWD"
```

Leave `eshu graph start` running while you work. It manages the workspace, starts
embedded Postgres, starts embedded NornicDB inside the `eshu` process, launches
`eshu-ingester`, `eshu-reducer`, and `eshu-mcp-server` from `PATH`, and prints
progress in the terminal. Stop the local Eshu service with `Ctrl-C`, or from
another terminal:

```bash
eshu graph stop --workspace-root "$PWD"
```

No local NornicDB install is required for this default path. The script builds
the local `eshu` binary with embedded NornicDB and installs the service binaries
that the local Eshu service needs to supervise.

## Use the checkout installer

Do not use `go install .../cmd/eshu@latest` as your local setup path. That
command fails because `go/go.mod` contains local `replace` directives, and even
a standalone CLI build does not install `eshu-ingester`, `eshu-reducer`,
`eshu-bootstrap-index`, `eshu-core-api`, `eshu-api`, or the other helper
binaries that local service mode expects on `PATH`.

Plain `go install` names binaries after the command directory, so `./cmd/core-api`
becomes `core-api`, not `eshu-core-api`. Local Eshu service mode expects the
`eshu-` prefixed runtime names on `PATH`, so use the repo installer when you are
developing Eshu or running `eshu graph start` from a checkout:

```bash
./scripts/install-local-binaries.sh
```

By default the script installs to `GOBIN`, or to `$(go env GOPATH)/bin` when
`GOBIN` is unset. Note that the script requires outbound GitHub access because
it also clones and builds the pinned satellite releases of `eshu-hq/eshu-mcp`
(as `eshu-mcp-server`) and `eshu-hq/eshu-api` (as `eshu-api`).

The script installs:

- owner and API binaries: `eshu`, `eshu-core-api` (headless lifecycle and
  commit intake), plus the pinned satellite builds `eshu-api`
  (`eshu-hq/eshu-api`) and `eshu-mcp-server` (`eshu-hq/eshu-mcp`)
- indexing and runtime binaries: `eshu-bootstrap-index`, `eshu-ingester`,
  `eshu-reducer`, `eshu-projector`
- collector and control-plane binaries: `eshu-workflow-coordinator`,
  `eshu-collector-git`, `eshu-collector-component-extension`,
  `eshu-webhook-intake` (other collectors ship in
  their dedicated satellite repositories — see [REPOSITORIES.md](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md))
- operator helpers: `eshu-bootstrap-data-plane`, `eshu-admin-status`

Set `ESHU_VERSION=<version>` before running the script when you want the
installed binaries to report a specific build version. The default is `dev`.
Every installed Eshu binary supports a safe version probe before opening
telemetry, Postgres, the graph backend, queues, or HTTP listeners:

```bash
eshu --version
eshu-api --version
eshu-core-api -version
eshu-ingester -v
eshu-reducer -v
```

The script builds only the local `eshu` binary with
`ESHU_LOCAL_OWNER_BUILD_TAGS=nolocalllm` by default. The service binaries
(`eshu-api`, `eshu-ingester`, `eshu-reducer`, and friends) are plain deployment
style binaries that connect to an external graph endpoint. Set
`ESHU_LOCAL_OWNER_BUILD_TAGS=` only when you deliberately want a plain local
service build for explicit process-mode testing.

`eshu graph start` discovers `eshu-ingester` and `eshu-reducer` through
`PATH`, so keep that install directory on `PATH` for the shell where you start
Eshu. `eshu mcp start` discovers `eshu-mcp-server` through `PATH` when you
start the local MCP surface.

## NornicDB runtime mode

NornicDB is the graph backend an unset `ESHU_GRAPH_BACKEND` selects for local
binary installs, and there is nothing else to install: `eshu graph start` uses
the embedded library-mode runtime in the `eshu` process. The supported
canonical backend for deployed services is Neo4j.

Use an external process only when you are testing a specific NornicDB build:

```bash
ESHU_NORNICDB_RUNTIME=process \
ESHU_NORNICDB_BINARY=/absolute/path/to/nornicdb-headless \
eshu graph start --workspace-root /path/to/repo
```

`eshu install nornicdb --from <source>` is still available for process-mode
testing and upgrade workflows. Bare `eshu install nornicdb` remains reserved for
release-backed installs.

## Use MCP with the local Eshu service

If the local Eshu service is already running, MCP can attach to it over stdio:

```bash
eshu mcp start --workspace-root /path/to/repo
```

For a local HTTP MCP endpoint backed by the same owner, pass an HTTP transport
and bind address:

```bash
eshu mcp start --workspace-root /path/to/repo --transport http --host 127.0.0.1 --port 8081
```

See [Local MCP](mcp-local.md) for client setup and the difference between local
Eshu service MCP and the Compose MCP service.

## What still needs an API

Read-side CLI commands such as `eshu list`, `eshu stats`, and
`eshu analyze ...` call the HTTP API. Use Docker Compose from
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) or start the `eshu-api`
satellite (`eshu api start`) against Postgres and Neo4j when you need those
API-backed commands. `eshu-core-api` is headless (bootstrap seeding, OIDC
session refresh, `:8089` commit intake, and `/health`, `/readyz`, `/metrics`
probes only) and does not serve `/api/*` query routes.
