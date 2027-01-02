# Repository Map

Eshu is split across 41 product repositories in the
[`eshu-hq`](https://github.com/eshu-hq) organization. Including the
organization profile repository (`.github`), that is
42 active public repositories in total (supporting upstream forks and test
fixtures such as `embedded-postgres`, `saml`, `tree-sitter-elixir`, and
`eshu-go-reachability-fixture` are excluded from the product count, and the
legacy `eshu-ingester` skeleton is archived). Here's the full product list
with one friendly line on each. The [README](README.md) is the front door and
gives you a first path. Come here when you're trying to work out which repo
owns the piece you're looking at.

A few tips before you dive in. Start with `eshu` itself. It holds the core
and the docs, and most questions end there. The Console lives in
`eshu-console` and the public website in `eshu-website`. If you want to run
the system, you'll also need `eshu-deploy`.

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

```mermaid
flowchart LR
  Collectors["Read-only collectors (23)\nGit, cloud, K8s, IaC, supply chain, obs"] -->|"versioned facts"| Core["Core data plane (eshu)\nPostgres facts, reducer, Neo4j graph"]
  Workers["Platform services (5)\nparser, webhook, workflow, scanner, exthost"] -->|"parsed facts & work"| Core
  Core -->|"direct store reads"| API["Read API (eshu-api)\nHTTP API, auth, OpenAPI"]
  API -->|"REST & MCP"| Clients["Clients & assistants\neshu-mcp, eshu-cli, automations"]
  SDK["Shared contracts (eshu-sdk)"] -.->|"Go modules"| Collectors
  Deploy["Deployment (eshu-deploy)\nDocker Compose & Helm"] -.->|"runs stack"| Core
```

## Core, clients, and libraries

- [eshu](https://github.com/eshu-hq/eshu) — this repo: pure-Go core data plane (Git satellite host/client in `githost`/`gitsatellite`, fact storage, database migrations, the reducer, graph and read-model projection, and the docs; the Console now lives in `eshu-console` and the public website in `eshu-website`). Tree-sitter parsing and Git repository snapshotting run out-of-tree in `eshu-parser` and `eshu-collector-git` over `collector-sdk/v1alpha4`. Its core binaries are the pure-Go data plane (`eshu-ingester` — also hosting the CommitClaimFacts and webhook intake listeners — `eshu-reducer`, `eshu-bootstrap-index`, `eshu-bootstrap-data-plane`, `eshu-collector-component-extension`, `eshu-derived-planner`) plus the `eshu-admin` operator CLI (`eshu-admin status` renders the status report); user-facing CLI, local workspace, and MCP setup commands live in the satellite CLIs below. Auth table DDL stays here for `eshu-bootstrap-data-plane` to apply, while the auth/session lifecycle runs in `eshu-api`.
- [eshu-api](https://github.com/eshu-hq/eshu-api) — the HTTP API: queries, authentication, Ask Eshu, and the canonical OpenAPI document. It reads Postgres and Neo4j directly.
- [eshu-cli](https://github.com/eshu-hq/eshu-cli) — the standalone command-line client (`v0.2.3+`, installed by `scripts/install.sh`) with full user CLI parity: API queries, `eshu mcp setup`, `eshu mcp tools`, `eshu demo`, `eshu demo-benchmark`, `eshu docs verify`, `eshu vuln-scan` (`provider-parity`, configured-service `repo`, and automatic local-runtime `repo` over `local-host/v1`), plus `scan`, `first-run`, `hosted-setup`, `hosted-onboard`, `assistant`, `investigation`, `evidence`, and benchmark commands. Core-retained operator work runs through the core `eshu-admin` binary.
- [eshu-mcp](https://github.com/eshu-hq/eshu-mcp) — the MCP server your AI assistants talk to (221 read-only tools in the verified core catalog; `v0.3.0` ships the 228-tool registry — 224 under the opt-in production query profile — over Streamable HTTP `POST /mcp`, with `batch_call_tools` in the 3-tool router).
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) — the GA Go modules: 9 in total (`github.com/eshu-hq/eshu-sdk/apicontract`, `collector`, `factschema`, `otel`, `parsercontract`, `runtimecontract`, `terraformschema`, `wirecontract`, and `workflowv1`) that collectors and the other repos build on.
- [eshu-registry](https://github.com/eshu-hq/eshu-registry) — the community extension registry: one reviewed record per published extension version, compiled by CI into a signed community extension index (published as a pre-release today). Listing is discovery-only and never grants runtime trust.
- [eshu-console](https://github.com/eshu-hq/eshu-console) — the Eshu Console web app: the browser interface operators use to explore the graph, findings, and capability matrix through the read API.
- [eshu-website](https://github.com/eshu-hq/eshu-website) — the public `geteshu.com` marketing website.
- [eshu-e2e](https://github.com/eshu-hq/eshu-e2e) — the out-of-tree end-to-end test suites that exercise authentication, MCP identity, and the Console against a full stack (core pipeline integration checks run in-tree via `go/tools/cmd/eshu-e2e`).
- [eshu-local](https://github.com/eshu-hq/eshu-local) — the standalone companion binary for workspace-local SQLite code indexing, hooks, and stdio MCP without Docker (invoked directly or via `eshu local` in `eshu-cli`).

## Runtime services and workers

- [eshu-parser](https://github.com/eshu-hq/eshu-parser) — out-of-tree source and IaC parser engine covering 20 programming languages and 9+ infrastructure formats.
- [eshu-workflow](https://github.com/eshu-hq/eshu-workflow) — the standalone workflow claim plane: it owns claim, lease, fencing, and reaping state plus *static* collector target planning (the in-tree workflow coordinator has been removed from core). Targets derived from core facts are planned by core's `eshu-derived-planner` instead, which reads core PostgreSQL and submits to this service over `workflow.v1` (ADR-006 in the core decisions index).
- [eshu-webhook](https://github.com/eshu-hq/eshu-webhook) — takes in verified webhooks when something changes.
- [eshu-extension-host](https://github.com/eshu-hq/eshu-extension-host) — runs approved extension collectors safely.
- [eshu-scanner-worker](https://github.com/eshu-hq/eshu-scanner-worker) — does the heavy security scanning and emits what it finds as facts.

## Deployment

- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) — everything you need to run Eshu: the Helm chart, Compose files, and GitOps examples.

## Collectors: source and repositories

- [eshu-collector-git](https://github.com/eshu-hq/eshu-collector-git) — clones, snapshots, and parses Git repositories over the collector SDK protocol.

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
- [eshu-collector-document-import](https://github.com/eshu-hq/eshu-collector-document-import) — runs OCR over reviewed document images and hands Eshu the text. It runs inside the core's component-extension collector host rather than as its own service.
- [eshu-collector-media-import](https://github.com/eshu-hq/eshu-collector-media-import) — transcribes reviewed audio into timestamped text. It runs inside the core's component-extension collector host rather than as its own service.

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
