# NornicDB Behavior Pitfalls: Patching Policy and `DELETE` Cost

Part of [NornicDB Behavior and Pitfalls](nornicdb-pitfalls.md). Covers when to patch NornicDB, relationship properties in `MERGE` identity, and zero-row relationship `DELETE` scan costs.

## When To Patch NornicDB

Patch NornicDB only when evidence supports one of these:

- a correctness fix for NornicDB itself
- a measured NornicDB performance win that generalizes beyond one Eshu symptom
- a measured Eshu runtime win proven by focused and corpus-level evidence

Before drafting a patch:

1. Write a failing test in `NornicDB-New`.
2. If the bug does not reproduce in NornicDB isolation, investigate Eshu first.
3. Build the patched binary into a unique image tag and pin that image only in
   the relevant test or Compose overlay.
4. Never overwrite a shared production image tag for a local experiment.

### How to patch: support the shape, mirror Neo4j, never fail loud

NornicDB's goal is drop-in Neo4j compatibility, and the maintainer has rejected
fail-loud patches more than once. When the fix is a Cypher executor bug:

- **Support every valid shape by mirroring Neo4j's semantics.** Do not fail
  loud, reject, or error on a shape Neo4j executes. Rejecting a valid query is
  not better than corrupting it. Teach the executor the shape; do not gate it
  with a guard that fires before the pipeline handoff and freezes valid queries
  out of the good executor.
- **Reference the Neo4j source.** The Cypher runtime lives under
  `community/cypher/` in the Neo4j monorepo. Use the checkout at
  `~/os-repos/neo4j`; clone it if absent (`git clone --filter=blob:none --sparse
  https://github.com/neo4j/neo4j ~/os-repos/neo4j`, then `git sparse-checkout set
  community/cypher`). Map the operator that governs the shape and cite it: for
  OPTIONAL MATCH that is `OptionalPipe` / `ApplyPipe` / `OptionalExpandAllPipe`
  (per left row, run the inner pattern; no match keeps the row and nulls the new
  variables); for aggregation it is `EagerAggregationPipe` and the front-end
  `isolateAggregation` rewrite.
- **Keep only the parse errors Neo4j itself raises** (for example `count()` with
  no argument). If unsure whether Neo4j accepts a shape, assume it does.

This is the standing contract; `.agents/skills/cypher-query-rigor` carries the
same rule for query authoring.

## Pitfall: Older Builds Ignore Relationship Properties In `MERGE` Identity

### Observed shape

Cypher says `MERGE (a)-[r:REL {k: 'one'}]->(b)` matches only a `REL`
relationship whose `k` is `'one'`, and creates one otherwise. NornicDB builds
before orneryd/NornicDB#290 ignored that property map while matching: the second
`MERGE` bound the relationship the first one created, so one edge existed where
the specification calls for two.

This was measured against the former `eshu-nornicdb-pr261:149245885258`
default while implementing issue #5691, through Eshu's own Bolt driver:

| Statement shape | Rows written | Edges after | `r.k` |
| --- | --- | --- | --- |
| two separate single `MERGE`s | 2 | **1** | `one` |
| one `UNWIND` batch, two rows | 2 | **1** | `one` |
| `UNWIND` batch, `k` also in the `SET` body | 2 | **1** | `two` |
| `UNWIND`, one row per statement | 2 | **1** | `one` |

Every shape collapses. This is not the `executeUnwindMergeChainBatch` fast
path — the single-statement case behaves identically — so splitting the batch,
shrinking `batchSize`, or re-running the statement does not recover the lost
edge. (Serializing the write would not fix it either; the second write matches
the first edge no matter how far apart the two run.)

### Why it matters

A writer that keys parallel relationships between the same two nodes on a
property does not get parallel relationships. It gets one edge whose properties
are whichever row the backend wrote last, with no error and no dead letter —
the same silent-empty failure class as the other pitfalls on this page, except
it under-reports rather than empties.

### Fixed secondary image and deployment order

The secondary NornicDB image moved to NornicDB v1.3.3 (`sha256:81cedbf4…`;
deployments use Neo4j as the supported graph backend). The prior source-built proof
used merged revision `3722b483c02c38a8e046d198f8768f200f31023c`. The corrected backend includes
pattern properties in relationship `MERGE` identity for plain, batched, and
explicit-transaction paths. The #5827 live proof starts with one legacy
endpoint-only relationship and replays two same-pair assertions in both orders;
all four Eshu provenance shapes finish with exactly two relationships. Duplicate
and eight-writer concurrent replays converge, and retracting one assertion
leaves the other intact.

Roll out the corrected NornicDB build before an Eshu build that makes a
relationship property part of writer identity. Eshu migration 096 reopens the
current affected reducer work so normal retract-before-write processing repairs
legacy collapsed rows; deploying the writer first against an older backend
would preserve the silent collapse.

Endpoint modeling remains useful when the distinguishing value is a domain
entity in its own right. It is no longer required as a backend workaround on
the corrected v1.3.3 artifact.

### Historical impact on two shipped writers

`batchCanonicalCodeownersOwnershipEdgeCypher` (`DECLARES_CODEOWNER`, keyed on
`pattern`/`source_path`) and `batchCanonicalSubmodulePinEdgeCypher`
(`PINS_SUBMODULE`, keyed on `path`) were both authored against the Cypher
semantics, and each carries a doc comment asserting the property key is what
keeps their edges parallel. On Neo4j it does. Running their EXACT shipped
statements against the former PR #261 build:

| Writer | Rows written | Edges after | Surviving edge |
| --- | --- | --- | --- |
| `DECLARES_CODEOWNER`, patterns `/src/*` then `/docs/*` | 2 | **1** | `pattern=/src/*`, `order_index=2` |
| `PINS_SUBMODULE`, paths `vendor/a` then `vendor/b` | 2 | **1** | `path=vendor/a`, `pinned_sha=<vendor/b's sha>` |

The result is worse than a lost row. The surviving edge keeps the FIRST row's
merge-key properties and takes the SECOND row's `SET` properties, so it is a
blend of two different declarations: a `PINS_SUBMODULE` edge that says
`vendor/a` is pinned at `vendor/b`'s commit. Neither writer has a
backend-required test, so nothing catches it. A repository with two CODEOWNERS
patterns owned by one team, or two submodules pointing at one target
repository, is the ordinary case rather than a corner case.

On the corrected pin these statements retain both relationships and their
matching properties. Deployments still running an older NornicDB build must not
trust those edge counts or per-edge properties.

### Reproducing

Point the offline replay tier at a NornicDB and run the committed IMPORTS proof,
which fails on any regression of the fold:

```bash
ESHU_REPLAY_TIER_LIVE=1 NEO4J_URI=bolt://localhost:7687 \
NEO4J_USERNAME=neo4j NEO4J_PASSWORD=change-me NEO4J_DATABASE=nornic \
go test ./internal/replay/offlinetier -run TestCanonicalImportEdgesGraphTruth -count=1 -v
```

Re-run it when the pinned NornicDB version changes. The IMPORTS fold remains a
valid narrowing even though the backend now supports parallel property-keyed
relationships.

## Pitfall: A Zero-Row Relationship `DELETE` Still Costs Proportional To Store Size

A `DELETE rel` whose `MATCH` selects nothing is not free. Its cost tracks the
size of the store, not the number of rows it removes, so a no-op retract that is
instant in a test fixture becomes seconds on a production-sized graph.

This is a backend defect, tracked upstream as
[orneryd/NornicDB#296](https://github.com/orneryd/NornicDB/issues/296). What
follows is how to work around it until that lands, not a shape to design
toward.

Measured on the pinned build, two stores, same image, same statement, same
parameters, all deleting zero rows. Trials interleaved between the stores so
cache warmth could not land entirely on one:

| statement (all match zero rows) | 1,675,949 relationships | empty store | ledger |
| --- | --- | --- | --- |
| `MATCH (r:Rationale)-[rel:EXPLAINS]->() WHERE r.repo_id IN $ids AND rel.evidence_source IN $srcs DELETE rel` | 18.603s / 17.653s / 18.071s | 0.021s / 0.022s / 0.023s | `ledger:5998-zero-row-explains-delete-large-store`, `ledger:5998-zero-row-explains-delete-empty-store` |
| `MATCH (r:Rationale)-[rel:EXPLAINS]->() DELETE rel` | 17.666s / 16.944s / 17.540s | 0.021s / 0.021s / 0.025s | `ledger:5998-zero-row-explains-delete-source-anchored` |
| `MATCH ()-[rel:EXPLAINS]->() DELETE rel` | 173.185s / 177.124s / 182.249s | not recorded | `ledger:5998-zero-row-explains-delete-untyped-both-ends` |
| `MATCH (r:Rationale)-[rel:EXPLAINS]->() WHERE ... RETURN rel LIMIT 1` (pre-change shape) | 0.021s (3 trials) | 0.021s (3 trials) | `ledger:5998-explains-existence-probe-read` |

The per-label DELTA retract carries the same store-size term. Its seven
statements, one per target label, cost 12.589s together on a
190,000-relationship store while deleting zero rows, against 0.291s on an empty
one (`ledger:5998-delta-per-label-retract-seeded-rerun`,
`ledger:5998-delta-per-label-retract-empty`). Both halves of that pair ran on
the same host against the same image, so the pair isolates store size on its own
terms; the empty-store half is from an earlier session than the seeded figure,
which the evidence doc records explicitly; it is not compared against the whole-repository rows above, which were
measured on a different host and a different store. The seven probes that guard
those deletes cost 0.31s and do not grow with the store
(`ledger:5998-delta-per-label-probe-seeded`,
`ledger:5998-delta-per-label-probe-empty`). This path runs on every incremental
sync, not once per generation.

An earlier row for the same shape, `ledger:5998-delta-per-label-retract-seeded`,
recorded 48.223s / 45.526s and did not reproduce. It is superseded by the rerun
above and kept only because the ledger is append-only. Do not cite it.

The large store held zero `Rationale` nodes and zero `EXPLAINS` edges, so every
`DELETE` above removed nothing. What the rows isolate:

- **The `DELETE` clause, not the `MATCH`.** Row 4 is row 1's identical
  `MATCH`/`WHERE` run as a bounded read, and stays cheap on the large store
  (ledger:5998-explains-existence-probe-read) while row 1's `DELETE` on the same
  selection does not (ledger:5998-zero-row-explains-delete-large-store). Row 4
  was measured before the guard's projection changed from `RETURN rel` to
  `RETURN true` (#5998 review F11); the shipped guard was not separately timed,
  but `RETURN true LIMIT 1` returns a literal instead of serializing a
  relationship over Bolt, so it is strictly cheaper than row 4 and row 4 bounds
  it from above.
- **Not the predicates.** Row 2 drops both property predicates and is marginally
  faster. This is *not* the [#3624](https://github.com/eshu-hq/eshu/issues/3624)
  index-defeat shape, where the predicates were the problem — here the worst
  cell has none.
- **Anchoring the source label is worth roughly 10x.** Row 3 leaves both
  endpoints untyped and costs an order of magnitude more than the
  label-anchored row 2 (ledger:5998-zero-row-explains-delete-untyped-both-ends).
- **Store size is the variable.** Rows 1, 2 and 4 each collapse to the same
  cheap cost on an empty store (`ledger:5998-zero-row-explains-delete-empty-store`,
  the empty-store trials in `ledger:5998-zero-row-explains-delete-source-anchored`'s
  note, and `ledger:5998-explains-existence-probe-read`, which measured both
  stores). Row 3 has no empty-store control in the ledger, so it is not claimed
  here: it establishes the source-anchoring cost against row 2 on the same
  store, which is all it is cited for.

### What to do

Guard a routine retract behind a bounded existence read when it can legitimately
match nothing. `ProbeExecutor` in `go/internal/storage/cypher` exists for this;
the rationale `EXPLAINS` retract uses it. The probe must mirror the retract's
`MATCH`/`WHERE` exactly, or it answers a different question than the delete it
guards.

Fail safe toward deleting. If the probe cannot run or errors, run the delete: a
redundant delete is only slow, whereas a skipped one leaves stale edges behind
permanently.

Treat the guard as temporary. When
[orneryd/NornicDB#296](https://github.com/orneryd/NornicDB/issues/296) is fixed
and the pin moves past it, a probe in front of a retract becomes a redundant
round trip rather than a saving, and the guards added for this reason can be
removed together.

Guarded: the rationale `EXPLAINS` retract (probe), and the #7285 workload
stale-edge retract in `reducer/workload/retract`, which reads each repository's
`DEFINES` and repository-side `EXPOSES_ENDPOINT` targets and sends an id-scoped
`DELETE rel` only for the stale pairs (none in steady state), falling back to its
keep-list delete when the read fails; that fallback's cost was not measured.
Known-unguarded: `canonical_retract.go`'s code-call retracts, `edge/writer/sql.go`,
`canonical_inheritance_retract.go`, `canonical/node/documentation_edges.go`,
`canonical_codeowners_edges.go`, `canonical_submodule_edges.go`, and
`canonical_deployable_unit_edges.go` build the same label-anchored
`MATCH ... DELETE rel` shape and none of them probe. `edge/writer/shell_exec.go`
belongs on the list too: its two retracts leave the source endpoint untyped
(`MATCH ()-[rel:EXECUTES_SHELL]->(target)`), and the table above shows leaving an
endpoint untyped costing an order of magnitude more than anchoring it.

None of these were measured; the numbers above cover the `EXPLAINS` shape only
(closest generic row: `ledger:5998-zero-row-explains-delete-source-anchored`). Measure before guarding.

### Why a small corpus cannot catch this

A 20-repo golden corpus is far too small for a store-size-proportional cost to
appear, so this class of regression passes replay gates green. Cost that scales
with the store needs a store-scale measurement, not a fixture.
