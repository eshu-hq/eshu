<!-- docs-catalog
title: Why Eshu
description: Explains the cross-layer problems Eshu solves, how it differs from catalogs, code search, observability, and standalone AI assistants, what it indexes, and how evidence-backed truth works.
type: concept
audience: new-user, practitioner, evaluator
entrypoint: false
landing: false
-->

# Why Eshu

Eshu is a self-hosted context graph. It answers questions that cross code,
dependencies, supply chain, infrastructure, deployment, runtime, and
documentation, with the evidence attached.

Code search can find a function. A package manifest can list a dependency.
Terraform can show a resource. GitOps can show a deployment object. None of
them tells you what depends on what, where a service really runs, which images
carry a vulnerable dependency, or what might break when you change it. Eshu
connects that evidence so your team and its AI assistants can ask those
questions directly instead of re-deriving the answer by hand.

Short on time? [Eshu for engineering leaders](for-leaders.md) is a five-minute
tour.

## How Eshu Differs

| If you already use... | ...you get | Eshu adds |
| --- | --- | --- |
| A service catalog such as Backstage | A hand-maintained list of services and owners | A map built *from* your repos, Terraform, and cloud, so it doesn't go stale. Your catalog becomes one more input. |
| Code search such as Sourcegraph | Fast text and symbol search across repos | Links from code to the deployment, cloud resource, owner, and incident it touches |
| Observability such as Datadog | Live metrics, logs, and traces | "What depends on this?" before you change it. Eshu reads observability metadata only and doesn't replace your monitoring. |
| An AI assistant such as Claude, Copilot, or Cursor on its own | A model guessing from the files you have open | Cited, labeled facts from across the organization, served to the assistant over MCP |

Eshu is not a text search tool, a log store, or a metrics database. It reads
from tools like those and links what it finds.

## End-To-End Supply-Chain Traceability

A common first workflow is following a dependency end to end. Start from a
vulnerable package and trace it through the container images that ship it, the
workloads that run those images, and the source and Terraform that own them,
with evidence at every hop.

- **Advisories:** Eshu reconciles 4 advisory sources: CISA KEV (Known
  Exploited Vulnerabilities), FIRST EPSS (Exploit Prediction Scoring System),
  OSV, and NVD.
- **SBOMs:** it follows SBOM (software bill of materials) attachments to
  container images by subject digest.
- **Reachability:** Go reachability via `govulncheck`, opt-in value-flow
  reachability for Python, TypeScript, and JavaScript, and a bounded JVM
  preview. See
  [Vulnerability scanner confidence](reference/vulnerability-scanner-confidence.md)
  for per-language maturity.
- **Repository scans:** `eshu vuln-scan repo` in standalone
  [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`) runs a
  repository scan with SARIF v2.1.0 and VEX export against a configured service
  URL or by starting a local workspace runtime automatically over core's
  redacted `local-host/v1` protocol.

These reads come from optional collectors that are off in a default deploy.
See [Security intelligence](reference/security-intelligence.md).

## What Eshu Reads

Eshu indexes repositories plus opt-in, read-only collector evidence:

- **Code:** symbols, imports, calls, references, inheritance, complexity,
  dead-code candidates, and control and data flow across 20 programming
  languages. See the [parser support matrix](languages/support-maturity.md).
- **Infrastructure and deployment:** Terraform and Terragrunt, Kubernetes,
  Helm, Kustomize, CloudFormation, Argo CD, Flux, Crossplane, and Docker
  Compose.
- **Dependencies and images:** 13 package ecosystems, container images from 7
  registries (ECR, GHCR, Docker Hub, Harbor, GAR, ACR, JFrog), CycloneDX and
  SPDX SBOMs, and in-toto and SLSA attestations.
- **Security:** advisories, provider Dependabot alerts, reachability evidence,
  offline end-of-life runtime checks, and code-to-cloud exposure paths from
  untrusted handlers to IAM, secret, internet-exposed, SQL, and shell sinks.
- **Cloud and operations:** AWS (plus opt-in GCP, Azure, Vault metadata, live
  Kubernetes, and Terraform state), CI/CD runs, PagerDuty incidents, Jira work
  items, service catalogs (Backstage, OpsLevel, Cortex), and metadata-only
  observability (Grafana, Prometheus or Mimir, Loki, Tempo).
- **Documentation:** Markdown and Confluence claims, checked against live repo
  and graph truth with `eshu docs verify` in standalone
  [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`, backed by
  core's versioned `specs/docs-truth-surface.v1.json` contract).

The same query and truth model reaches you through the `eshu-mcp` server (219
read-only MCP tools in the verified core catalog; shipped standalone `eshu-mcp`
`v0.3.0` (`ghcr.io/eshu-hq/eshu-mcp:0.3.0`, used by Helm and the default
`eshu-deploy` Compose stack) expands to 228 tools — 224 under the opt-in
`production` profile — over Streamable HTTP (`POST /mcp`) with a 3-tool router
that adds `batch_call_tools`, while the embedded `eshu-mcp` `0.2.18` in
`eshu/Dockerfile` used by source-build `compose/docker-compose.neo4j.yml` ships
180 tools with the 2-tool router `find_tool` / `call_tool` over HTTP+SSE
(`GET /sse` + `POST /mcp/message`)), the HTTP API, the
`eshu` CLI, and a self-hosted Console with built-in OIDC, SAML, and GitHub
sign-in, TOTP multi-factor authentication, role-based access, and audit logs.

## Questions It Helps With

- Where is this function, workload, Terraform resource, or deployment config
  defined?
- Who calls this code, directly or transitively?
- Which deployed images contain this vulnerable package, and is it reachable?
- Which workloads share this database, queue, bucket, secret, or cloud resource?
- What secrets and IAM roles can this workload reach, and how?
- What repo and Terraform module own this cloud resource?
- What differs between staging and production?
- What is the blast radius of changing this service, module, API, or config?
- Which source files or manifests prove a relationship?

Every answer carries a truth label (`exact`, `derived`, `partial`, `fallback`,
or `unsupported`) that depends on the indexed evidence and the runtime profile.
See [Truth labels](reference/truth-label-protocol.md) and the
[Glossary](glossary.md#truth-label).

## Architecture In One Pass

- Collectors and parsers observe source truth and emit versioned facts.
- Postgres stores facts, queues, content, status, and recovery state. It is the
  authoritative store.
- The reducer admits evidence, correlates it, and writes the linked graph.
- Neo4j is the only validated graph backend, used by both deployments and local
  Docker Compose development. Embedded local storage (`eshu graph start` with
  NornicDB) is not currently validated and is deferred for future work.
- `eshu-api` reads Postgres and Neo4j directly. The Console, the `eshu-mcp`
  server, and the CLI reach your data through `eshu-api`; the MCP server holds
  no database connection of its own.

New to these terms? The [Glossary](glossary.md) defines each one in plain
English. For the full picture, read [Architecture](architecture.md).

## Who Uses It

| Team | Common use |
| --- | --- |
| Software engineers | Callers, implementations, dependency paths, dead-code candidates, complexity, and change surface. |
| Platform and SRE | Workload dependencies, deployment paths, shared infrastructure, and runtime and environment drift. |
| Security and supply chain | Vulnerable-dependency reachability, SBOM-to-image attestations, hardcoded secrets, secret-access paths, and IAM trust chains. |
| Compliance and audit | Resource consumers, infrastructure ownership, and audit paths with source citations. |
| Architects and tech leads | Cross-repo migrations, refactors, and multi-cloud re-platforming plans. |
| Engineering leadership | Change risk before it lands, ownership across the portfolio, and an honest view of what is and isn't covered. |
| New engineers | Service context without interrupting the team that owns it. |

## Why MCP Matters

MCP (Model Context Protocol) lets a coding assistant ask Eshu for indexed
evidence instead of guessing from the current file. Use it for questions like:

- "Who calls this function across indexed repos?"
- "What workload uses this queue in prod?"
- "Trace this RDS instance back to Terraform and source code."
- "What changes if I modify this service?"

Start with [Connect MCP](mcp/index.md) and
[Starter prompts](guides/starter-prompts.md).

## Start Here

- [Eshu for engineering leaders](for-leaders.md)
- [Use cases](use-cases.md)
- [Start here](start-here.md)
- [First successful run](getting-started/first-successful-run.md)
- [Connect MCP](mcp/index.md)
- [HTTP API](reference/http-api.md)
