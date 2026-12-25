# Graph Backend Installation

Neo4j is the only supported graph backend for deployments. Run Neo4j 5.23 or
later yourself (or use the Neo4j Compose stack in
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy)), set
`ESHU_GRAPH_BACKEND=neo4j`, and point the graph connection variables at it.
NornicDB is a local development store only and is not supported for
deployment.

Use the rest of this page only when you need a separate NornicDB binary for explicit
process-mode testing. Normal local Eshu does not need it: the checkout
installer builds the owner `eshu` binary with `-tags nolocalllm`, and
`eshu graph start` runs embedded NornicDB inside that process.

For start, stop, status, logs, and upgrades, use
[Graph Backend Operations](graph-backend-operations.md).

## When To Install

| Scenario | Separate NornicDB install? | Path |
| --- | --- | --- |
| Normal local binary mode | No | Run `./scripts/install-local-binaries.sh`, put the install directory on `PATH`, then run `eshu graph start`. |
| Docker Compose | No | Compose provides the graph service (`eshu-deploy` defines the Compose stack). |
| Kubernetes or Helm | No | The deployment provides the Bolt-compatible graph endpoint (Neo4j is the supported canonical deployment backend). |
| Specific NornicDB build testing | Yes | Select process mode and point at the binary. |
| Neo4j (supported deployment backend) | No | Run Neo4j separately and set graph connection variables. Requires Neo4j 5.23 or later: the call-chain query uses GQL `SHORTEST` and scoped `CALL` subqueries (#6782). |

`ESHU_GRAPH_BACKEND` selects the backend (`neo4j` or `nornicdb`). Neo4j is the
supported canonical backend for deployments (set `ESHU_GRAPH_BACKEND=neo4j`,
which the Helm chart sets by default); NornicDB is secondary and used only for
local embedded development (when `ESHU_GRAPH_BACKEND` is unset, the runtime
currently falls back to `nornicdb`). Invalid values fail startup.

## Local NornicDB Modes

| Mode | Selector | Binary source |
| --- | --- | --- |
| embedded | unset `ESHU_NORNICDB_RUNTIME`, or set it to `embedded` | linked into the `eshu` binary when built with `-tags nolocalllm` |
| process | `ESHU_NORNICDB_RUNTIME=process` | `ESHU_NORNICDB_BINARY`, managed install, or `PATH` |

If embedded mode is requested from an `eshu` binary built without
`-tags nolocalllm`, startup fails with rebuild guidance. It does not fall back
to a process binary.

`ESHU_NORNICDB_BINARY` is not a mode selector. Use it with process mode:

```bash
ESHU_NORNICDB_RUNTIME=process \
ESHU_NORNICDB_BINARY=/absolute/path/to/nornicdb-headless \
eshu graph start
```

Process-mode discovery checks, in order:

1. `ESHU_NORNICDB_BINARY`
2. `${ESHU_HOME}/bin/nornicdb-headless`
3. `nornicdb-headless` on `PATH`
4. `nornicdb` on `PATH`

Each candidate must pass `<binary> version` and print a `NornicDB ...` version
string.

## Managed Process Install

Install or replace the managed process-mode binary:

```bash
eshu install nornicdb --from /absolute/path/to/nornicdb-headless
eshu install nornicdb --from /absolute/path/to/nornicdb-headless --force
```

The command copies the verified binary to:

```text
${ESHU_HOME}/bin/nornicdb-headless
```

and writes:

```text
${ESHU_HOME}/graph-backends/nornicdb/manifest.json
```

Accepted sources are a local executable, `.tar`, `.tar.gz`, `.tgz`, or macOS
`.pkg` containing `nornicdb-headless` or `nornicdb`, or an `http://`,
`https://`, or `file://` URL to one of those artifacts.

Remote `http://` and `https://` sources require `--sha256`. Obtain the expected
digest independently from a trusted release channel. Eshu verifies it before
extracting an archive or asking the candidate binary for its version. Local
paths and `file://` sources may omit the checksum; if supplied, it must be 64
hexadecimal characters.

For example:

```bash
eshu install nornicdb \
  --from https://example.com/releases/nornicdb-headless-darwin-arm64.tar.gz \
  --sha256 <expected-source-sha256>
```

Remote downloads default to `30s`; override only for slow artifact hosts:

```bash
ESHU_NORNICDB_INSTALL_TIMEOUT=2m \
eshu install nornicdb --from https://example.com/nornicdb-headless.tar.gz \
  --sha256 <expected-source-sha256>
```

Managed install wins over `PATH`. To test another binary for one run, set both
`ESHU_NORNICDB_RUNTIME=process` and `ESHU_NORNICDB_BINARY`.

## No-Argument Install

```bash
eshu install nornicdb
```

This intentionally fails today. The embedded release manifest has no accepted
NornicDB assets while Eshu tracks the latest NornicDB main branch for
process-mode tests. The `--full` flag is reserved until release-backed
NornicDB assets exist. Pass an explicit `--from` source instead.

## Build For Process Mode

From a NornicDB checkout:

```bash
make build-headless
eshu install nornicdb --from /absolute/path/to/NornicDB/bin/nornicdb-headless
```

Fallback when optional UI or local-LLM prerequisites are missing:

```bash
go build -tags 'noui nolocalllm' -o /tmp/nornicdb-headless ./cmd/nornicdb
eshu install nornicdb --from /tmp/nornicdb-headless
```

The full `nornicdb` binary is supported when explicitly selected, but it is not
the laptop default because it can include larger UI or local-LLM payloads.

## Verify Process Mode

```bash
ESHU_NORNICDB_RUNTIME=process eshu graph start
eshu graph status
eshu graph logs
```

Use `eshu graph stop` before switching back to embedded mode or replacing the
managed process-mode binary.

## Supply Chain Status

- explicit-source local or remote installs
- required source-artifact SHA-256 verification for HTTP and HTTPS downloads
- optional source-artifact SHA-256 verification for local paths and `file://`

## Non-Goals

- installing Neo4j
- running NornicDB as a system service
- installing NornicDB for normal embedded local mode
