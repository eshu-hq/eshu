# Gate the Tier-3 reducer plugin protocol behind ADR-007 Decision Gate 3

Status: Proposed. This document specifies the gated `reducer-sdk/v1alpha1`
protocol. It does not approve a module release, a runtime host, or GA unlock.

**Tier-3 reducer plugins stay closed until ADR-007 Decision Gate 3 lands a
written protocol, deterministic intent validation, replay/idempotency tests,
and an explicit trust and sandbox model.** Manifests and community-index
entries that declare `componentType: reducer` fail closed today.

## Context

ADR-007 (`docs/internal/design/ecosystem-scaling-architecture.md`) keeps core
admission as the only graph writer. Tier 1 reducers live in
`go/internal/reducer/`. Tier 2 rule packs live in `go/internal/correlation/`.
Tier 3 is the optional out-of-process plugin boundary. Collectors already run
without Postgres, Neo4j, reducer, API, MCP, or workflow handles
(`docs/internal/gates/collector-extraction-policy.md`). Plugin trust stays
fail-closed (`docs/public/reference/plugin-trust-model.md`): index membership
is discovery-only and never a runtime trust grant.

Decision Gate 3 requires:

| Gate item | Required proof |
| --- | --- |
| Written protocol | This specification |
| Deterministic intent validation | Core rejects unknown fields, raw queries, and unbound identities |
| Replay and idempotency | Replaying the same grant, generation, and intents yields the same admission result |
| Trust and sandbox | OCI or process isolation, quotas, and a three-gate `ReducerGrant` |

## Protocol

Wire protocol: `reducer-sdk/v1alpha1`. Transport: NDJSON over stdio, one JSON
object per line. The host writes one request, then reads a stream of intents
and exactly one terminal record. Unknown fields fail closed.

### Request

| Field | Rule |
| --- | --- |
| `protocol_version` | Must be `reducer-sdk/v1alpha1` |
| `grant_id` | Host-issued grant identifier |
| `generation_id` | Durable generation the plugin may read |
| `facts` | Bounded fact batch; no datastore cursor |
| `deadline` | RFC 3339 instant; expiry cancels the plugin |

The request carries no SQL, Cypher, connection string, or credential.

### Intent records

Each intent line has `type` and `seq`. `seq` starts at 1 and increases by 1.

| `type` | Purpose | Required fields |
| --- | --- | --- |
| `node_intent` | Propose a node upsert or retract | `label`, `identity`, `op` (`upsert` or `retract`) |
| `edge_intent` | Propose an edge upsert or retract | `rel_type`, `from`, `to`, `op` |
| `finding_intent` | Propose a finding | `kind`, `subject`, `severity` |
| `terminal` | Close the stream | `state`, `intent_count` |

`NodeIntent`, `EdgeIntent`, and `FindingIntent` are candidate writes. Core
admission validates identity keys, ownership, truth ceiling, and retraction
before any writer runs. A plugin that emits raw SQL, Cypher, or a query
string fails the claim terminal and commits nothing.

`terminal.state` is `complete`, `retryable`, or `terminal`. `intent_count`
must equal the number of intent frames before the terminal record.

## ReducerGrant

A `ReducerGrant` is core-issued and fail-closed. All three gates must pass
before the host launches a plugin:

1. **Identity gate.** The grant names producer ID, version, and digest-pinned
   artifact. A missing, expired, or revoked grant denies launch.
2. **Surface gate.** The grant lists allowed fact kinds, graph labels, edge
   types, and finding kinds. An intent outside that set fails closed.
3. **Runtime gate.** Local trust policy, provenance, and operator allowlists
   admit the artifact. Community-index membership never satisfies this gate.

Anything outside a live grant fails at install, activation, and every run.

## Sandbox and quotas

OCI and process adapters reuse the collector extension-host isolation model:

- digest-pinned artifact only
- no network by default
- read-only root filesystem, non-root user, all capabilities dropped
- no Eshu datastore, graph, reducer, API, MCP, or workflow handles
- bounded stdin, stdout, and wall-clock deadline

Quotas fail closed:

| Bound | Enforcement |
| --- | --- |
| `maxFactsPerGeneration` | Host counts input facts and refuses a batch over the cap |
| `maxIntentsPerGeneration` | Host aborts before accepting the intent that would exceed the cap |
| `maxGenerationsPerHour` | Coordinator grant path, same shape as collector quotas |

A quota breach commits zero intents and records a typed error.

## GA unlock criteria

Tier-3 stays gated until every row is proven:

| Criterion | Evidence |
| --- | --- |
| Protocol freeze | This spec accepted and a conformance suite green |
| Intent validation | Positive, negative, and ambiguous admission tests |
| Replay | Duplicate delivery and crash-replay produce one admitted write set |
| Trust | Cosign provenance, revocation, and three-gate `ReducerGrant` tests |
| Sandbox | OCI and process isolation proof with no core handles |
| Operator signals | Bounded metrics, spans, or structured logs for grant, quota, and abort |
| Policy | ADR-007 Decision Gate 3 explicitly opened |

Until those proofs land, `componentType: reducer` remains reserved.

## Non-goals

- Shipping `eshu-sdk/reducer` in this slice
- Letting a plugin write Neo4j or Postgres
- Treating community-index membership as a runtime trust grant
- Opening GA without the Decision Gate 3 proofs above
