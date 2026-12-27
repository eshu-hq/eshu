# Repository Map

Eshu is split across 33 product repositories in the
[`eshu-hq`](https://github.com/eshu-hq) organization. The organization also
holds its profile repository (`.github`) and four supporting forks and test
fixtures (`embedded-postgres`, `saml`, `tree-sitter-elixir`, and
`eshu-go-reachability-fixture`), for 38 in total. Here's the full product list
with one friendly line on each. The [README](README.md) is the front door and
gives you a first path. Come here when you're trying to work out which repo
owns the piece you're looking at.

A few tips before you dive in. Start with `eshu` itself. It holds the core,
the Console source, and the docs, and most questions end there. If you want to
run the system, you'll also need `eshu-deploy`.

The satellites hold pieces that are being pulled out of the core so they can
be built, released, and run on their own. That's the API, the CLI, the MCP
server, a handful of workers, and the shared libraries. Some of them are still
mid-move: [Architecture](docs/public/architecture.md#see-what-runs-where) has a
table of which runtime runs from which image today.

Collectors are simpler. Each one reads a single outside system, like a cloud
account, a registry, or a tracker, and hands Eshu facts. Facts are just
small, checked records of what the collector saw. Collectors only emit those
source facts. The reducer, the worker that joins facts into the graph, owns
the linked truth. Before you enable a collector family, have a read of
[Collector And Reducer Readiness](docs/public/reference/collector-reducer-readiness.md).

## The map at a glance

Collector boxes drop the `eshu-collector-` prefix to stay readable.

```mermaid
flowchart TB
  subgraph Core["Core"]
    eshu["eshu: pure-Go core (facts, reducer, projector, githost/gitsatellite, eshu-core-api, Console source, docs)"]
  end
  subgraph Satellites["Required satellites"]
    api["eshu-api"]
    mcp["eshu-mcp"]
    cli["eshu-cli"]
    sdk["eshu-sdk"]
    deploy["eshu-deploy"]
  end
  subgraph Platform["Platform services"]
    ingester["eshu-ingester (skeleton)"]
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
  api -->|"reads Postgres and Neo4j"| eshu
  mcp -->|"HTTP"| api
  cli -->|"HTTP"| api
  sdk -.->|"shared contracts"| Collectors
  deploy -.->|"Helm and Compose"| eshu
  automations -.->|"REST and MCP"| api
```

## Core, clients, and libraries

- [eshu](https://github.com/eshu-hq/eshu) — this repo: pure-Go core data plane (Git satellite host/client in `githost`/`gitsatellite`, fact storage, database migrations, the reducer, graph and read-model projection, the headless `eshu-core-api` lifecycle process, the Console source in `apps/console`, and the docs). Tree-sitter parsing and Git repository snapshotting run out-of-tree in `eshu-parser` and `eshu-collector-git` over `collector-sdk/v1alpha4`. Its core `eshu` binary owns admin, graph, index, `mcp start`, watch, and component commands (using embedded PostgreSQL 18.6.1 for local workspace runs), exposes the redacted `local-host/v1` protocol for local `eshu vuln-scan repo` sessions, and publishes `specs/docs-truth-surface.v1.json` for `eshu docs verify`.
- [eshu-api](https://github.com/eshu-hq/eshu-api) — the HTTP API: queries, authentication, Ask Eshu, and the canonical OpenAPI document. It reads Postgres and Neo4j directly.
- [eshu-cli](https://github.com/eshu-hq/eshu-cli) — the standalone command-line client (`v0.2.3+`, installed by `scripts/install.sh`) with full user CLI parity: API queries, `eshu mcp setup`, `eshu mcp tools`, `eshu demo`, `eshu demo-benchmark`, `eshu docs verify`, `eshu vuln-scan` (`provider-parity`, configured-service `repo`, and automatic local-runtime `repo` over `local-host/v1`), plus `scan`, `first-run`, `hosted-setup`, `hosted-onboard`, `assistant`, `investigation`, `evidence`, and benchmark commands. Only the 4 core-retained stubs (`admin`, `graph`, `watch`, `w`) point back to core `eshu`.
- [eshu-mcp](https://github.com/eshu-hq/eshu-mcp) — the MCP server your AI assistants talk to (221 read-only tools in the verified core catalog; `v0.3.0` ships the 228-tool registry — 224 under the opt-in production query profile — over Streamable HTTP `POST /mcp`, with `batch_call_tools` in the 3-tool router).
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) — the GA Go modules (`github.com/eshu-hq/eshu-sdk/collector`, `factschema`, `apicontract`, `runtimecontract`, and `wirecontract`) that collectors and the other repos build on.

## Runtime services and workers

- [eshu-ingester](https://github.com/eshu-hq/eshu-ingester) — the intake step that accepts and batches incoming items. It's an early skeleton today, not a running service yet; Git intake runs from the core image.
- [eshu-workflow](https://github.com/eshu-hq/eshu-workflow) — the standalone workflow planning and scheduling service for collectors and derived work (the in-tree workflow coordinator has been removed from core).
- [eshu-webhook](https://github.com/eshu-hq/eshu-webhook) — takes in verified webhooks when something changes.
- [eshu-extension-host](https://github.com/eshu-hq/eshu-extension-host) — runs approved extension collectors safely.
- [eshu-scanner-worker](https://github.com/eshu-hq/eshu-scanner-worker) — does the heavy security scanning and emits what it finds as facts.

## Deployment

- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) — everything you need to run Eshu: the Helm chart, Compose files, and GitOps examples.

## Collectors: cloud and infrastructure

- [eshu-collector-aws-cloud](https://github.com/eshu-hq/eshu-collector-aws-cloud) — reads your AWS accounts and reports what it finds.
- [eshu-collector-azure-cloud](https://github.com/eshu-hq/eshu-collector-azure-cloud) — the same idea for Azure.
- [eshu-collector-gcp-cloud](https://github.com/eshu-hq/eshu-collector-gcp-cloud) — and again for Google Cloud.
- [eshu-collector-kubernetes-live](https://github.com/eshu-hq/eshu-collector-kubernetes-live) — looks at your live Kubernetes clusters.
- [eshu-collector-terraform-state](https://github.com/eshu-hq/eshu-collector-terraform-state) — reads Terraform state, with secrets redacted.
- [eshu-collector-vault-live](https://github.com/eshu-hq/eshu-collector-vault-live) — checks Vault posture using metadata only, never secret values.

## Collectors: supply chain and registries

- [eshu-collector-oci-registry](https://github.com/eshu-hq/eshu-collector-oci-registry) — reads container image registries.
- [eshu-collector-package-registry](https://github.com/eshu-hq/eshu-collector-package-registry) — reads package registry metadata.
- [eshu-collector-sbom-attestation](https://github.com/eshu-hq/eshu-collector-sbom-attestation) — reads SBOM and attestation documents.
- [eshu-collector-vulnerability-intelligence](https://github.com/eshu-hq/eshu-collector-vulnerability-intelligence) — pulls in vulnerability advisories.
- [eshu-collector-security-alerts](https://github.com/eshu-hq/eshu-collector-security-alerts) — pulls in security alerts from your providers.

## Collectors: delivery and work

- [eshu-collector-cicd-run](https://github.com/eshu-hq/eshu-collector-cicd-run) — follows your CI/CD runs, jobs, artifacts, and deployments. It runs inside the core's component-extension collector host rather than as its own service.
- [eshu-collector-jira](https://github.com/eshu-hq/eshu-collector-jira) — reads Jira work items.
- [eshu-collector-pagerduty](https://github.com/eshu-hq/eshu-collector-pagerduty) — reads PagerDuty incidents.
- [eshu-collector-confluence](https://github.com/eshu-hq/eshu-collector-confluence) — reads your Confluence docs.

## Collectors: observability

- [eshu-collector-grafana](https://github.com/eshu-hq/eshu-collector-grafana) — reads Grafana dashboards and rules. It's a Go library the core embeds, so there's no binary for you to run.
- [eshu-collector-prometheus-mimir](https://github.com/eshu-hq/eshu-collector-prometheus-mimir) — reads Prometheus and Mimir targets.
- [eshu-collector-loki](https://github.com/eshu-hq/eshu-collector-loki) — reads Loki log-signal metadata.
- [eshu-collector-tempo](https://github.com/eshu-hq/eshu-collector-tempo) — reads Tempo trace-signal metadata.

## Tooling and experimental

These are not part of a standard deployment.

- [eshu-agent-kit](https://github.com/eshu-hq/eshu-agent-kit) — shared skills, rules, and hooks for coding agents working on Eshu repositories.
- [eshu-automations](https://github.com/eshu-hq/eshu-automations) — security automations, webhook sinks, and a Slack bot built on Eshu's read-only REST and MCP APIs.
- [eshu-collector-cloudflare](https://github.com/eshu-hq/eshu-collector-cloudflare) — an experimental collector that turns Cloudflare edge and Zero Trust configuration into facts.

## Keeping this map current

When you add, rename, or retire a repository, update this file in the same
pull request. Keep it simple: one line per repository, in plain words. The
README stays short, and the detail lives here and in each repo's own README.
