# Graph Backend Installation

Neo4j is the only validated graph backend for Eshu today — used by both Helm
deployments and local Docker Compose in
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
(`compose/docker-compose.yaml` for pre-built images, and
`compose/docker-compose.neo4j.yml` to build from a local `eshu` checkout). Run
Neo4j 5.23 or later (or start Docker Compose), set `ESHU_GRAPH_BACKEND=neo4j`,
and point the graph connection variables at it.

!!! warning "Embedded and process-mode NornicDB are not currently validated"
    NornicDB is not supported for deployment and is **not currently validated**
    for local development. Use Docker Compose with Neo4j for local development
    until NornicDB or another embedded graph backend is qualified.

Use the rest of this page only when you are explicitly testing or qualifying a
separate NornicDB binary in process mode. When built by the checkout installer
with `-tags nolocalllm`, `eshu graph start` runs embedded NornicDB inside the
owner `eshu` process.

For start, stop, status, logs, and upgrades, use
[Graph Backend Operations](graph-backend-operations.md).

## When To Install

| Scenario | Separate NornicDB install? | Path |
| --- | --- | --- |
| Docker Compose (supported local path) | No | Compose provides the Neo4j graph service (`compose/docker-compose.yaml` or `compose/docker-compose.neo4j.yml` in `eshu-deploy`). |
| Kubernetes or Helm | No | The deployment provides the Bolt-compatible Neo4j graph endpoint. |
| Neo4j (standalone) | No | Run Neo4j 5.23 or later separately and set graph connection variables (required for GQL `SHORTEST` and scoped `CALL` subqueries, #6782). |
| Local binary mode (unvalidated embedded NornicDB) | No | Built with `./scripts/install-local-binaries.sh` (`eshu graph start`); not currently validated for routine local development. |
| Specific NornicDB build testing | Yes | Select process mode and point at the binary. |

`ESHU_GRAPH_BACKEND` selects the backend (`neo4j` or `nornicdb`). Neo4j is the
only validated canonical backend (set `ESHU_GRAPH_BACKEND=neo4j`, which both
the Helm chart and default Docker Compose set); NornicDB is unvalidated and
retained only as the unset runtime fallback for local binary testing. Invalid
values fail startup.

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
