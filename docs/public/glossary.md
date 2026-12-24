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

### Ingester

The runtime that clones or syncs repositories, runs the parsers, and commits
the resulting facts. It is the main intake path for source code.

### Parser

Code that reads one file format (Go, Python, Terraform, a Helm chart) and
turns it into facts. Eshu ships parsers for 20 programming languages plus
infrastructure and configuration formats. See
[Parser support matrix](languages/support-maturity.md).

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
builds that image. See [Cross-source correlations](concepts/flows/correlations.md).

### Dead letter

The state for a work item that failed in a way retrying will not fix. It
stops retrying and waits for an operator, so one bad item cannot block the
rest of the queue.

### Fencing token

A number that goes up every time a work item is claimed. When a worker
writes its result, it includes its token, and the write is refused if a
newer claim already holds a higher one. This stops a slow or paused worker
from overwriting a newer worker's result after its claim has expired.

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
the same rules as the first run. See [Reducer queues](concepts/flows/reducer-queues.md).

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

![The Console Impact page for checkout-service, showing direct and transitive impact edges with truth and freshness labels](assets/console-impact-blast-radius.png)

### Change surface

The set of code, configuration, and infrastructure a proposed change touches,
before you count what depends on it. Blast radius starts from the change
surface and walks outward.

### Core read API

`eshu-core-api`, the process that answers queries from Postgres and Neo4j.
The MCP server, the HTTP API satellite, the Console, and the CLI all reach
your data through it. See [Architecture](architecture.md).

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

The protocol AI assistants such as Claude, Cursor, VS Code, and Codex use to
call tools. Eshu's MCP server exposes 219 read-only tools. See
[Connect MCP](mcp/index.md).

### Profile

The runtime shape Eshu is running in, such as a lightweight local workspace
or a full production deployment. A profile that lacks the data to answer a
question says so instead of returning a weaker answer.

### Router surface

An MCP setting (`ESHU_MCP_TOOL_SURFACE=router`) that shows your assistant two
tools, `find_tool` and `call_tool`, instead of the full list, so the tool list
takes less of the assistant's context.

### Truth label

The tag on every answer that says how much to trust it: `exact`, `derived`,
`partial`, `fallback`, or `unsupported`. See
[Truth labels](reference/truth-label-protocol.md).

## Project and deployment terms

### Satellite

A repository split out of the core so it can be built and released on its
own, such as `eshu-api`, `eshu-mcp`, or `eshu-cli`. Satellites read through
the core rather than keeping their own copy of the data.

### Workspace

On a laptop, the repository your editor or assistant has open. `eshu mcp
start` indexes the workspace with embedded local storage, so you can try Eshu
without running a shared service.
