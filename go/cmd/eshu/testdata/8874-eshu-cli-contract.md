# #8874 eshu-cli contract (post-cutover record)

Refs #8874, #9671, part of #6707. Status: destination populated and in-tree
superseded user commands removed.

## Scope

Base: `origin/main` following the step-1 census (#9361), destination
population in `eshu-hq/eshu-cli` (Tier-1 `#23`, Tier-2 repoint `#25`, Tier-3
`#26`; releases `v0.1.0`/`v0.1.1`; parity pin `960206d657`; cutover serving
proof against QA `eshu:sha-0772ee6913`), and Wave 2A in-tree removal
(`#9671`). This record pins the versioned contract `eshu-hq/eshu-cli`
publishes alongside the retained core utility surface in `go/cmd/eshu`:
core<->CLI version pairs, credential handling, demo asset distribution, the
local-host entrypoint boundary, and the install filesystem and fail-closed
source policy seam.

Destination state: `eshu-hq/eshu-cli` is populated and cut over (superseding
the pre-population README-only note from `#11314`). The superseded EXTRACT and
STUB user commands and their zero-caller `go/internal/cli/*` packages have been
removed from `eshu`; `go/cmd/eshu` retains only core-only repair, extension
host, local supervisor, bootstrap-index, and runtime launcher commands.

Migration stage: `cutover-complete` (formerly `planned`), per
`docs/internal/design/eshu-ecosystem-repository-migration.md`
(`eshu-cli` owns user-facing CLI commands and their supported API/MCP
clients; core-only bootstrap, repair, local supervisor, and extension-host
commands stay in `eshu`).

## Extraction surface

`eshu-cli` owns the census EXTRACT/STUB user-facing families removed from
`go/cmd/eshu/` in `#9671`. Core `go/cmd/eshu/` retains:
- core-only repair (`admin`),
- local extension-host and `#8909` grant-gated conformance (`component`),
- local supervisor lifecycle (`graph`, `watch`, `w`, hidden `local-host`),
- local backend install seam and fail-closed policy (`install nornicdb` / `go/internal/cli/graphinstall`),
- core bootstrap-index and runtime delegates (`index`, `api start`, `mcp start`, `serve start`),
- standard Cobra plumbing (`version`, `help`, `completion`).

`client.go` with the envelope MIME `application/eshu.envelope+json`,
`output.go`, `contract.go` (`traceExitCode`, `traceErrorCodeFromTransport`),
and `go/internal/cli/config` stay in core to support `admin` and `component`
API clients.

## Version basis

The CLI reports `buildinfo.AppVersion()`: linker-injected release
versions win, `go install` module versions second, source builds print
`dev` (`eshu --version` prints `Eshu <buildinfo.AppVersion()>`).
Component-to-core compatibility pins through `--core-version` and
`ESHU_COMPONENT_CORE_VERSION`, honored since the component core-version
fix: a CLI install verifies the manifest against the core release it
talks to instead of ignoring the pin.

Wire parity is the envelope MIME plus the apierr status crossing plus
the shared exit table in `contract.go` (`traceExitCode`): `0` success,
`1` generic, `2` invalid argument / not found / scope errors, `3`
ambiguous, `4` index-building / stale, `5` degraded / partial,
`6` unsupported capability.

## Compatibility matrix

Single tested pair at initial independent release (v0.1.x). This compatibility
matrix converges oldest and newest on the paired cutover baseline; independent
releases widen the range only with tested pairs recorded in `eshu-deploy`
(`#8871`).

| Component | Oldest supported | Newest tested |
| --- | --- | --- |
| eshu core (cutover pair) | `Eshu <buildinfo.AppVersion()>` (`sha-0772ee6913`+) | same-tree `Eshu <buildinfo.AppVersion()>` |
| eshu-cli (satellite) | `eshu-hq/eshu-cli` `v0.1.0` | `eshu-hq/eshu-cli` `v0.1.1` (parity pin `960206d657`) |
| Component manifests | `--core-version` / `ESHU_COMPONENT_CORE_VERSION` equal to the core release | as oldest |
| Demo overlay | `docker-compose.demo.yaml` with `ESHU_DEMO_COMPOSE_FILE` seam | as oldest |
| Demo manifest | `specs/demo-first-answers.v1.yaml` | as oldest |

The demo CLI<->Compose<->core-image version triple lives in the
#8871 matrix; this record carries the core/CLI boundary of that seam.

## Credential handling

No credential material lives in this repository or in `eshu-hq/eshu-cli`. The
CLI resolves `ESHU_API_KEY` in flags -> profile (`cliconfig.ResolveValue`) ->
env -> default order and sends it as an `Authorization: Bearer` header;
`config validate` (now in `eshu-cli`) checks every `ESHU_*` value against the
env registry. `mcp setup` (now in `eshu-cli`) wires the per-user
`ESHU_MCP_TOKEN` Bearer [REDACTED] reference into IDE snippets and verifies
posture without persisting the secret. Component trust falls back to
`ESHU_COMPONENT_TRUST_MODE`, `ESHU_COMPONENT_ALLOW_IDS`,
`ESHU_COMPONENT_ALLOW_PUBLISHERS`, `ESHU_COMPONENT_REVOKE_IDS`,
`ESHU_COMPONENT_REVOKE_PUBLISHERS`, and `ESHU_COMPONENT_CORE_VERSION` when the
matching flags are absent. Vulnerability response ownership for the extracted
stream is NOT_CHECKED: `eshu-cli` tracks security-response ownership in its
own repository policy.

## Demo asset split

The `demo` command (`up`, `status`, `down` plus `demo-benchmark`) moved to
`eshu-cli` and has been removed from `go/cmd/eshu`. The Compose assets
(`docker-compose.demo.yaml` and fragments), the question manifest pin
(`specs/demo-first-answers.v1.yaml`), and the tested CLI<->Compose<->core-image
triple moved to `eshu-deploy` under #8871. The cross-repo seam is
`ESHU_DEMO_COMPOSE_FILE`: an operator-set override wins outright and the value
is handed to `docker compose -f`; the demo project default is `eshu-demo`. The
manifest path `specs/demo-first-answers.v1.yaml` stays the committed acceptance
oracle for the five demo questions.

## Local-host entrypoint

`local-host` is hidden and stays in `eshu`: registration, flag reading, and
signal handling only, with the supervisor and protocol logic in
`go/internal/cli/localsupervisor`. It exposes five hidden subcommands:

- `watch` and `mcp-stdio` — internal re-exec targets for the retained
  `graph start`, `watch`, `w`, and `mcp start` (stdio) commands
  (`eshu local-host watch <workspace-root>` through `procexec`).
- `handshake`, `session`, and `bootstrap-index` — the versioned
  `local-host/v1` wire protocol (`#13313`) consumed by `eshu-cli`:
  - `eshu local-host handshake --protocol local-host/v1` validates the protocol
    and emits one compact JSON line announcing version `1` and the supported
    commands `["handshake","session","bootstrap-index"]`.
  - `eshu local-host session --protocol local-host/v1 [--profile local_authoritative] <workspace-root>`
    attaches to an existing healthy local workspace owner or starts one
    (defaulting `ESHU_GRAPH_BACKEND=neo4j` when unset), validates profile and
    Neo4j backend compatibility, spawns a one-shot loopback `eshu-api` with
    owner-derived `ChildEnv` confined inside core, emits ONE redacted
    single-line JSON discovery record to `stdout` (zero Postgres DSNs,
    passwords, tokens, or raw env vars), and blocks until signal cancellation
    or `stdin` EOF before tearing down the one-shot `eshu-api` (and the owner
    only if this session started it).
  - `eshu local-host bootstrap-index --protocol local-host/v1 <workspace-root> [-- <bootstrap-args...>]`
    attaches to the healthy running local owner (failing closed if absent or
    unhealthy), builds `ChildEnv` internally inside core, runs
    `eshu-bootstrap-index` resolved via `PATH`, streams stdout/stderr directly,
    and propagates exit status.

`graph`, `watch`, and `w` remain RETAIN in core alongside `local-host`.

## Install filesystem and source contract

`install nornicdb` and `go/internal/cli/graphinstall` stay pinned in core
alongside `graph upgrade` so the managed-home filesystem seam and fail-closed
source policy remain directly tested in-tree while `eshu-cli` mirrors the same
contract. `graph upgrade` accepts the same `--from`/`--sha256` source flags and
stays in core under the census RETAIN `graph` row (sidecar lifecycle). The
managed home resolves from `ESHU_HOME` when set (leading `~` expanded per
`doc.go`/`layout.go`), otherwise per platform; it is not `~/.eshu` on any of
them. The installed binary name is `nornicdb-headless`, installed at
`<home>/bin/nornicdb-headless`, and the install manifest is
`<home>/graph-backends/nornicdb/manifest.json`. Headless stays the default
laptop artifact; full binaries install only through an explicit `--from`
source. The version probe is `<binary> version` parsing `NornicDB <version>`:
`graphinstall` never executes a binary itself, so callers supply their own
`VersionReader` (wired here to `ReadGraphVersion` in `localsupervisor`; a nil
reader is rejected before any work). Remote `http`/`https` sources require
`--sha256` with the independently verified artifact checksum:
`remote nornicdb sources require --sha256`. `--full` with `--from` is rejected:
`--full is reserved for future no-argument release installs`. The cobra flags
and exit-code mapping stay in `go/cmd/eshu` (`package main`,
`runInstallNornicDB`) while verification and install live in
`go/internal/cli/graphinstall`. The supported CLI<->core-host pair lives in the
#8871 matrix.

## Cutover verification

`go/cmd/eshu/cli_extraction_contract_test.go` and
`go/cmd/eshu/cli_extraction_inventory_test.go` pin every section above to the
tree: record anchors, envelope MIME and exit table, live Bearer [REDACTED] and
Accept headers, the hidden `local-host` boundary with its `watch`, `mcp-stdio`,
and `local-host/v1` (`handshake`, `session`, `bootstrap-index`) subcommands,
the install filesystem seam with its fail-closed source policy and
version-reader boundary, non-empty version reporting, and the post-removal
survivor surface (failing closed if any retired EXTRACT/STUB user command is
re-added to `go/cmd/eshu`).

NOT_CHECKED: vulnerability-response ownership inside `eshu-hq/eshu-cli`.
