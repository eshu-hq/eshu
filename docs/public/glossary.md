<!-- docs-catalog
title: Glossary
description: Plain-English definitions of the terms Eshu uses, from fact and reducer to fencing token and blast radius.
type: reference
audience: new-user, practitioner, evaluator, operator, contributor
entrypoint: false
landing: false
-->

# Glossary

Eshu borrows words from databases, compilers, and distributed systems. This
page explains each one in plain English and links to the page that holds the
exact contract. Terms are grouped by where you meet them, then listed
alphabetically within each group.

## Start here: 8 words you need

If you read nothing else, these eight words get you through the README and the
Console.

| Word | In one line |
| --- | --- |
| [Evidence](#evidence) | The file, manifest, or record behind an answer, cited so you can check it. |
| [Truth label](#truth-label) | The tag on every answer that says how sure Eshu is: `exact`, `derived`, `partial`, `fallback`, or `unsupported`. |
| [Graph](#canonical-graph) | The linked map Eshu builds: services, code, infrastructure, and owners, joined by relationships. |
| [Collector](#collector) | A read-only connector that reports what it sees in one outside system. |
| [MCP](#mcp-model-context-protocol) | The standard way AI assistants call outside tools such as Eshu. |
| [Blast radius](#blast-radius) | Everything that could be affected if you change one thing. |
| [Freshness](#freshness) | How current an answer is compared with the latest observation. |
| [SBOM](#sbom-software-bill-of-materials) | The ingredient list of a container image or application. |

## How data gets in

### Collector

A program that reads one outside system (a Git host, an AWS account, a
package registry, Jira) and reports what it saw as facts. Collectors only
observe. They never write the graph. See
[Collector and reducer readiness](reference/collector-reducer-readiness.md).

### Fact

One small, versioned record of something a collector or parser observed:
"this file defines function `handleCheckout`", "this image digest contains
package `lodash@4.17.20`". Facts are stored in Postgres exactly as observed.
Eshu never edits a fact; a newer observation produces a new fact. See
[Fact schema versioning](reference/fact-schema-versioning.md).

### Fact kind

The type of a fact, such as a function definition or a container image
manifest. Each kind has a versioned schema, so a reader always knows which
fields to expect.

### Generation

One complete snapshot of a scope. When a collector re-reads a repository, it
writes a new generation of facts. Older generations are kept for a while so
Eshu can compare them and retire what disappeared.

### IaC (infrastructure as code)

Describing servers, networks, databases, and deployments in files that live in
version control, instead of clicking through a console. Terraform, Helm charts,
Kubernetes manifests, and CloudFormation are all IaC. Eshu parses them so it
can link code to the infrastructure it runs on.

### Ingester

The runtime that clones or syncs repositories, runs the parsers, and commits
the resulting facts. It is the main intake path for source code. Today it runs
from the core `eshu` container image; the separate `eshu-ingester` repository is
an early skeleton.

### Parser

Code that reads one file format (Go, Python, Terraform, a Helm chart) and
turns it into facts. Eshu ships parsers for 20 programming languages plus
infrastructure and configuration formats. See
[Parser support matrix](languages/support-maturity.md).

### SBOM (software bill of materials)

The ingredient list of a container image or application: every package and
version inside it. Eshu reads SBOMs (CycloneDX and SPDX) and links them to the
images they describe, so it can answer "which running images contain this
vulnerable package?"

### Scope

The boundary of one observation: a repository, a cloud account, a registry
namespace. Facts, generations, and freshness are all tracked per scope.

## How data becomes the graph

### Admission

The reducer's decision about whether a piece of evidence is strong enough
to become graph truth. Weak or ambiguous evidence is held back instead of
guessed into an edge.

### Canonical graph

The linked picture Eshu builds in Neo4j: nodes for repositories, functions,
workloads, images, cloud resources, and edges such as `CALLS`, `DEPLOYS`, or
`RUNS_IN`. "Canonical" means it is the one version every surface reads. See
[Graph model](concepts/graph-model.md).

### Claim

Taking ownership of one queued work item so that only one worker processes
it at a time. A worker claims an item, does the work, and then acknowledges
it, retries it, or sends it to the dead-letter state. A claim expires if the
worker stops renewing its lease.

### Correlation

Joining facts from different sources into one relationship. For example,
linking a Kubernetes deployment, the image it runs, and the repository that
builds that image. See [Cross-source correlations](concepts/flows/pipeline.md#cross-source-correlations).

### Dead letter

The state for a work item that failed in a way retrying will not fix. It
stops retrying and waits for an operator, so one bad item cannot block the
rest of the queue.

### Fencing token

A number that goes up every time a work item is claimed. When a worker
writes its result, it includes its token, and the write is refused if a
newer claim already holds a higher one. This stops a slow or paused worker
from overwriting a newer worker's result after its claim has expired.

### Idempotent

Safe to repeat. An idempotent write gives the same result whether it runs once
or five times, so a retried or replayed job can't create duplicates. Eshu's
graph writes are idempotent, which is what makes retry and replay safe.

### Lease

A time limit on a claim. The worker must renew it while it works. If the
worker crashes, the lease runs out and another worker can claim the item.

### Materialization

Writing computed results into storage ahead of time so that reads are fast.
The reducer materializes graph edges and read models; queries then read the
stored result instead of recomputing it.

### Projection

Turning facts into a stored shape that something else reads: graph nodes and
edges, searchable content, or a summary table. The projector handles the
shapes that come from one source; the reducer handles the ones that need
several sources together.

### Read model

A table built for one kind of question, such as a rollup of vulnerable
packages per service. It is derived from facts and can always be rebuilt.

### Reducer

The worker that claims queued work, loads the facts it needs, decides what
is true, and writes the canonical graph and read models. Some pages call it
the resolution engine. It owns retry, replay, and repair, so a re-run follows
the same rules as the first run. See [Reducer queues](concepts/flows/pipeline.md#reducer-queues).

### Replay

Running the reducer again over facts that are already stored. Because facts
are never edited and graph writes are idempotent, a replay produces the same
graph as the original run.

## How you read it back

### Blast radius

Everything that could be affected if you change one thing: the callers of a
function, the services that depend on a module, the workloads that share a
database. Eshu separates direct impact from transitive impact (impact that
arrives through another dependency) and shows the evidence for each link.

### Change surface

The set of code, configuration, and infrastructure a proposed change touches,
before you count what depends on it. Blast radius starts from the change
surface and walks outward.

### CVE, KEV, and EPSS

Three vulnerability terms that travel together. A **CVE** (Common
Vulnerabilities and Exposures) is the public ID for one known vulnerability,
such as `CVE-2021-44228`. **KEV** is CISA's Known Exploited Vulnerabilities
catalog: CVEs attackers are actually using. **EPSS** (Exploit Prediction
Scoring System, from FIRST) estimates how likely a CVE is to be exploited soon.
Eshu reconciles these with OSV and NVD advisories to rank what to fix first.

### eshu-api

The HTTP API service. It reads Postgres and Neo4j directly and answers every
query; the Console, the MCP server, and the CLI all reach your data through it,
so every surface returns the same answer. A separate headless process,
`eshu-core-api`, handles admin bootstrap, sign-in session refresh, and health
probes and serves no query routes. See [Architecture](architecture.md).

### Evidence

The facts behind an answer: the file and line, the manifest, or the API
response that supports a relationship. Eshu answers cite their evidence so
you can check them.

### Freshness

How current an answer is compared with the latest observation: `fresh`,
`stale`, `building`, or `unavailable`. A healthy process does not guarantee a
fresh answer; indexing may still be catching up. See
[Freshness and convergence](operate/freshness-convergence.md).

### MCP (Model Context Protocol)

The protocol AI assistants such as Claude, Cursor, VS Code, Codex, and
Antigravity use to call outside tools. Eshu's verified core MCP catalog defines
221 read-only tools; shipped `eshu-mcp` `v0.3.0`
(`ghcr.io/eshu-hq/eshu-mcp:0.3.0`, used by Helm, default `eshu-deploy` Compose,
and embedded in `eshu/Dockerfile` for source-build
`compose/docker-compose.neo4j.yml`) expands to 228 tools — all 228 advertised
by default, or 224 when its opt-in `production` query profile is enabled — over
Streamable HTTP (`POST /mcp`) and legacy HTTP+SSE (`GET /sse` +
`POST /mcp/message`) with a 3-tool router (`find_tool`, `call_tool`,
`batch_call_tools`). See [Connect MCP](mcp/index.md).

### Neo4j

The graph database Eshu stores its linked map in. Neo4j is the only validated
graph backend, used by both Helm deployments and local Docker Compose
development. Embedded local storage (NornicDB) is not currently validated and
is deferred for future local-mode work.

### Postgres (PostgreSQL)

The relational database that holds everything Eshu observed: facts, work
queues, status, content, and read models. It is Eshu's authoritative store; the
graph can always be rebuilt from it. See
[Backup and restore](operate/graph-rebuild-from-facts.md#what-to-back-up-and-restore-order).

### Profile

The runtime shape Eshu is running in, such as a lightweight local workspace
or a full production deployment. A profile that lacks the data to answer a
question says so instead of returning a weaker answer.

### Router surface

An MCP setting (`ESHU_MCP_TOOL_SURFACE=router`) that shows your assistant the
router tools (`find_tool`, `call_tool`, and `batch_call_tools` in `eshu-mcp`
`v0.3.0`; core's env registry and the `ESHU_MCP_REF=v0.2.18` local-installer
pin describe the 2-tool `find_tool`/`call_tool` baseline)
instead of the full list, so the tool list takes less of the assistant's
context. The default surface is `full`.

### Service story

Eshu's one-page explanation of a service: what it does, where its code lives,
how it is deployed, what it depends on, who owns it, and which docs and
incidents mention it, with the evidence for each part. Some pages call it a
dossier. The `get_service_story` MCP tool returns it.

### Truth label

The tag on every answer that says how much to trust it. See
[Truth labels](reference/truth-label-protocol.md) for the exact contract.

| Label | Meaning |
| --- | --- |
| `exact` | Read straight from authoritative graph truth, such as a parsed call or a declared deployment. |
| `derived` | Computed deterministically by linking indexed evidence. |
| `partial` | Eshu hit its work budget before proving the answer complete. You get an ordered first page plus a cursor to continue. |
| `fallback` | A useful lead from exploratory evidence, not authoritative for the question. |
| `unsupported` | The running profile can't answer accurately, so Eshu refuses (`unsupported_capability`) instead of guessing. |

## Project and deployment terms

### Helm

The package manager for Kubernetes. A Helm chart bundles the manifests needed
to run an application. Eshu's chart lives in
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

### OIDC and SAML

Two standards for single sign-on. OIDC (OpenID Connect) and SAML let people
sign in to the Eshu Console with the identity provider your company already
uses, such as Okta, Entra ID, or Google, instead of a separate password.

### Satellite

A repository split out of the core so it can be built and released on its
own, such as `eshu-api`, `eshu-mcp`, or `eshu-cli`. Satellites share the same
Postgres and Neo4j stores (directly for `eshu-api`, through `eshu-api` for the
others) rather than keeping their own copy of the data.

### Terraform

A widely used IaC tool. You describe cloud resources in `.tf` files and
Terraform creates and updates them. Eshu parses Terraform and, with the
optional collector, Terraform state, so it can trace a cloud resource back to
the module and repository that own it.

### Workspace

On a laptop, the repository your editor or assistant has open. `eshu mcp
start` indexes the workspace with embedded local storage, so you can try Eshu
without running a shared service.
