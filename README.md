# Eshu

<p>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/eshu-hq/eshu?style=flat-square" alt="License"></a>
  <a href="https://github.com/eshu-hq/eshu/actions/workflows/ci.yml"><img src="https://github.com/eshu-hq/eshu/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="docs/public/reference/code-coverage.md"><img src="https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Feshu-hq%2Feshu%2Fmain%2Fdocs%2Fpublic%2Freference%2Fcode-coverage-shield.json" alt="Go code coverage"></a>
  <a href="docs/public/index.md"><img src="https://img.shields.io/badge/docs-MkDocs-blue?style=flat-square" alt="Docs"></a>
  <a href="docs/public/mcp/index.md"><img src="https://img.shields.io/badge/MCP-compatible-green?style=flat-square" alt="MCP compatible"></a>
</p>

**Eshu is a self-hosted context graph for your engineering organization.** It
reads your code, infrastructure, dependencies, docs, and incidents, links them
into one map, and answers *"what breaks if we change this, who owns it, and how
do we know?"*, with the evidence attached.

Engineers ask in the Console, the CLI, or the HTTP API. AI assistants ask over
MCP (Model Context Protocol). Every answer carries a truth label; when evidence
is missing, Eshu says so instead of guessing.

New here? Read the [Glossary](docs/public/glossary.md) or
[Eshu for engineering leaders](docs/public/why-eshu.md#for-engineering-leaders-operations-privacy-and-maturity)
(5-minute tour, no install). Website: [geteshu.com](https://geteshu.com).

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
| A service catalog (Backstage) | A hand-maintained list of services and owners | A map built *from* your repos, Terraform, and cloud so it stays current; your catalog becomes one more input. |
| Code search (Sourcegraph) | Fast text and symbol search across repos | Links from code to deployments, cloud resources, owners, and incidents. |
| Observability (Datadog) | Live metrics, logs, and traces | "What depends on this?" before you change it (metadata-only reads; does not replace monitoring). |
| An AI assistant (Claude, Copilot, Cursor) | A model guessing from open files | Cited, truth-labeled facts from across the organization over MCP. |

**When not to use Eshu:** Don't use Eshu as a text search engine, log store, or
metrics database. It pays off when questions cross repositories, teams, or
layers and justify running Postgres plus Neo4j.

## See It

**How the pieces fit.** Read-only collectors observe repositories, cloud
accounts, and tools, committing immutable facts into Postgres. The ingester's
projector writes source-local nodes and `eshu-reducer` links cross-source
correlations into Neo4j. `eshu-api` reads both stores directly so the Console,
`eshu-cli`, and `eshu-mcp` always return the same answer. See
[How Eshu works](docs/public/concepts/how-it-works.md),
[Architecture](docs/public/architecture.md), and
[REPOSITORIES.md](REPOSITORIES.md).

![Eshu architecture: your systems feed intake services, eshu-workflow, and 23 read-only collectors (1 core Git + 21 optional + 1 experimental). They emit facts into Postgres. The ingester's embedded projector writes source-local canonical nodes and the reducer links cross-source evidence into the Neo4j context graph. eshu-api reads Postgres and Neo4j directly and serves the Console UI, eshu-mcp, and eshu-cli. eshu-deploy runs the stack with Docker Compose or Helm.](docs/public/assets/eshu-architecture.svg)

**An answer you can check.** One MCP tool call returns the data plus a truth
envelope: how sure Eshu is, how fresh the evidence is, and what was left out.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/public/assets/mcp-evidence-envelope-dark.png">
  <img src="docs/public/assets/mcp-evidence-envelope-light.png" alt="An AI assistant asks what checkout-service depends on. The get_service_story MCP call returns data with two cited facts and a truth envelope: level derived, capability platform_impact.context_overview, basis hybrid, freshness fresh, truncated true, with one omitted section named. Illustrative envelope with synthetic demo data.">
</picture>

*Illustrative envelope, trimmed for space. Synthetic demo data.*

**The Console for visual exploration.** Explore code-to-cloud blast radius,
provenance chains, and truth labels across services, repositories, security,
and Kubernetes without writing queries.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/public/assets/console-home-dark.png">
  <img src="docs/public/assets/console-home.png" alt="Eshu Console Atlas workspace in Fixtures demo mode showing the 420-repository synthetic fleet, the Blast Graph for checkout-api connecting repository, Kubernetes deployment, RDS database, downstream services, CVE, and on-call schedule, and the right-hand Inspector Drawer with a truth-labeled provenance chain.">
</picture>

*Console Atlas workspace running on built-in 420-repository synthetic Fixtures demo data. No real workspace data.*

### Truth Labels

Every answer carries a wire-level `truth.level` (`exact`, `derived`, `partial`,
or `fallback`), reports `missing_evidence` when required data is absent, or
returns `unsupported_capability` when the active profile cannot answer
accurately. See [Truth labels](docs/public/reference/truth-label-protocol.md).

| Label / Outcome | What it means | What to do with it |
| --- | --- | --- |
| `exact` | Read straight from authoritative graph or durable semantic truth. | Trust it as stated. |
| `derived` | Computed deterministically by linking indexed evidence. | Trust it; inspect cited evidence for high-stakes changes. |
| `partial` | Hit work budget before proving completeness; returns ordered prefix + resume cursor. | Page on, or narrow the question. |
| `fallback` | Exploratory lead, not authoritative for the question. | Treat as a starting point and verify. |
| `unsupported_capability` | Active runtime profile cannot answer accurately (missing data reports `missing_evidence`). | Use a fuller profile or enable the missing source. |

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
| AI assistant context | Serve indexed graph evidence to Claude, Codex, Cursor, VS Code, and Antigravity over Streamable HTTP MCP (230 read-only tools in `eshu-mcp` `v0.3.2`, or a 3-tool router mode to keep agent context small). See the [MCP reference](docs/public/reference/mcp-reference.md) for profile and catalog counts. <!-- capability-state: id=capability_catalog.list state=general_availability --> <!-- product-claim: id=readme.mcp-tool-count.indexed-truth --> |
| Operations visibility | Track ingestion, reducer queues, graph writes, runtime drift, freshness, health, metrics, traces, and logs. <!-- capability-state: id=freshness.changed_since state=general_availability --> <!-- product-claim: id=readme.operations-visibility.freshness --> |
| Extensibility | Add declarative `correlation-pack/v1` rule packs ([authoring guide](docs/public/guides/correlation-pack-authoring.md), [starter template](templates/rule-pack/)), parsers, collectors, package-registry sources, Terraform providers, and language support with fixture-backed tests. |

## Quickstart

### Option 1: 60-Second Local Mode (zero Docker, zero repo clones)

Install the SHA256-verified [`eshu-local`](https://github.com/eshu-hq/eshu-local)
binary and query any local git worktree. This path needs no Docker, no second
repository clone, and no Go toolchain:

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu-local/main/scripts/install.sh \
  | ESHU_LOCAL_VERSION=v0.1.0 sh
export PATH="$HOME/.local/bin:$PATH"

cd /path/to/your/repo
eshu-local index
eshu-local dead-code
eshu-local mcp
```

`eshu-local index` builds the local SQLite code graph for the current git
worktree, `eshu-local dead-code` lists dead-code candidates with a truth label,
and `eshu-local mcp` serves the graph to coding agents over stdio MCP.

`eshu-local` runs in-process over embedded SQLite on macOS and Linux
(`x86_64`/`arm64`). `eshu-local dead-code` results are `derived` by default.
On Go code with Go installed, `eshu-local dead-code --go-typecheck` certifies a
scope `exact` only when every
[local exactness condition](docs/public/reference/dead-code-language-maturity.md#local-exact-certification-local_lightweight)
holds: every file in scope has fresh compiler coverage, every non-test file is
Go, no exactness blocker is observed (such as reflection, `unsafe`, cgo, or
`go:linkname`), and the output is untruncated. Any failed condition keeps the
scope `derived` and names its blockers.
Nothing else has to start: no containers, no Postgres, no Neo4j, and no extra
clones. `eshu-local hooks snippet --client claude` prints ready-to-paste MCP
client config for Claude; swap `--client` for `codex` or `antigravity` when
that is the agent you use.

### Option 2: Org-Scale Demo & Production Stack (Postgres + Neo4j via Docker Compose / Helm)

Stay on Option 1 while you are indexing one laptop worktree and asking code
questions over local SQLite. Scale up to the org-wide multi-repo context graph
when you need cross-repo dependencies, cloud/IaC/incident/advisory collectors, or
a shared team Console, HTTP API, and hosted MCP. That stack stores facts in
Postgres and the graph in Neo4j, and it runs with Docker Compose or Helm from
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

> [!WARNING]
> Local Compose stacks ship placeholder passwords and a known encryption key
> for evaluation only (`compose/docker-compose.yaml` binds ports to
> `127.0.0.1`). For shared deployments, use Helm from
> [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

#### Zero-credential demo (`eshu demo up`)

Install the SHA256-verified standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli) binary (`v0.2.3+`, Linux and
macOS `x86_64`/`arm64`) and boot the synthetic demo stack:

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh \
  | ESHU_VERSION=v0.2.3 sh
export PATH="$HOME/.local/bin:$PATH"

git clone https://github.com/eshu-hq/eshu.git
git clone https://github.com/eshu-hq/eshu-deploy.git
export ESHU_REPO_ROOT="$PWD/eshu"

cd eshu-deploy && eshu demo up
```

`eshu demo up` waits for indexing and reducer queues to drain and prints your
first truth-labeled answer. Tear it down cleanly with `eshu demo down`. See
[Demo mode](docs/public/getting-started/first-five-questions.md#start-the-demo-stack).

#### Run on your own repositories (Docker Compose + Neo4j)

The default stack (`compose/docker-compose.yaml` in `eshu-deploy`) runs Neo4j,
Postgres, and pre-built images (`ghcr.io/eshu-hq/eshu:0.1.1`,
`ghcr.io/eshu-hq/eshu-api:0.7.0`, `ghcr.io/eshu-hq/eshu-mcp:0.3.2`):

```bash
git clone https://github.com/eshu-hq/eshu-deploy.git && cd eshu-deploy
export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src/my-repos"
export ESHU_API_KEY="$(openssl rand -hex 24)"

docker compose -f compose/docker-compose.yaml up -d
eshu first-run
```

Set `ESHU_FILESYSTEM_HOST_ROOT` to an absolute path containing `.git`
repositories; `eshu first-run` confirms readiness and runs the first bounded
query.

HTTP API listens on `:8080` and MCP on `:8081`. See
[First successful run](docs/public/getting-started/first-successful-run.md),
[Sizing](docs/public/operate/health-checks.md#default-footprint-and-sizing),
[Docker Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md),
and [Helm quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md).
To build backend containers or host binaries from a local `eshu` checkout, see
[DEVELOPING.md](DEVELOPING.md#building-core-binaries-locally).

#### Connect your AI assistant (hosted Streamable HTTP MCP)

`ghcr.io/eshu-hq/eshu-mcp:0.3.2` serves Streamable HTTP at
`http://localhost:8081/mcp` (230 read-only tools, 226 under
`ESHU_MCP_QUERY_PROFILE=production`, or 3-tool router mode via
`ESHU_MCP_TOOL_SURFACE=router`: `find_tool`, `call_tool`, `batch_call_tools`)
and keeps legacy HTTP+SSE (`GET /sse` + `POST /mcp/message`). Generate client
configs for Claude Code, Cursor, VS Code, Codex, or Antigravity with:

```bash
eshu mcp setup --hosted --platform <client> --auth shared-key
```

**Claude Code**

```bash
claude mcp add --transport http eshu http://localhost:8081/mcp \
  --header "Authorization: Bearer $ESHU_API_KEY"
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

See [Connect MCP](docs/public/mcp/index.md#copy-paste-client-configs) for
Cursor, VS Code, and Codex snippets, and
[MCP client authentication](docs/public/operate/mcp-client-auth.md) for scoped
tokens on shared machines.

**Which binary?** Start with [`eshu-local`](https://github.com/eshu-hq/eshu-local)
for the zero-Docker laptop path. Use standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`scripts/install.sh`,
`v0.2.3+`) for the demo stack, `first-run`, and hosted MCP setup. The 7 pure-Go
core service/operator binaries (`eshu-admin`, `eshu-ingester`, `eshu-reducer`,
`eshu-bootstrap-index`, `eshu-bootstrap-data-plane`,
`eshu-collector-component-extension`, `eshu-derived-planner`) live in this
repository. To write a collector, use
[`eshu-sdk`](https://github.com/eshu-hq/eshu-sdk)
([Community extension authoring](docs/public/extend/community-extension-authoring.md)).

## Pick Your Path

| You are... | Start here | Then |
| --- | --- | --- |
| **Engineering leader / evaluator** | [Eshu for engineering leaders](docs/public/why-eshu.md#for-engineering-leaders-operations-privacy-and-maturity) | [Why Eshu](docs/public/why-eshu.md) · [Use cases](docs/public/why-eshu.md#real-world-use-cases) · [Glossary](docs/public/glossary.md) |
| **Platform / SRE operator** | [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) · [Helm](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/index.md) | [Architecture](docs/public/architecture.md) · [Security boundary](docs/public/operate/security-and-data-boundary.md) · [Operate Eshu](docs/public/operate/index.md) |
| **Developer / AI-agent builder** | [Connect MCP](docs/public/mcp/index.md) | [MCP reference](docs/public/reference/mcp-reference.md) · [HTTP API](docs/public/reference/http-api.md) · [CLI](docs/public/reference/cli-reference.md) · [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) |
| **Contributor** | [Contributing](CONTRIBUTING.md) | [Developing & Testing](DEVELOPING.md) · [Code with agents](docs/public/contributing.md#coding-with-ai-agents) |

## How Eshu Was Built with 100% AI

Eshu's code and tests are written by AI coding agents under a human maintainer
who owns architecture, data invariants, and release decisions:

- **Golden corpora and replay:** Parsers and correlations run against fixed
  sample repositories and deterministic replay suites.
- **Live integration gates:** Storage and graph changes run against real
  Postgres and Neo4j instances, not only mocks.
- **Independent review and zero-bypass CI:** Cross-provider review plus strict
  lint, race, mutation, dead-code, security, and product-claim verification gates.

See [Conformance & Testing](docs/public/concepts/conformance-and-testing.md#the-proof-landscape)
and [DEVELOPING.md](DEVELOPING.md).

## Maturity At A Glance

Core `v0.1.1` is the current published `0.1.x` release (`0.x` pre-release line; pin
versions and check release notes before upgrading).

| Area | Status |
| --- | --- |
| Local Docker Compose stack | Supported path for local evaluation and development with Neo4j + Postgres ([eshu-deploy](https://github.com/eshu-hq/eshu-deploy)) |
| Kubernetes (Helm) | Chart `0.6.0` (`oci://ghcr.io/eshu-hq/charts/eshu --version 0.6.0`); see [Helm quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md) |
| Graph backend | Neo4j is the only validated deployed graph backend (embedded graph backend is unvalidated) |
| HTTP API & MCP server | Supported (`eshu-api`, `eshu-mcp` `v0.3.2`) |
| Standalone CLI & core binaries | User CLI in [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`), zero-Docker local SQLite MCP in [`eshu-local`](https://github.com/eshu-hq/eshu-local), 7 pure-Go data-plane/operator binaries in this repo (`CMD ["eshu-ingester"]`) |
| Workflow coordinator | Standalone [`eshu-workflow`](https://github.com/eshu-hq/eshu-workflow) service |
| Optional collectors | 21 optional + 1 experimental, off by default; see [Collector & reducer readiness](docs/public/reference/collector-reducer-readiness.md) |

## Documentation

- **Get started:** [Start here](docs/public/start-here.md) · [First successful run](docs/public/getting-started/first-successful-run.md) · [Console first 5 minutes](docs/public/getting-started/console-first-five-minutes.md) · [Run locally](docs/public/run-locally/index.md)
- **Use & understand:** [Tutorials](docs/public/tutorials/index.md) · [How-to guides](docs/public/use/index.md) · [Why Eshu](docs/public/why-eshu.md) · [Architecture](docs/public/architecture.md) · [Glossary](docs/public/glossary.md)
- **Deploy & operate:** [Deploy](docs/public/deployment/index.md) · [Operate](docs/public/operate/index.md) · [Security boundary](docs/public/operate/security-and-data-boundary.md) · [Environment variables](docs/public/reference/environment-variables.md)
- **Reference & project:** [Reference](docs/public/reference/index.md) · [Extend Eshu](docs/public/extend/index.md) · [Decisions](docs/public/decisions/index.md) · [Contributing](CONTRIBUTING.md) · [Security policy](SECURITY.md) · [Changelog](CHANGELOG.md)

## Development & License

Run tests from `go/`: `cd go && go test ./...`. From the root, `make help`,
`make pre-push`, and `make prove` cover local checks; see
[DEVELOPING.md](DEVELOPING.md). The Console lives in
[eshu-console](https://github.com/eshu-hq/eshu-console) and the public site in
[eshu-website](https://github.com/eshu-hq/eshu-website).

Eshu is MIT-licensed ([LICENSE](LICENSE)), self-hosted, and sends zero vendor
telemetry (optional OTLP/Prometheus telemetry exports only to targets you
configure).
