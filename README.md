# Eshu

<p>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/eshu-hq/eshu?style=flat-square" alt="License"></a>
  <a href="https://github.com/eshu-hq/eshu/actions/workflows/test.yml"><img src="https://github.com/eshu-hq/eshu/actions/workflows/test.yml/badge.svg" alt="Tests"></a>
  <a href="docs/public/reference/code-coverage.md"><img src="https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Feshu-hq%2Feshu%2Fmain%2Fdocs%2Fpublic%2Freference%2Fcode-coverage-shield.json" alt="Go code coverage"></a>
  <a href="docs/public/index.md"><img src="https://img.shields.io/badge/docs-MkDocs-blue?style=flat-square" alt="Docs"></a>
  <a href="docs/public/mcp/index.md"><img src="https://img.shields.io/badge/MCP-compatible-green?style=flat-square" alt="MCP compatible"></a>
</p>

**Eshu is a self-hosted context graph for your engineering organization.** It
reads your code, infrastructure, dependencies, docs, and incidents, links them
into one map, and answers *"what breaks if we change this, who owns it, and how
do we know?"*, with the evidence attached.

Engineers ask in the Console, the CLI, or the HTTP API. AI assistants ask over
MCP (Model Context Protocol, the standard way AI tools call outside tools).
Every answer says how sure it is. When the evidence is missing, Eshu says so
instead of guessing.

New here? Read the [Glossary](docs/public/glossary.md) (8 words get you
started) or [Eshu for engineering leaders](docs/public/why-eshu.md#for-engineering-leaders-operations-privacy-and-maturity), a
5-minute tour that needs no install. Website: [geteshu.com](https://geteshu.com).

```mermaid
flowchart LR
  Code["Code & IaC\n(Git, Terraform, K8s, Helm)"] -->|"read-only facts"| Eshu["Eshu Context Graph\n(Postgres + Neo4j + eshu-api + eshu-mcp)"]
  Cloud["Cloud & Supply Chain\n(AWS, OCI, SBOMs, packages)"] -->|"read-only facts"| Eshu
  Ops["Docs, Advisories & Incidents\n(Jira, PagerDuty, OSV, NVD)"] -->|"read-only facts"| Eshu
  Eshu <-->|"queries & cited answers"| Eng["Engineers\n(Console, CLI, HTTP API)"]
  Eshu <-->|"MCP tool calls & truth envelopes"| AI["AI Assistants\n(Claude, Codex, Cursor, VS Code)"]
```

## How Eshu Differs

| If you already use... | ...you get | Eshu adds |
| --- | --- | --- |
| A service catalog such as Backstage | A hand-maintained list of services and owners | A map built *from* your repos, Terraform, and cloud, so it doesn't go stale. Your catalog becomes one more input. |
| Code search such as Sourcegraph | Fast text and symbol search across repos | Links from code to the deployment, cloud resource, owner, and incident it touches |
| Observability such as Datadog | Live metrics, logs, and traces | "What depends on this?" before you change it. Eshu reads observability metadata only and doesn't replace your monitoring. |
| An AI assistant such as Claude, Copilot, or Cursor on its own | A model guessing from the files you have open | Cited, labeled facts from across the organization, served to the assistant over MCP |

### When Not To Use Eshu

Don't use Eshu as a text search tool, a log store, or a metrics database. It
reads from tools like those and links what it finds. If you only need one
repository's text, your editor is simpler. Eshu also needs a running service
(Postgres plus Neo4j), so it pays off when questions cross repositories, teams,
or layers.

## See It

**How the pieces fit.** Sources feed intake and optional collectors, committing
versioned facts into Postgres. The ingester's embedded projector writes
source-local canonical nodes behind the shared Cypher seam, the reducer links
cross-source evidence into the Neo4j graph, and `eshu-api` reads both stores
directly to serve the Console, `eshu-mcp`, and `eshu-cli`.

![Eshu architecture: your systems feed intake services, eshu-workflow, and 20 read-only collectors (19 optional + 1 experimental). They emit facts into Postgres. The ingester's embedded projector writes source-local canonical nodes and the reducer links cross-source evidence into the Neo4j context graph. eshu-api reads Postgres and Neo4j directly and serves the Console UI, eshu-mcp, and eshu-cli. eshu-deploy runs the stack with Docker Compose or Helm.](docs/public/assets/eshu-architecture.svg)

**An answer you can check.** One MCP tool call returns the data plus a truth
envelope: how sure Eshu is, how fresh the evidence is, and what was left out.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/public/assets/mcp-evidence-envelope-dark.png">
  <img src="docs/public/assets/mcp-evidence-envelope-light.png" alt="An AI assistant asks what checkout-service depends on. The get_service_story MCP call returns data with two cited facts and a truth envelope: level exact, basis authoritative_graph, freshness fresh, truncated true, with one omitted section named. Illustrative envelope with synthetic demo data.">
</picture>

*Illustrative envelope, trimmed for space. Synthetic demo data.*

**The Console for people who don't write queries.** The home page lets anyone
ask in plain English and shows where each answer came from.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/public/assets/console-home-dark.png">
  <img src="docs/public/assets/console-home.png" alt="Eshu Console home page in demo mode, with a Prospect demo banner reading Demo fixtures only; no real workspace or customer data is being queried. It shows a What do you want to know? search box, audience filters, and suggested questions such as What does checkout-service do and who owns it?">
</picture>

*Console demo mode with built-in demo fixtures. No real workspace data.*

### Truth Labels

Every answer carries one of four wire-level `truth.level` labels (`exact`,
`derived`, `partial`, or `fallback`), reports `missing_evidence` when required
data is absent, or returns an `unsupported_capability` error when the active profile cannot answer accurately.

```mermaid
flowchart LR
  Q["Question via API, MCP, or CLI"] --> Check{"Active profile supports capability?"}
  Check -->|"Direct graph fact"| Exact["exact\n(trust as stated)"]
  Check -->|"Linked indexed evidence"| Derived["derived\n(cite and verify)"]
  Check -->|"Hit work budget"| Partial["partial\n(prefix + resume cursor)"]
  Check -->|"Exploratory lead only"| Fallback["fallback\n(verify before acting)"]
  Check -->|"Profile cannot answer"| Unsupported["unsupported_capability\n(refused, never guessed)"]
```

| Label / Outcome | What it means | What to do with it |
| --- | --- | --- |
| `exact` | Read straight from authoritative graph truth, such as a parsed call or a declared deployment. | Trust it as stated. |
| `derived` | Computed deterministically by linking indexed evidence. | Trust it; check the cited evidence for high-stakes changes. |
| `partial` | Eshu hit its work budget before proving the answer complete. You get the first rows plus a cursor to continue. | Page on, or narrow the question. |
| `fallback` | A useful lead from exploratory evidence, not authoritative for the question. | Treat it as a starting point and verify. |
| `unsupported_capability` (error) | This runtime profile can't answer the capability accurately, so Eshu refuses instead of guessing (missing data on a supported query reports `missing_evidence`). | Use a fuller profile, or enable the missing data source. |

See [Truth labels](docs/public/reference/truth-label-protocol.md) for the exact
contract.

## What Eshu Can Do

| Capability area | What you get |
| --- | --- |
| Code intelligence | Find symbols, callers, call chains, imports, inheritance, complexity, and dead-code candidates across 20 programming languages, plus Terraform, Kubernetes, Helm, and other infrastructure formats. <!-- capability-state: id=code_search.symbol_lookup state=general_availability --> <!-- product-claim: id=readme.code-intelligence.language-breadth --> |
| Organizational knowledge & doc truth | Connect repositories, Markdown and Confluence docs, Jira work items, PagerDuty incidents, service catalogs (Backstage, OpsLevel, Cortex), and observability metadata into one service story, and verify documentation claims against live repo and graph truth (`eshu docs verify`). <!-- capability-state: id=documentation_findings.list state=general_availability --> <!-- capability-state: id=incident.context.read state=general_availability --> <!-- product-claim: id=readme.org-knowledge.doc-truth --> |
| Code-to-cloud tracing | Trace source code toward cloud infrastructure, attach evidence to each observed hop, and report an explicit unresolved gap when required bridge evidence is missing. <!-- capability-state: id=code_to_cloud.trace_exposure_path state=general_availability --> <!-- product-claim: id=readme.code-to-cloud.evidence-continuity --> |
| Supply-chain traceability | Track dependencies across 13 package ecosystems, reconcile 4 advisory sources (CISA KEV, the Known Exploited Vulnerabilities catalog; FIRST EPSS, the Exploit Prediction Scoring System; OSV; and NVD), and follow SBOM (software bill of materials) attachments to container images by digest. Off by default: these reads come from optional collectors you enable with `ESHU_COLLECTOR_INSTANCES_JSON` plus provider credentials, and until then the supply-chain `list_*` tools return well-formed empty pages. <!-- capability-state: id=supply_chain.impact_findings.list state=gated --> <!-- product-claim: id=readme.supply-chain.default-gated --> |
| Vulnerability reachability | Go reachability via govulncheck <!-- capability-state: id=reachability.go.govulncheck state=general_availability -->; value-flow reachability for Python, TypeScript, and JavaScript <!-- capability-state: id=reachability.python.value_flow state=gated --> <!-- capability-state: id=reachability.typescript.value_flow state=gated --> <!-- capability-state: id=reachability.javascript.value_flow state=gated -->; bounded JVM reachability <!-- capability-state: id=reachability.jvm.bounded state=preview -->. <!-- product-claim: id=readme.reachability.summary state=unguarded --> |
| Security and IAM posture | Surface hardcoded secrets, secret-access paths, and IAM trust and privilege chains with the evidence behind each finding. <!-- capability-state: id=security.hardcoded_secrets state=general_availability --> <!-- capability-state: id=secrets_iam.secret_access_paths.list state=general_availability --> <!-- product-claim: id=readme.security-iam.evidence-backed-findings --> |
| Change-risk analysis | Ask for blast radius, shared dependencies, change surface, and direct versus transitive relationships before a change lands. <!-- capability-state: id=platform_impact.blast_radius state=general_availability --> <!-- product-claim: id=readme.change-risk.blast-radius --> |
| IaC and re-platforming | Find unmanaged resources, propose Terraform import plans, and compose multi-cloud re-platforming plans. <!-- capability-state: id=replatforming.plan.readiness state=general_availability --> <!-- product-claim: id=readme.replatforming.plan-readiness --> |
| AI assistant context | Serve indexed truth through 219 read-only MCP tools in the verified core catalog (`eshu-mcp` `v0.3.0` ships the 228-tool registry, or 224 when opt-in `ESHU_MCP_QUERY_PROFILE=production` is set, over Streamable HTTP `POST /mcp`, with `batch_call_tools` in router mode), so Claude, Codex, Cursor, VS Code, Antigravity, and other clients answer with evidence instead of guessing. <!-- capability-state: id=capability_catalog.list state=general_availability --> <!-- product-claim: id=readme.mcp-tool-count.indexed-truth --> |
| Operations visibility | Track ingestion, reducer queues, graph writes, runtime drift, freshness, health, metrics, traces, and logs. <!-- capability-state: id=freshness.changed_since state=general_availability --> <!-- product-claim: id=readme.operations-visibility.freshness --> |
| Extensibility | Add parsers, collectors, package-registry sources, Terraform providers, and language support with fixture-backed tests. |

IaC means infrastructure as code (Terraform, Helm, Kubernetes manifests). The
Go code coverage badge links to an advisory package report. It is one signal,
not a replacement for end-to-end fixture and replay verification.

## Quickstart

> [!WARNING]
> Every path below is for local development and evaluation. The Compose stacks
> ship placeholder passwords and a publicly known encryption key (the default
> `compose/docker-compose.yaml` binds host ports to `127.0.0.1`, while the
> source-build `compose/docker-compose.neo4j.yml` publishes host ports on all
> interfaces). Don't run them on a shared or untrusted network. For a shared
> service, use Helm from
> [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

```mermaid
flowchart LR
  Step1["1. Try the demo\n(eshu demo up, zero credentials)"] --> Step2["2. Connect your stack\n(Docker Compose or Helm)"]
  Step2 --> Step3["3. Wire AI assistants\n(eshu mcp setup)"]
```

### Start with the zero-credential demo

Want a live, truth-labeled answer in minutes with no provider credentials?
Install the standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli)
binary (`v0.2.3+`), clone `eshu` and `eshu-deploy`, and launch the synthetic
demo organization:

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh \
  | ESHU_VERSION=v0.2.3 sh
export PATH="$HOME/.local/bin:$PATH"

git clone https://github.com/eshu-hq/eshu.git
git clone https://github.com/eshu-hq/eshu-deploy.git
export ESHU_REPO_ROOT="$PWD/eshu"

cd eshu-deploy
eshu demo up
```

`eshu demo up` boots `compose/docker-compose.demo.yaml` under its own Compose
project (`eshu-demo`), waits until indexing and reducer queues drain, and
prints your first truth-labeled answer. Clean everything up (containers,
volumes, and networks) with `eshu demo down`. See
[Demo mode](docs/public/getting-started/first-five-questions.md#start-the-demo-stack).

### Run on your own repositories (Docker Compose with Neo4j)

Docker Compose with Neo4j is the supported path for both local evaluation and
local Eshu development. You need Docker with Compose v2, `git`, and enough
Docker memory for about ten containers (see [Sizing](docs/public/operate/health-checks.md#default-footprint-and-sizing)).

The default stack (`compose/docker-compose.yaml`) runs **Neo4j**, Postgres,
and the published pre-built images (`ghcr.io/eshu-hq/eshu:0.1.0`,
`ghcr.io/eshu-hq/eshu-api:0.7.0`, `ghcr.io/eshu-hq/eshu-mcp:0.3.0`), so you
only need an `eshu-deploy` checkout and there is no source build:

```bash
git clone https://github.com/eshu-hq/eshu-deploy.git
cd eshu-deploy

export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src/my-repos"  # absolute path; each repo needs a .git directory
export ESHU_API_KEY="$(openssl rand -hex 24)"          # shared key for the API and MCP

docker compose -f compose/docker-compose.yaml up -d
curl -fsS http://localhost:8080/health    # HTTP API
curl -fsS http://localhost:8081/healthz   # MCP server
eshu first-run                            # confirm readiness and run your first bounded query
```

Developing Eshu itself and want containers built from your local `eshu`
checkout? Clone both repositories, set `ESHU_REPO_ROOT`, and start the
source-build Neo4j Compose file instead (the first build compiles from source
and takes several minutes):

```bash
git clone https://github.com/eshu-hq/eshu.git
git clone https://github.com/eshu-hq/eshu-deploy.git

export ESHU_REPO_ROOT="$PWD/eshu"                      # where the Dockerfile lives
export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src/my-repos"  # absolute path; each repo needs a .git directory
export ESHU_API_KEY="$(openssl rand -hex 24)"          # shared key for the API and MCP

cd eshu-deploy
docker compose -f compose/docker-compose.neo4j.yml up -d --build
```

The HTTP API listens on port `8080` and the MCP server on port `8081`. A healthy
process doesn't mean indexing is done: run `eshu first-run` or follow
[First successful run](docs/public/getting-started/first-successful-run.md) to
confirm the index finished and the reducer queue drained. See the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
for all Compose files and overlays. For shared Kubernetes deployments, see the
[Helm quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md).

### Connect your AI assistant

The default Docker Compose stack (`compose/docker-compose.yaml`) runs
`ghcr.io/eshu-hq/eshu-mcp:0.3.0`, which serves Streamable HTTP at
`http://localhost:8081/mcp` with 228 read-only tools and the 3-tool router
(`find_tool`, `call_tool`, `batch_call_tools`). Send your `ESHU_API_KEY` as a
bearer token:

**Claude Code**

```bash
claude mcp add --transport http eshu http://localhost:8081/mcp \
  --header "Authorization: Bearer $ESHU_API_KEY"
```

**Cursor** (`.cursor/mcp.json`)

```json
{
  "mcpServers": {
    "eshu": {
      "url": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${env:ESHU_API_KEY}" }
    }
  }
}
```

**VS Code** (`.vscode/mcp.json`)

```json
{
  "inputs": [
    { "type": "promptString", "id": "eshu-api-key", "description": "Eshu API key", "password": true }
  ],
  "servers": {
    "eshu": {
      "type": "http",
      "url": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${input:eshu-api-key}" }
    }
  }
}
```

**Antigravity** (`~/.gemini/antigravity/mcp_config.json`, opened from the MCP servers panel)

```json
{
  "mcpServers": {
    "eshu": {
      "serverUrl": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${env:ESHU_API_KEY}" }
    }
  }
}
```

You can also generate these snippets with standalone `eshu-cli` (`v0.2.3+`):
`eshu mcp setup --hosted --platform <client> --auth shared-key`.

> **Which endpoint am I using?** The snippets above target the default
> pre-built Compose stack (`compose/docker-compose.yaml`) and Helm deployments
> running standalone `ghcr.io/eshu-hq/eshu-mcp:0.3.0` over Streamable HTTP at
> `POST /mcp` (228 tools, or 224 under `ESHU_MCP_QUERY_PROFILE=production`,
> with the 3-tool router `find_tool`, `call_tool`, `batch_call_tools`). If you
> run the source-build Compose stack (`compose/docker-compose.neo4j.yml`), its
> `eshu/Dockerfile` currently embeds `eshu-mcp` `0.2.18`, which serves legacy
> HTTP+SSE at `http://localhost:8081/sse` (`GET /sse` + `POST /mcp/message`)
> with 180 tools and the 2-tool router (`find_tool`, `call_tool`); see
> [Connect MCP](docs/public/mcp/index.md#copy-paste-client-configs) for `/sse`
> and `mcp-remote` snippets.

Then ask your assistant to list the indexed repositories. Claude Code stores
the header in its MCP config, so prefer a scoped token on shared machines; see
[MCP client authentication](docs/public/operate/mcp-client-auth.md). To keep the
tool list short, set `ESHU_MCP_TOOL_SURFACE=router` on the MCP server. Router
mode shows 3 router tools on `eshu-mcp` `v0.3.0` (`find_tool`, `call_tool`,
`batch_call_tools`) and 2 on embedded `0.2.18` (`find_tool`, `call_tool`). The
default surface is `full`. See [Connect MCP](docs/public/mcp/index.md).

### Option 1: prebuilt `eshu` CLI binary (no Go toolchain)

The release installer puts a SHA256-verified standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli) binary in `~/.local/bin`
across all 4 release targets (Linux `x86_64`/`arm64`, macOS `arm64`/`x86_64`),
verified against `SHA256SUMS` (with `SHA256SUMS.txt` fallback for pinned
earlier `eshu-cli` tags):

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh \
  | ESHU_VERSION=v0.2.3 sh
export PATH="$HOME/.local/bin:$PATH"
eshu --version
```

Use it to query a running Compose or hosted stack (`ESHU_SERVICE_URL`, default
`http://localhost:8080`), generate IDE MCP snippets (`eshu mcp setup --hosted
--platform claude|cursor|vscode|codex|antigravity|generic`), inspect MCP tools
(`eshu mcp tools`), run `eshu vuln-scan`, or launch the demo stack (`eshu demo
up` from an `eshu-deploy` checkout, which probes
`./compose/docker-compose.demo.yaml`).

See [Demo mode](docs/public/getting-started/first-five-questions.md#start-the-demo-stack).

### Option 2: build helper binaries from source (embedded local mode unvalidated)

For local Eshu development, use Docker Compose with Neo4j
(`compose/docker-compose.neo4j.yml` above). The embedded local binary mode
(`eshu graph start` and workspace-local `eshu mcp start` over embedded
NornicDB) is **not currently validated** — it requires validating NornicDB (or
another embedded graph backend) before it is ready for routine local
development.

If you need locally compiled core binaries (`eshu index`, `eshu admin`, or
helper runtimes on `PATH`) for host CLI indexing against Compose stores or
explicit NornicDB validation work, you need Go 1.26.x (pinned in `go/go.mod`),
a C compiler for CGO (Xcode Command Line Tools on macOS, `build-essential` on
Debian or Ubuntu), and outbound GitHub access:

```bash
git clone https://github.com/eshu-hq/eshu.git && cd eshu
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

See [Local binaries](docs/public/run-locally/index.md#local-binaries-unvalidated) for current
status and details.

### Which `eshu` binary?

The user-facing CLI has completed its move out of core into standalone
[eshu-cli](https://github.com/eshu-hq/eshu-cli):

- **Standalone `eshu-cli`** (installed by `scripts/install.sh`, `v0.2.3+`) owns
  all user CLI commands with full parity: repository queries, API reads,
  `eshu mcp setup`, `eshu mcp tools`, `eshu demo`, `eshu demo-benchmark`,
  `eshu docs verify` (backed by core's versioned
  `specs/docs-truth-surface.v1.json`; `--persist` stays core-internal),
  `eshu vuln-scan` (`provider-parity`, configured-service `repo`, and automatic
  local-runtime `repo` startup over core's redacted `local-host/v1` subprocess
  protocol), plus `scan`, `first-run`, `first-run-benchmark`, `hosted-setup`,
  `hosted-onboard`, `assistant`, `investigation`, `evidence`,
  `evidence-packet-dogfood`, and `competitive-parity`.
- **Core `eshu`** (built from this repository) owns local runtime, indexing,
  admin, and component commands (`admin`, `api`, `component`, `graph`, `index`,
  `install`, `mcp start`, `serve`, `watch`, and `w`). Superseded user commands
  were retired from core `main`; in `eshu-cli`, only the 4 core-retained stubs
  (`admin`, `graph`, `watch`, `w`) point back to the core `eshu` binary.

Both core `eshu` and standalone `eshu-cli` install a binary named `eshu`. If you
keep both on one machine, check your `PATH` order (`which -a eshu`) or install
`eshu-cli` under a distinct alias.

To write your own collector, use the GA Go modules in
[eshu-sdk](https://github.com/eshu-hq/eshu-sdk) (`github.com/eshu-hq/eshu-sdk/collector`,
`.../factschema`, and siblings). See
[Community extension authoring](docs/public/extend/community-extension-authoring.md).

## Pick Your Path

| You are... | Start here | Then |
| --- | --- | --- |
| **An engineering leader or non-engineer** (no install) | [Eshu for engineering leaders](docs/public/why-eshu.md#for-engineering-leaders-operations-privacy-and-maturity) | [Why Eshu](docs/public/why-eshu.md) · [Use cases](docs/public/why-eshu.md#real-world-use-cases) · [Glossary](docs/public/glossary.md) |
| **A platform, DevOps, or SRE operator** | [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) · [Helm on Kubernetes](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/index.md) | [Architecture](docs/public/architecture.md) · [Sizing](docs/public/operate/health-checks.md#default-footprint-and-sizing) · [Backup and restore](docs/public/operate/graph-rebuild-from-facts.md#what-to-back-up-and-restore-order) · [Operate Eshu](docs/public/operate/index.md) |
| **A developer or AI-agent builder** | [Connect MCP](docs/public/mcp/index.md) | [MCP reference](docs/public/reference/mcp-reference.md) · [HTTP API](docs/public/reference/http-api.md) · [CLI reference](docs/public/reference/cli-reference.md) · [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) |
| **A contributor** | [Contributing](CONTRIBUTING.md) | [Developer & testing guide](DEVELOPING.md) · [Code with agents](docs/public/contributing.md#coding-with-ai-agents) |

## How Eshu Was Built with 100% AI

Eshu's code and tests are written by AI coding agents. A human maintainer owns
the architecture, the data invariants, and every release decision, and sets
the problems the agents work on.

- **Golden corpora and replay.** Parsers and correlations run against fixed
  sample repositories with known-correct answers, plus deterministic replay
  suites that must reproduce the same result on every run.
- **Live integration gates.** Changes that touch storage or the graph run
  against real Postgres and Neo4j instances, not only mocks.
- **Independent review.** Every change is reviewed before merge by a model
  from a different provider than the one that wrote it.
- **Zero-bypass CI.** Formatting, lint, race, mutation and dead-code checks,
  security scans, and claim-ledger checks must pass; a failing check gets
  fixed, never skipped.

See [How Eshu proves itself](docs/public/concepts/ifa-conformance-platform.md#the-proof-landscape),
[Contributing](CONTRIBUTING.md), and [Developing & Testing](DEVELOPING.md).

## Maturity At A Glance

Core `v0.1.0` is Eshu's first 0.1.x core release (and the first release >= 0.0.5),
and the project is still on `0.x` lines. Pin versions and read the release
notes before upgrading.

| Area | Status |
| --- | --- |
| Local Docker Compose stack | Supported path for local development and evaluation with Neo4j + Postgres (via [eshu-deploy](https://github.com/eshu-hq/eshu-deploy): `compose/docker-compose.yaml` for pre-built images, `compose/docker-compose.neo4j.yml` for local source builds) |
| Kubernetes (Helm) | Chart 0.1.0 (oci://ghcr.io/eshu-hq/charts/eshu --version 0.1.0); see the [Helm quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md) |
| Graph backend | Neo4j is the only validated graph backend (used by both Helm deployments and local Docker Compose). Embedded NornicDB is unvalidated and deferred until a future embedded backend is qualified. |
| HTTP API and MCP server | Supported |
| Embedded local binary mode (`eshu graph start` / local stdio MCP) | Unvalidated (requires validating NornicDB or another embedded graph backend); use Docker Compose with Neo4j for local development for now |
| Standalone CLI (`eshu-cli`) & core `eshu` | Standalone `eshu-cli` (`v0.2.3+`, installed by `scripts/install.sh`) ships full user CLI parity (`mcp setup`, `mcp tools`, `demo`, `demo-benchmark`, `docs verify`, `vuln-scan` with configured-service and automatic local-runtime modes, `scan`, `first-run`, `hosted-setup`, `hosted-onboard`, `assistant`, `investigation`, `evidence`, and benchmark commands); core `eshu` owns admin, graph, index, `mcp start`, watch, and component commands |
| Workflow coordinator (`eshu-workflow`) | Runs as the standalone [eshu-workflow](https://github.com/eshu-hq/eshu-workflow) planning and scheduling service (in-tree coordinator retired from core) |
| Optional collectors | Varies; see [Collector and reducer readiness](docs/public/reference/collector-reducer-readiness.md) |

## How It Works

Parsers and collectors read your repositories, docs, infrastructure, images,
packages, and runtime signals, committing versioned facts into Postgres. Hosted
collectors and webhooks never write the graph directly. Behind the shared
Cypher seam, the ingester's embedded projector (or standalone `eshu-projector`)
writes source-local canonical nodes, and the reducer (`eshu-reducer`) claims
queued work to materialize cross-source correlations, shared edges, replay,
repair, and Postgres read models. `eshu-api` reads both stores directly, and
the Console, `eshu-mcp`, and `eshu-cli` all reach your data through it, so
every surface returns the same answer.

Read [How Eshu works](docs/public/concepts/how-it-works.md),
[Architecture](docs/public/architecture.md) (including what runs where), and
[REPOSITORIES.md](REPOSITORIES.md) for one line on each of the 33 product
repositories.

## Documentation

- **Get started:** [Start here](docs/public/start-here.md), [First successful run](docs/public/getting-started/first-successful-run.md), [Demo mode](docs/public/getting-started/first-five-questions.md#start-the-demo-stack), [Run locally](docs/public/run-locally/index.md)
- **Use:** [Tutorials](docs/public/tutorials/index.md), [How-to guides](docs/public/use/index.md), [All guides](docs/public/use/index.md#all-task-guides)
- **Understand:** [Why Eshu](docs/public/why-eshu.md), [Use cases](docs/public/why-eshu.md#real-world-use-cases), [Architecture](docs/public/architecture.md), [Flow atlas](docs/public/concepts/flows/index.md), [Glossary](docs/public/glossary.md)
- **Run in production:** [Deploy Eshu](docs/public/deployment/index.md), [Operate Eshu](docs/public/operate/index.md), [Configuration](docs/public/reference/environment-variables.md#configuration-surfaces), [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
- **Reference:** [Reference home](docs/public/reference/index.md), [CLI](docs/public/reference/cli-reference.md), [HTTP API](docs/public/reference/http-api.md), [MCP](docs/public/reference/mcp-reference.md)
- **Extend and contribute:** [Extend Eshu](docs/public/extend/index.md), [Decisions](docs/public/decisions/index.md), [Contributing](CONTRIBUTING.md), [Security policy](SECURITY.md), [Changelog](CHANGELOG.md)

## Development

Build and test from the Go module root: `cd go && go test ./cmd/eshu -count=1`.
From the repository root, `make help` lists targets, `make pre-push` runs the
fast checks, and `make prove` needs no credentials. Most code lives in
[go/](go/), the Console in [apps/console/](apps/console/), runnable demos and
reference extensions in [examples/](examples/), and these docs in
[docs/public/](docs/public/). See [DEVELOPING.md](DEVELOPING.md).

Eshu is MIT-licensed ([LICENSE](LICENSE)), self-hosted, and sends no vendor
telemetry. When you turn observability on, it exports only to the OTLP and
Prometheus targets you configure.
