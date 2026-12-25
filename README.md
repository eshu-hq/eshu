# Eshu

**The open-source organizational knowledge graph — connecting your code,
documentation, dependencies, supply chain, infrastructure, incidents, and
runtime into one queryable, evidence-backed source of truth for engineers and
the AI assistants working beside them.**

Website: [geteshu.com](https://geteshu.com) · Status: self-hosted, run on your laptop or as a shared team service. See
[Maturity At A Glance](#maturity-at-a-glance) for what is supported today.

<p align="center">
  <a href="https://geteshu.com">
    <img src="https://img.shields.io/badge/website-geteshu.com-0d9488?style=flat-square" alt="Website">
  </a>
  <a href="LICENSE">
    <img src="https://img.shields.io/github/license/eshu-hq/eshu?style=flat-square" alt="License">
  </a>
  <a href="https://github.com/eshu-hq/eshu/actions/workflows/test.yml">
    <img src="https://github.com/eshu-hq/eshu/actions/workflows/test.yml/badge.svg" alt="Tests">
  </a>
  <a href="docs/public/reference/code-coverage.md">
    <img src="https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Feshu-hq%2Feshu%2Fmain%2Fdocs%2Fpublic%2Freference%2Fcode-coverage-shield.json" alt="Go code coverage">
  </a>
  <a href="docs/public/index.md">
    <img src="https://img.shields.io/badge/docs-MkDocs-blue?style=flat-square" alt="Docs">
  </a>
  <img src="https://img.shields.io/badge/MCP-Compatible-green?style=flat-square" alt="MCP Compatible">
  <img src="https://img.shields.io/badge/go-1.26%2B-00ADD8?style=flat-square&logo=go" alt="Go 1.26+">
  <img src="https://img.shields.io/badge/ghcr.io-image-2496ED?style=flat-square&logo=docker&logoColor=white" alt="GHCR Image">
  <img src="https://img.shields.io/badge/helm-OCI-0F1689?style=flat-square&logo=helm&logoColor=white" alt="Helm OCI Chart">
</p>

Eshu indexes source code, Markdown and Confluence documentation, dependencies,
container images, infrastructure, deployment config, incidents, service
catalogs, and runtime topology into one queryable graph. A graph here means
linked records you can walk: a function links to its callers, a service links
to what deploys it and the runbooks that describe it, and each link keeps the
evidence that supports it. You and your AI assistants query that graph instead
of re-deriving institutional knowledge from five repositories, three
dashboards, a wiki, a Helm chart, and a Terraform module.

Use Eshu to ask:

- "Explain this service to a new engineer, with the source, docs, and deployment evidence behind it."
- "Which deployed images contain this vulnerable package, and what source and Terraform own them?"
- "Who calls this function across all indexed repos?"
- "Which workloads share this database, queue, or secret?"
- "What breaks if I change this Terraform module or service API?"
- "Which incident points to this service, and which docs are now out of date?"

## When To Use Eshu, And When Not To

Use Eshu when your team needs linked, evidence-backed answers across code,
documentation, infrastructure, incidents, and runtime — and you want an
open-source, self-hosted knowledge base you control.

Don't use Eshu as a plain text search tool, a log store, or a metrics database.
It doesn't replace your code search, logging, or monitoring. It reads from
sources like those and links what it finds. If you only need one repo's text,
your editor is simpler.

## What Eshu Can Do

These map to the capability families in the `get_capability_catalog` MCP tool and the
[MCP Reference](docs/public/reference/mcp-reference.md).

| Capability area | What you get |
| --- | --- |
| Code intelligence | Find symbols, callers, call chains, imports, inheritance, complexity, and dead-code candidates across 20 programming languages, plus Terraform, Kubernetes, Helm, and other infrastructure formats. <!-- capability-state: id=code_search.symbol_lookup state=general_availability --> <!-- product-claim: id=readme.code-intelligence.language-breadth --> |
| Organizational knowledge & doc truth | Connect repositories, Markdown and Confluence docs, Jira work items, PagerDuty incidents, service catalogs (Backstage, OpsLevel, Cortex), and observability metadata into one service story, and verify documentation claims against live repo and graph truth (`eshu docs verify`). <!-- capability-state: id=documentation_findings.list state=general_availability --> <!-- capability-state: id=incident.context.read state=general_availability --> <!-- product-claim: id=readme.org-knowledge.doc-truth --> |
| Code-to-cloud tracing | Trace source code toward cloud infrastructure, attach evidence to each observed hop, and report an explicit unresolved gap when required bridge evidence is missing. <!-- capability-state: id=code_to_cloud.trace_exposure_path state=general_availability --> <!-- product-claim: id=readme.code-to-cloud.evidence-continuity --> |
| Supply-chain traceability | Track dependencies across 13 package ecosystems, reconcile 4 advisory sources (CISA KEV, FIRST EPSS, OSV, NVD), and follow SBOM-to-image attachments with subject-digest evidence. These reads are served by external collectors (package registry, container registry, CI/CD, SBOM/attestation, advisory feeds, provider security alerts) that are off in a default deploy: enable them with `ESHU_COLLECTOR_INSTANCES_JSON` plus provider credentials, otherwise the `list_*` supply-chain tools return well-formed empty pages. <!-- capability-state: id=supply_chain.impact_findings.list state=gated --> <!-- product-claim: id=readme.supply-chain.default-gated --> |
| Vulnerability reachability | Go reachability via govulncheck <!-- capability-state: id=reachability.go.govulncheck state=general_availability -->; value-flow reachability for Python, TypeScript, and JavaScript <!-- capability-state: id=reachability.python.value_flow state=gated --> <!-- capability-state: id=reachability.typescript.value_flow state=gated --> <!-- capability-state: id=reachability.javascript.value_flow state=gated -->; bounded JVM reachability <!-- capability-state: id=reachability.jvm.bounded state=preview -->. <!-- product-claim: id=readme.reachability.summary state=unguarded --> |
| Security and IAM posture | Surface hardcoded secrets, secret-access paths, and IAM trust and privilege chains with the evidence behind each finding. <!-- capability-state: id=security.hardcoded_secrets state=general_availability --> <!-- capability-state: id=secrets_iam.secret_access_paths.list state=general_availability --> <!-- product-claim: id=readme.security-iam.evidence-backed-findings --> |
| Change-risk analysis | Ask for blast radius, shared dependencies, change surface, and direct versus transitive relationships before a change lands. <!-- capability-state: id=platform_impact.blast_radius state=general_availability --> <!-- product-claim: id=readme.change-risk.blast-radius --> |
| IaC and re-platforming | Find unmanaged resources, propose Terraform import plans, and compose multi-cloud re-platforming plans. <!-- capability-state: id=replatforming.plan.readiness state=general_availability --> <!-- product-claim: id=readme.replatforming.plan-readiness --> |
| AI assistant context | Serve indexed truth through 219 read-only MCP tools so Codex, Claude, Cursor, VS Code, and other clients answer with evidence instead of guessing. <!-- capability-state: id=capability_catalog.list state=general_availability --> <!-- product-claim: id=readme.mcp-tool-count.indexed-truth --> |
| Operations visibility | Track ingestion, reducer queues, graph writes, runtime drift, freshness, health, metrics, traces, and logs. <!-- capability-state: id=freshness.changed_since state=general_availability --> <!-- product-claim: id=readme.operations-visibility.freshness --> |
| Extensibility | Add parsers, collectors, package-registry sources, Terraform providers, and language support with fixture-backed tests. |

The Go code coverage badge links to an advisory package report. It is one signal, not a replacement
for end-to-end fixture and replay verification.

New to the vocabulary (facts, reducer, projection, blast radius)? The
[Glossary](docs/public/glossary.md) defines each term in plain English.

## See It In The Console

The self-hosted Console puts the same graph in front of people who do not
want to write queries. The Impact page shows the blast radius of a change to
one service, with the evidence behind every edge:

![Eshu Console Impact page showing the blast radius of checkout-service: direct and transitive impact edges to checkout-assets, payments-api, and ledger-service, with truth and freshness labels](docs/public/assets/console-impact-blast-radius.png)

The Code graph page traces calls and imports for one symbol and shows where
each relationship came from:

![Eshu Console Code graph page showing handleCheckout with CALLS and IMPORTS edges to chargeCard and validateCart, plus module, import, call, and dead-symbol counts](docs/public/assets/console-code-graph.png)

Both captures come from the Console in this repository
([apps/console/](apps/console/)) running against the sample data its page
tests use. See [Console first five minutes](docs/public/getting-started/console-first-five-minutes.md)
to start it against your own index.

## Quickstart

### Option 1: Connect an AI assistant to your local repo (no Docker needed)

Requires Go 1.26+ and outbound GitHub access for `./scripts/install-local-binaries.sh`, the source installer that builds the CLI, local runtime services, and pinned satellite binaries needed for local embedded `eshu graph start` and `eshu mcp start` development. `eshu mcp start` auto-indexes your open workspace with embedded local storage:

```bash
git clone https://github.com/eshu-hq/eshu.git && cd eshu
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
eshu mcp setup --platform claude   # or cursor, vscode, codex
```

Paste the printed snippet into your client config, open your repository as the
workspace, restart your client, and ask it to list the indexed repositories.
To keep your assistant's tool list compact, set `ESHU_MCP_TOOL_SURFACE=router`
in the MCP server's `env` block to collapse the 219 tools into `find_tool` and
`call_tool` (see [Tool Surface](docs/public/reference/mcp-reference.md#tool-surface)).

### Option 2: Try the full stack with zero credentials (seeded synthetic org)

Requires Docker and no Go toolchain. Install the prebuilt `eshu` CLI (Linux and
macOS, `x86_64` and `arm64`, SHA256-verified into `~/.local/bin/eshu`) for
querying Docker Compose or hosted Eshu stacks and running `eshu demo up`, then
clone [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) (which holds the
Docker Compose and Helm assets) and boot the seeded `acme` organization
([Demo mode](docs/public/getting-started/demo-mode.md)):

```bash
curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
git clone https://github.com/eshu-hq/eshu-deploy.git
cd eshu-deploy
eshu demo up
```

Only need the `eshu` CLI against an existing Docker Compose or hosted Eshu
stack? The one-line `scripts/install.sh` release installer above is all you
need. Developing Eshu or running local embedded `eshu graph start` /
`eshu mcp start`? Use `./scripts/install-local-binaries.sh` from Option 1
([Local binaries](docs/public/run-locally/local-binaries.md)).

`eshu demo up` waits until health, indexing, and reducer queue drain all
complete, then prints your first truth-labeled answer:

```text
First answer
  Q: Which workload does the api-svc repository run in, and which functions
     handle its routes?
  A: Workload api-svc (kind: service) is defined in repository api-svc.
     API surface exposes 2 routes linked to handler functions and deployment lanes.
  Truth: basis=hybrid capability=platform_impact.context_overview
         freshness=fresh level=derived profile=production
```

Every Eshu answer carries a truth label (`exact`, `derived`, `partial`,
`fallback`, or `unsupported`) and freshness state rather than guessing when
evidence is missing. Run `eshu demo down` when finished to clean up containers
and volumes.

Want the full HTTP API, self-hosted Console (with built-in OIDC/SAML/GitHub
SSO, TOTP MFA, RBAC, and audit logs), and hosted MCP stack against your own
Git repositories? Start with [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
or Helm in [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) (Day 1 needs
Git repos only — no cloud credentials required), or follow
[First successful run](docs/public/getting-started/first-successful-run.md).

## Pick Your Path

| I want to... | Start here |
| --- | --- |
| Try Eshu with zero credentials (synthetic org) | [Demo mode](docs/public/getting-started/demo-mode.md) |
| Get one successful local run against my own repo | [First successful run](docs/public/getting-started/first-successful-run.md) |
| Launch the Console UI and connect SSO in 5 minutes | [Console first five minutes](docs/public/getting-started/console-first-five-minutes.md) |
| Connect Claude Code, Cursor, VS Code, or Codex | [Connect MCP](docs/public/mcp/index.md) |
| Run the full API, Console, and MCP stack locally | [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) |
| Develop Eshu or run one local workspace service | [Local binaries](docs/public/run-locally/local-binaries.md) |
| Deploy Eshu as a shared team service (Kubernetes / EKS) | [Kubernetes deployment](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/index.md) · [EKS](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/eks/index.md) |
| Monitor, debug, or troubleshoot a deployment | [Operate Eshu](docs/public/operate/index.md) · [Troubleshooting](docs/public/operate/troubleshooting.md) |
| Understand the architecture and data flows | [How Eshu works](docs/public/concepts/how-it-works.md) · [Flow Atlas](docs/public/concepts/flows/index.md) |
| Look up CLI commands, HTTP API, or MCP tools | [CLI Reference](docs/public/reference/cli-reference.md) · [HTTP API](docs/public/reference/http-api.md) · [MCP Reference](docs/public/reference/mcp-reference.md) |
| Look up a term such as fact, reducer, or blast radius | [Glossary](docs/public/glossary.md) |
| Contribute or work on Eshu with an AI agent | [Contributing](CONTRIBUTING.md) · [Code with agents](docs/public/guides/coding-with-agents.md) |

## Runnable Examples

Two self-contained example trees live in [examples/](examples/):

- **[Supply-chain demo](examples/supply-chain-demo/README.md)** — synthetic
  vulnerable application, a missing-evidence refusal variant (showing how Eshu
  refuses to invent findings without owned advisories), CycloneDX SBOM,
  Dockerfile, and proof scripts.
- **[Collector extensions](examples/collector-extensions/scorecard/README.md)** —
  reference open-source Go extensions using the Collector SDK for
  [OpenSSF Scorecard](examples/collector-extensions/scorecard/README.md) and
  [PagerDuty](examples/collector-extensions/pagerduty/README.md), complete with
  manifests, fixtures, and conformance tests.

## How It Works

Parsers and collectors read your repos, docs, infra files, images, packages,
and runtime signals. They emit versioned facts into Postgres instead of writing
the graph directly. The reducer claims that queued work, links the evidence,
and writes the canonical graph and Postgres read models. The standalone HTTP API
service, `eshu-api`, reads Postgres and Neo4j directly; the MCP server, the
Console, and the CLI all reach your data through `eshu-api`, so every surface
returns the same answer. This core repository also builds headless
`eshu-core-api` for Postgres admin bootstrap, OIDC refresh, health/metrics
probes, and optional internal commit-claim intake. See
[How Eshu works](docs/public/concepts/how-it-works.md) and
[Architecture](docs/public/architecture.md).

```mermaid
flowchart LR
  Sources["Sources: code, docs, registries, cloud, runtime"]
  Intake["Ingester, collectors, scanner worker, webhooks"]
  Pg[("Postgres: versioned facts, queues, content")]
  Reducer["Reducer"]
  Graph[("Neo4j graph")]
  Core["Core lifecycle daemon: eshu-core-api"]
  API["HTTP API: eshu-api"]
  MCP["MCP server: eshu-mcp-server"]
  Console["Console"]
  CLI["CLI"]
  Sources --> Intake
  Intake -->|"versioned facts"| Pg
  Pg -->|"queued work"| Reducer
  Reducer -->|"linked graph"| Graph
  Reducer -->|"read models"| Pg
  Core -->|"bootstrap, OIDC refresh, probes"| Pg
  API --> Graph
  API --> Pg
  MCP -->|"tool calls over HTTP"| API
  Console --> API
  CLI -->|"normal reads"| API
```

The MCP server holds no database connection of its own. In a deployment it
reads through `eshu-api`; on a laptop, `eshu mcp start` starts standalone
`eshu-api` over embedded local storage and points `eshu-mcp-server` at it.

### Repository Map

Eshu spans 33 repositories in `eshu-hq`: this core, the API, CLI, and MCP
server, the shared SDK, five platform services, deployment assets in
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy), 19 read-only
collectors, and three tooling and experimental repositories. Collectors only
observe outside systems and emit facts; the reducer in this core owns the
linked truth.

```mermaid
flowchart TB
  subgraph Core["Core"]
    eshu["eshu: parsers, facts, reducer, projector, workflow, eshu-core-api, docs"]
  end
  subgraph Satellites["Required satellites"]
    api["eshu-api"]
    mcp["eshu-mcp"]
    cli["eshu-cli"]
    sdk["eshu-sdk"]
    deploy["eshu-deploy"]
  end
  subgraph Platform["Platform services"]
    ingester["eshu-ingester"]
    webhook["eshu-webhook"]
    workflow["eshu-workflow"]
    scanner["eshu-scanner-worker"]
    exthost["eshu-extension-host"]
  end
  subgraph Collectors["Optional collectors (19)"]
    subgraph CloudInfra["Cloud and infrastructure"]
      aws["aws-cloud"]
      azure["azure-cloud"]
      gcp["gcp-cloud"]
      k8s["kubernetes-live"]
      tfstate["terraform-state"]
      vault["vault-live"]
    end
    subgraph CodeSec["Code, CI, and supply-chain security"]
      cicd["cicd-run"]
      oci["oci-registry"]
      pkg["package-registry"]
      sbom["sbom-attestation"]
      vuln["vulnerability-intelligence"]
      alerts["security-alerts"]
    end
    subgraph ObsOps["Observability, operations, and knowledge"]
      grafana["grafana"]
      prom["prometheus-mimir"]
      loki["loki"]
      tempo["tempo"]
      pagerduty["pagerduty"]
      jira["jira"]
      confluence["confluence"]
    end
  end
  subgraph Tooling["Tooling and experimental"]
    agentkit["eshu-agent-kit"]
    automations["eshu-automations"]
    cloudflare["eshu-collector-cloudflare"]
  end
  Collectors -->|"facts"| eshu
  Platform -->|"facts and work"| eshu
  api -->|"read API"| eshu
  mcp -->|"read API"| eshu
  cli -->|"HTTP"| api
  sdk -.->|"shared contracts"| Collectors
  deploy -.->|"Helm and Compose"| eshu
  automations -.->|"REST and MCP"| api
```

Collector boxes drop the `eshu-collector-` prefix to stay readable. See
[REPOSITORIES.md](REPOSITORIES.md) for one line on every repository and
[Collector And Reducer Readiness](docs/public/reference/collector-reducer-readiness.md)
before enabling an optional collector family.

## Configuration & Operations

Use `eshu config` for local CLI defaults and `eshu config validate` to check
your environment against the code-owned variable registry. Services take
environment variables — most often `ESHU_API_KEY`, `ESHU_SERVICE_URL`,
`ESHU_FILESYSTEM_HOST_ROOT`, `ESHU_REPOSITORY_RULES_JSON`,
`ESHU_COLLECTOR_INSTANCES_JSON`, and `ESHU_HOME`. Optional collectors stay off
until you enable them and add credentials. Defaults live in
[Configuration](docs/public/reference/configuration.md) and the
[Environment Variable Reference](docs/public/reference/env-registry.md). Keep
secrets out of Git.

Once Eshu is running, check health first, then confirm indexing finished and
the reducer queue drained — a live process alone does not prove the index is
complete. See [Service Runtimes](docs/public/deployment/service-runtimes.md)
and [Operate Eshu](docs/public/operate/index.md).

## Documentation Map

New here? Read [First Successful Run](docs/public/getting-started/first-successful-run.md),
then [Start Here](docs/public/start-here.md), then [Connect MCP](docs/public/mcp/index.md).

- **Getting started** — [Demo Mode](docs/public/getting-started/demo-mode.md), [First Successful Run](docs/public/getting-started/first-successful-run.md), and [Run locally](docs/public/run-locally/index.md).
- **Guides & Tutorials** — [Tutorials](docs/public/tutorials/index.md), [Use Eshu](docs/public/use/index.md), and [All Guides](docs/public/guides/index.md).
- **Concepts & Architecture** — [Understand Eshu](docs/public/understand/index.md), [How Eshu works](docs/public/concepts/how-it-works.md), [Architecture](docs/public/architecture.md), [Flow Atlas](docs/public/concepts/flows/index.md), and the [Glossary](docs/public/glossary.md).
- **Deployment & Operations** — [Deploy Eshu](docs/public/deployment/index.md), [Operate Eshu](docs/public/operate/index.md), and [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).
- **Reference** — [Reference Home](docs/public/reference/index.md), [CLI](docs/public/reference/cli-reference.md), [HTTP API](docs/public/reference/http-api.md), and [MCP](docs/public/reference/mcp-reference.md).
- **Extending & Project** — [Extend Eshu](docs/public/extend/index.md), [Decisions](docs/public/decisions/index.md), and [Contributing](docs/public/contributing.md).

## Maturity At A Glance

| Area | Status |
| --- | --- |
| Local Docker Compose stack | Supported (via [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)) |
| Local Eshu service from checkout | Supported for development and workspace-local use |
| MCP server | Supported |
| Kubernetes deployment | Supported through Helm (via [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)) |
| Graph backend | Neo4j is the supported canonical backend for deployments; local workspace binaries run an embedded local store for single-repo development. See [Architecture](docs/public/architecture.md). |
| Optional collectors | Varies by collector; see [Collector And Reducer Readiness](docs/public/reference/collector-reducer-readiness.md) |

## Development & Project

Build and test from the Go module root (pinned in `go/go.mod`):
`cd go && go test ./cmd/eshu -count=1`. From the repo root, `make help` lists
targets, `make pre-push` runs the fast checks, `make pre-pr` runs the fuller
set, and `make prove` needs no credentials. See [DEVELOPING.md](DEVELOPING.md)
and [TESTING.md](TESTING.md).

Most code lives in [go/](go/), the web Console lives in
[apps/console/](apps/console/), runnable demos and reference extensions live in
[examples/](examples/), and these docs start in [docs/public/](docs/public/).
The [Helm chart](https://github.com/eshu-hq/eshu-deploy/tree/main/helm/eshu)
and [observability assets](https://github.com/eshu-hq/eshu-deploy/tree/main/observability)
live in `eshu-deploy`.

- [Contributing](CONTRIBUTING.md)
- [Security policy](SECURITY.md)
- [Testing guide](TESTING.md)
- [Developer guide](DEVELOPING.md)
- [License](LICENSE)

Eshu is self-hosted and does not require outbound vendor telemetry. When
observability is enabled, it uses your configured OTLP and Prometheus targets.
