<!-- docs-catalog
title: Roadmap
description: Shows the public Eshu roadmap by committed, active, and later workstreams.
type: project
audience: evaluator, contributor, operator
entrypoint: true
landing: false
-->

# Roadmap

Eshu's roadmap is organized around proof gates and public GitHub issues, not
private plans or delivery dates. Use this page to see what is committed now,
what is next, and what remains deferred until the linked issue truth changes.

GitHub stays the durable source of truth:

- [Eshu Roadmap project](https://github.com/orgs/eshu-hq/projects/1)
- [Open Eshu milestones](https://github.com/eshu-hq/eshu/milestones)
- [Contract system epic #4566](https://github.com/eshu-hq/eshu/issues/4566)
- [Ifa conformance epic #4389](https://github.com/eshu-hq/eshu/issues/4389)
- [First-run epic #4592](https://github.com/eshu-hq/eshu/issues/4592)
- [Docs restructure epic #4593](https://github.com/eshu-hq/eshu/issues/4593)

## Now

Now means the work has landed or is the current public adoption lane. It is safe
to describe as committed, but not as a finished stable release unless the linked
gate says so.

| Workstream | State | Public source of truth | What readers can use now |
| --- | --- | --- | --- |
| Versioned collector-to-reducer contracts | Closed | [#4566](https://github.com/eshu-hq/eshu/issues/4566) | Contracted fact shapes, generated reference families, and drift gates give docs and reducers a shared source of truth. |
| Human-first docs architecture | Active | [#4593](https://github.com/eshu-hq/eshu/issues/4593) | The docs now route readers through Get Started, Tutorials, How-to Guides, Concepts, Reference, and Operate without removing the proof corpus. |
| Generated reference and docs checks | Active | [#4593](https://github.com/eshu-hq/eshu/issues/4593) | OpenAPI, MCP, environment, catalog, and prose checks keep public docs tied to repo truth. |
| First successful run path | Active | [#4592](https://github.com/eshu-hq/eshu/issues/4592) | Zero-credential demo (`eshu demo up`) and `eshu first-run` are shipped in `eshu-cli v0.2.3+` + `eshu-deploy`, paired with [Demo Mode](getting-started/first-five-questions.md#start-the-demo-stack), [First Successful Run](getting-started/first-successful-run.md), and [Start Here](start-here.md). |

## Next

Next means the work is in the adoption sequence and has public acceptance
criteria, but still needs issue closure or a stronger proof gate before it is
described as complete.

| Workstream | Planned outcome | Gate before calling it done |
| --- | --- | --- |
| First-run onboarding expansion | Broader UI/API onboarding proof and hosted-stack parity building on the shipped `eshu demo up` and `eshu first-run` flows (`eshu-cli v0.2.3+` + `eshu-deploy`). | [#4592](https://github.com/eshu-hq/eshu/issues/4592) closes with end-to-end UI/API agreement and hosted parity proof. |
| Ifa conformance platform | One conformance surface for docs, contracts, fixtures, and CI evidence. | [#4389](https://github.com/eshu-hq/eshu/issues/4389) closes with reproducible gates instead of one-off proof notes. |
| Docs restructure completion | The public docs become the default adoption route while maintainer/proof material remains searchable. | [#4593](https://github.com/eshu-hq/eshu/issues/4593) closes after every child issue is merged and the strict docs build stays green. |
| `0.x` stabilization beyond `v0.1.0` | Consistent runtime parity across local, Compose, and Kubernetes deployments following core `v0.1.0`. | Runtime parity, full E2E proof, query truth, collector readiness, deployment safety, and performance evidence all agree. |

## Later

Later means the direction is public, but the work should not be sold as
committed behavior until its issue or gate moves forward.

| Workstream | Deferred until | Why it is later |
| --- | --- | --- |
| Broader conformance automation | Ifa has a stable contract for docs, generated reference, fixtures, and product claims. | The project needs one repeatable proof path before adding more surfaces. |
| Additional generated reference families | Their source contracts have stable schemas and local drift gates. | Generated docs should only become canonical when stale output fails a gate. |
| Multi-team hosted onboarding and additional demo scenarios | Hosted onboarding workflows and additional synthetic scenarios beyond the shipped `eshu demo up` and `eshu first-run` flows have matching API, UI, and operator proof. | Expanded hosted onboarding should not depend on private infrastructure or unpublished delivery assumptions. |
| Promotion of gated cloud posture surfaces | Each collector proves source facts, reducer output, API/MCP readback, retries, and telemetry together. | A closed implementation issue does not automatically mean production readiness. |

## How The Work Fits Together

The adoption path is deliberately ordered:

1. **Contracts first.** The contract system gives collectors, reducers,
   generated reference, and docs one versioned source of truth.
2. **Generated reference next.** OpenAPI, MCP, environment, fact, and payload
   reference should be generated or checked from the repo instead of maintained
   by hand.
3. **Docs route humans.** The Diataxis docs split beginner paths from proof,
   reference, and maintainer material while keeping all of it searchable.
4. **First-run proves the promise.** The first-run lane must show a real
   evaluator how to get one useful answer without reading the whole reference
   corpus.
5. **Ifa closes the loop.** Conformance gates turn those docs, contracts, and
   examples into repeatable proof rather than screenshots or release notes.

## Release Stability Gates

Core `v0.1.0` is Eshu's first `0.1.x` release, and the project remains on `0.x`
lines while satellite extraction and proof gates converge. Pin release tags and
read the release notes before upgrading. Moving beyond `0.x` to a `1.0`
stability commitment requires these gates to agree:

| Gate | What must be true before a 1.0 stability commitment |
| --- | --- |
| Runtime parity | Docker Compose and Kubernetes use the same service contracts for API, MCP, ingester, reducer, workflow coordinator, claim-driven collectors, bootstrap, Postgres, and Neo4j (the canonical deployment graph backend per decision #7331). |
| Full E2E proof | A clean-volume run and a preserved-volume restart complete without dead letters, stale terminal state, or hidden recovery work. |
| Query truth | API and MCP reads return bounded, explainable results from indexed evidence instead of whole-graph scans or inferred shortcuts. |
| Collector readiness | Enabled collectors prove source collection, reducer projection, API/MCP read visibility, retries, and operator telemetry before becoming default deployment paths. |
| Deployment safety | Public Helm values, image tags, schema-bootstrap behavior, resource requests, pprof/debug knobs, and upgrade/rollback docs match the tested runtime. |
| Performance evidence | Large-corpus timing, queue drain, graph write behavior, memory, retry counts, and pprof evidence stay inside the documented performance envelope. |

## Promotion Readiness

Eshu sequences promotion by proof gate. A surface is production-promoted only
after it has a dedicated, idempotent, conflict-safe materialization path with
remote and Kubernetes proof. The tables below state what is promoted today and
what each remaining surface is blocked on, so a buyer does not need to read
[Collector And Reducer Readiness](reference/collector-reducer-readiness.md) to
learn that a surface is still gated.

### Cloud Posture Production Readiness

State uses the canonical readiness lanes defined in
[Collector And Reducer Readiness](reference/collector-reducer-readiness.md#readiness-vocabulary).
`implemented` is the only lane that asserts production readiness.

| Cloud posture surface | State | Gate before promotion |
| --- | --- | --- |
| AWS | `implemented` | None. AWS cloud resource materialization is promoted to production with conflict-safe, versioned graph updates. |
| GCP | `gated` | Scoped per-partition query proof and a deployed-environment promotion proof (an initial sanitized security-only smoke is complete); currently falls back to broad resource-scope lookups. |
| Azure | `gated` | Scoped per-partition query proof and a live tenant smoke ([#3066](https://github.com/eshu-hq/eshu/issues/3066)); currently falls back to broad resource-scope lookups. |
| EC2-instance and security-group nodes | `partial` | Scoped per-partition query proof; currently falls back to broad resource-scope lookups. |
| Kubernetes live posture | `foundation_only` | Dedicated materializer with conflict-safe graph updates and live Kubernetes (EKS) proof. |

### Value-Flow Reachability Rollout

Reachability is a per-ecosystem capability, not a single switch.

| Ecosystem | State | Gate or condition |
| --- | --- | --- |
| Go | Production path | govulncheck reachability, always on. |
| JVM, Maven, and Gradle | Partial | Bounded reducer family. |
| Python | Preview, opt-in | [`ESHU_EMIT_DATAFLOW`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/value-flow-emission.md) gate. |
| TypeScript and JavaScript | Preview, opt-in | [`ESHU_EMIT_DATAFLOW`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/value-flow-emission.md) gate. |

Value-flow emission ships as an explicitly gated preview. Launch copy that
mentions taint analysis or value-flow tracking must reference the gate; see
[Value-Flow Emission](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/value-flow-emission.md) for the decision
record.

### Retrieval And Graph Backend Evaluation

Neo4j is the supported canonical graph backend and NornicDB is secondary,
not supported for deployment (decision #7331); the Compose and local CLI
startup pins follow that decision's phase-2 landing. Semantic retrieval, BM25,
and vector search are separate evaluation
tracks. They should only move into default runtime behavior after memory,
startup, query latency, accuracy, and operator-debug evidence justify the
trade-off.

## How To Read The Board

- Milestones group release-sized outcomes.
- Labels identify domain ownership such as collectors, schema, supply chain,
  deployment, or API/MCP.
- Epic issues collect child work when a feature spans source collection,
  reducers, graph writes, API/MCP reads, deployment, and documentation.
- A closed issue means the scoped acceptance criteria were met; it does not
  automatically mean the whole feature family is release-ready.
