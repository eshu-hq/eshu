# Specify the Tier-3 reducer plugin protocol that passed ADR-007 Decision Gate 3

Status: Accepted for Decision Gate 3. This document specifies the
`reducer-sdk/v1alpha1` protocol as published in `eshu-sdk/reducer` v0.1.0 and
as implemented by the core host in `go/internal/reducer/extensionhost`. It
does not approve GA unlock. Reducer components are still not installable:
`componentType: reducer` manifests and community-index entries fail closed in
`component.Registry.Install`, `verify`, and `enable`.

**ADR-007 Decision Gate 3 has passed: the written protocol, deterministic
intent validation, replay/idempotency tests, and the trust and sandbox model
are all proven.** This page is the written protocol. The IAM role-chain pilot
(`13758-tier3-reducer-pilot.md`) is the end-to-end proof through both
runners and on Neo4j. The GA unlock criteria below stay open: runtime wiring,
the install path, signed provenance, and namespaced graph persistence.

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

| Gate item | Required proof | Status |
| --- | --- | --- |
| Written protocol | This specification | Written against SDK v0.1.0 |
| Deterministic intent validation | Core rejects unknown fields, raw queries, secret-like keys, and unbound identities | Built in the SDK reader and the host admission plan |
| Replay and idempotency | Replaying the same claim and intents yields the same write set | Tested: shuffled order, retry after a writer failure, and eight concurrent pilot retries in memory and four on Neo4j converging |
| Trust and sandbox | OCI or process isolation, quotas, and a three-gate `ReducerGrant` | Built; the pilot runs through a digest-pinned `OCIRunner`; the install path is not open |

## Versions

| Module | Version | Use |
| --- | --- | --- |
| `eshu-sdk/reducer` | `v0.1.0` | Wire types, `Guard`, NDJSON `stream`, `conformance` harness |
| `eshu-sdk/collector` | `v0.6.2` | Telemetry delta shape the replayer consumes |

`reducer.Telemetry` is a field-for-field copy of the collector `Telemetry`.
The host converts one into the other before replay, and a test pins the two
shapes together.

## Protocol

Wire protocol: `reducer-sdk/v1alpha1`. Transport: NDJSON over stdio. The host
writes one JSON request to stdin. The plugin writes a stream of frames to
stdout and closes it with exactly one `terminal` frame. Unknown fields fail
closed.

### Request

| Field | Rule |
| --- | --- |
| `protocol_version` | Must be `reducer-sdk/v1alpha1` |
| `grant_id` | Host-issued grant identifier; the host sends `<producerID>@<version>` |
| `claim` | `component_id`, `instance_id`, `domain`, `scope{id,kind}`, `generation_id`, `work_item_id`, `fencing_token`, `attempt`, `deadline` |
| `facts` | Bounded fact batch (`kind`, `schema_version`, `stable_key`, `observed_at`, `payload`); no datastore cursor |
| `quotas` | `max_facts_per_generation`, `max_intents_per_claim`, `max_bytes_per_intent`; each positive and under a ceiling |
| `contract` | Declared input fact kinds plus the `labels`, `edge_types`, and `finding_kinds` the plugin may touch |

The request carries no SQL, Cypher, connection string, or credential. The host
limits it to 1 MiB.

### Frames

Every frame has `type` and `seq`. `seq` starts at 1 and increases by 1.

| `type` | Payload |
| --- | --- |
| `node_intent` | `label`, `identity`, `properties` |
| `edge_intent` | `rel_type`, `from`, `to` (each `label` plus `identity`), `properties` |
| `finding_intent` | `kind`, `subject`, `severity`, `summary` |
| `status` | `class` (`progress`, `warning`, `failure`, `complete`), bounded counters |
| `terminal` | `state`, `claim`, `generation`, `intent_count`, `status_count`, `metadata`, `telemetry` |

Every intent also carries `op` (`upsert` or `retract`), `idempotency_key`,
`retraction_key`, `truth_layer`, `confidence` in [0,1], `provenance`, and
optional `evidence` and `citations`.

`terminal.state` is `complete`, `retryable`, or `terminal`. The terminal claim
must equal the request claim. `intent_count` and `status_count` must equal the
frames read. A `retryable` or `terminal` stream carries zero intents and a
failure status (a retryable one also names `retry_after_seconds`).

### What the host checks

The host reads the whole stream through `stream.Read` with the claim, quotas,
and contract all set. Each check fails the claim with nothing committed.

| Check | Failure |
| --- | --- |
| Sequence, terminal, counts, trailing data | `ErrProtocol` |
| Claim echo on the terminal | `ErrProtocol` |
| Unique `idempotency_key`, non-empty `retraction_key`, valid `truth_layer`, confidence in [0,1] | `ErrProtocol` |
| Secret-like keys or values, raw SQL or Cypher text | `ErrProtocol` |
| `max_intents_per_claim`, `max_bytes_per_intent` | `ErrProtocol` (wraps `reducer.ErrQuotaExceeded`) |
| Label, edge type, or finding kind outside the declared contract | `ErrProtocol` |
| Stdout larger than the host limit | `ErrStdoutLimit` |
| Non-zero exit or launch failure | `ErrLaunch` |
| Claim deadline or `MaxExecutionDuration` | `ErrExecutionTimeout` |

## ReducerGrant

A `ReducerGrant` is core-issued and fail-closed:

| Field | Meaning |
| --- | --- |
| `ProducerID`, `Version` | The installed component (`metadata.id`, `metadata.version`); versions compare normalized, so `v1.2.3` equals `1.2.3` |
| `Surface`, `Name` | `label`, `edge_type`, or `finding_kind`, and the core name it covers |
| `Domain` | The reducer domain the grant is valid for |
| `Scope` | The claim scope kind the grant is valid for; empty never matches |
| `ExpiresAt`, `Revoked` | A zero or past expiry is expired; a revoked grant never matches |

Grants live in the component registry home (`reducer_grants` in the registry
state). A missing file means zero grants. A corrupt or unreadable store denies
the whole run, including a plugin that declares only namespaced surfaces.

### Surface classes

| Class | Rule | Needs a grant |
| --- | --- | --- |
| core | Label is a registered graph label; edge type is registered; finding kind has no `.` | Yes |
| namespaced | Label or edge type starts with the producer prefix; finding kind is `<producerID>.<rest>` | No; the manifest declaration is enough |
| denied | Anything else | Never allowed |

The producer prefix lowercases the producer ID, maps `.` and `-` to `_`, and
appends `_`. `dev.acme.widgets` gives `dev_acme_widgets_`. An ID that does not
start with a lowercase letter has no prefix. Core is decided first, so a
registered name is never namespaced. Endpoint labels and finding subjects go
through the same classification.

### Three gates

All three apply the same rule.

| Gate | Where | What it checks |
| --- | --- | --- |
| Install | `extensionhost.CheckInstall` | Manifest validity, derivable prefix, every declared surface classifies, no namespaced name is declared by another installed reducer, and every core surface has a live grant for any domain and scope |
| Activation | `NewHost`, and again before each launch | Same as install, and at launch time also the claim's domain and scope kind |
| Emission | After the stream is read, before any write | Every surface the output actually uses, against a fresh grant read and a fresh clock |

Grant deny reasons: `no_matching_grant`, `revoked`, `expired`,
`domain_mismatch`, `scope_mismatch`, `grants_unreadable`, and `not_namespaced`.
A claim whose domain equals a built-in reducer domain is refused.

For now `component.Registry.Install` does not accept reducer components
and adds no command that issues grants. `CheckInstall` is exported and tested
so the install path can call it later.

## Admission and writes

Admission sorts intents by `idempotency_key`, re-checks uniqueness, classifies
every surface, validates each intent against the graph writer contracts, and
then writes. It builds the whole plan before the first write.

| Rule | Detail |
| --- | --- |
| Ownership fence | Scope, `evidence_source` (`reducer/plugin/<producerID>`), and `rule_pack` (the producer ID) come from the host and claim, never the plugin |
| Node upsert | Generic node writer with `PreserveForeignOwner`, so a node another writer owns is left alone |
| Node retract | Identity-keyed, scope- and owner-fenced, `OrphanOnly` |
| Edge upsert | Generic edge writer with `PreserveForeignOwner`; both endpoints must already exist. A relationship another writer owns between the same endpoints keeps its properties and provenance |
| Edge retract | Exact-pair: removes only the plugin-owned edge of that type between the named source and the named target, fenced by scope, `evidence_source`, and `rule_pack`. A sibling edge from the same source to another target, plugin-owned or not, is never touched. Composite identities are supported |
| Identities | Must match a registered key group. Keys that are numeric in the graph (`line_number`, `function_line_number`, `order_index`) are refused because intent identities are strings |
| Properties | Scalars, or lists of scalars. Provenance names, identity keys, nested maps, and nulls are refused |
| Collisions | Two intents on one node or one exact edge (source, type, target) in one claim fail the claim with `ErrIntentCollision`. Different targets from one source do not collide |
| Write order | Edge retracts, node retracts, node upserts, edge upserts |

`retraction_key` is validated and kept in span events and logs. It is not
used to select what a retract removes: each retract intent names the exact node or
(source, target) edge it withdraws, so a plugin that withdraws a group of
assertions emits one retract per assertion. It is never a
metric label.

### Truth ceiling

The host never stamps `exact`. Confidence at or above 0.8 maps to `derived`;
anything lower maps to `heuristic`. The caller may pass a heuristic ceiling
when the weakest input fact carries weak `source_confidence`, which forces
every write to `heuristic`.

### Admission-only surfaces

Today, namespaced nodes and edges and all findings are validated, sorted,
and counted (`admitted_unrouted`) but routed to no writer. No graph-ready
signal is emitted for them. Persisting them needs its own design.

### Atomicity

The host does not claim a graph transaction across statements. Every error
before the first write commits nothing. After that, each write is idempotent
under retry and concurrent execution, and a writer failure returns a
retryable `ErrWrite`. A retry repeats the writes already made and finishes the
rest.

## Sandbox and quotas

OCI and process adapters share launch code with the collector host
(`go/internal/runtime/sandbox`):

- OCI: digest-pinned image, `--network none`, `--read-only`, `--cap-drop ALL`,
  `--security-opt no-new-privileges`, a validated numeric non-root user (default
  `65532:65532`; bare `uid` pinned to `uid:uid`; uid/gid `0`, names, and
  malformed or flag-like values refused), and an `ExtraArgs`
  allowlist (resource limits, `--label`, `--init`, and `--stop-timeout`); every
  other flag is refused, so no mount, device, port, daemon log driver
  (`--log-driver` / `--log-opt`), namespace, entrypoint, or environment flag
  can be added
- the digest must be real: an all-zero `sha256` digest is refused
- process: allowlisted environment (`KeepEnv`), `ScrubEnv`, and W3C
  `TRACEPARENT` and `TRACESTATE` from the run context
- no Postgres, Neo4j, or queue credential: credential-named environment
  entries are refused
- bounded stdin, stdout, and wall-clock time (`MaxExecutionDuration` and the
  claim deadline)

| Bound | Enforcement |
| --- | --- |
| `max_facts_per_generation` | `Request.Validate` refuses a batch over the cap |
| `max_intents_per_claim` | `Guard.Admit` refuses the intent that would exceed it |
| `max_bytes_per_intent` | `Guard.Admit` measures the encoded intent |

A quota breach commits zero intents and records a typed error. The
`maxGenerationsPerHour` quota from the first draft is not part of the SDK
contract and is not enforced here.

## Operator signals

The host emits `eshu_dp_reducer_extension_*` metrics with closed labels, the
`reducer.extension.run` span, and structured logs. Terminal telemetry deltas
replay through `go/internal/runtime/replay` and are counted on
`eshu_dp_extensionhost_reducer_telemetry_drops_total` when dropped. See
`docs/public/reference/telemetry/metrics-ingestion-collectors.md`.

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
| Install path | `componentType: reducer` installable only behind the gate, with a grant-issuing command |
| Persistence | A design for namespaced node, edge, and finding writes |
| Policy | ADR-007 Decision Gate 3 explicitly opened (done) |

Until those proofs land, `componentType: reducer` remains reserved.

## Non-goals

- Letting a plugin write Neo4j or Postgres
- Treating community-index membership as a runtime trust grant
- Opening GA before every GA unlock criterion above is proven
- Opening reducer installs or issuing grants from a command yet
- Persisting namespaced nodes, edges, or findings yet
