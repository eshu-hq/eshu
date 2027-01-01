<!-- docs-catalog
title: Correlation Pack Authoring
description: How to write a correlation-pack/v1 document and prove it with eshu-conformance correlation-dsl.
type: how-to
audience: contributor, maintainer
entrypoint: false
landing: false
-->

# Correlation Pack Authoring

Use this guide when you write a `correlation-pack/v1` document and need to
prove admission, suppression, abstention, determinism, and retraction before
the pack can enter CI.

A pack is a YAML or JSON rule document. Core decodes it with `pack.Decode`,
validates every bound, and evaluates facts in process. The pack never receives
a database handle.

The contract lives in `go/internal/correlation/pack`. Evaluation lives in
`go/internal/correlation/pack/evaluator`. The five AWS pilot packs are in
`go/internal/correlation/pack/testdata/aws/`.

## Write the pack

Every pack needs these sections:

| Section | What to declare |
| --- | --- |
| `api_version` | `correlation-pack/v1` |
| `metadata` | `name`, `version` (`MAJOR.MINOR.PATCH`), `domain` |
| `inputs` | Fact kinds the pack reads, with `same_scope` or `cross_scope` |
| `indexes` | Optional buckets over `extract_key` rules |
| `rules` | `extract_key`, `match`, `admit`, `derive`, and `explain` |
| `limits` | All six bounds; a pack may lower a hard cap, never raise it |
| `outputs` | `node`, `edge`, `node_properties`, or `finding` templates |
| `retraction.key` | A key built from `left`, `key`, and the `for_each` variable |

`truth_ceiling` may be `derived`, `partial`, or `fallback`. `exact` is rejected.
Unknown fields, missing limits, and unbounded caps fail closed.

Start from a pilot pack when the join looks similar. Keep synthetic fact IDs
and ARNs in fixtures.

## Write companion fixtures

`eshu-conformance correlation-dsl -pack <path>` needs evaluation cases. Pass
`-fixtures <path>`, or place one of these beside the pack. `-fixtures`
without `-pack` fails closed.

- `<pack>.fixtures.yaml`
- `<stem>.fixtures.yaml`
- `<stem>.fixtures/` containing `corpus.yaml`, `fixtures.yaml`, or `cases.yaml`
- `fixtures.yaml` or `corpus.yaml` in the same directory

The fixture document uses the same shape as the bundled corpus at
`go/tools/internal/conformance/testdata/correlation-dsl/corpus.yaml`:

- `positive` cases that must admit and emit the expected intent kinds
- `negative` cases that must suppress graph writes, still emit
  `admission_decision`, and match any declared `expect_state` and
  `expect_reason`

Fixture and pack file reads stay confined to their containing directory
(symlinks escaping that directory are rejected), and fixture YAML documents are
decoded strictly (unknown fields and trailing YAML documents fail closed).
- `ambiguous` cases that must abstain with bounded `CompetingWith`
- `retraction` cases with sibling writes, a tombstoned left fact, a
  remaining sibling, and `expected_retracted_keys` naming the exact
  `retraction_key` literals that must disappear

A fact with `tombstone: true` is omitted from the remaining evaluation.

## Run the suite

The suite is Docker-free and network-free. It decodes and validates the pack,
evaluates fixtures in process, and drives the generic Cypher writers against
an in-memory recording executor.

```bash
cd go/tools
go run ./cmd/eshu-conformance correlation-dsl -list-cells
go run ./cmd/eshu-conformance correlation-dsl -json
go run ./cmd/eshu-conformance correlation-dsl -shard 1/2 -json
go run ./cmd/eshu-conformance correlation-dsl -pack ./my-pack.yaml -fixtures ./my-pack.fixtures.yaml
```

Omit `-pack` to run the bundled corpus, including the five AWS pilot packs.

| Cell | What a pass means |
| --- | --- |
| `schema-validation` | Strict decode, validate, and digest match across YAML and JSON; invalid packs are rejected |
| `positive-admission` | Expected decisions admit and emit `node`, `edge`, `node_properties`, `finding`, and `admission_decision` intents; weaker evidence clamps truth |
| `negative-suppression` | Near-miss, missing, predicate-false, and stale inputs write no graph intents |
| `ambiguous-abstention` | Colliding `mark_ambiguous` buckets and tied `group_by` confidences abstain with zero graph writes |
| `determinism` | Reverse and shuffled fact orders produce byte-identical intent digests |
| `retraction-lifecycle` | A tombstoned input retracts only the fixture's `expected_retracted_keys`; sibling writes stay; generic Cypher writers retract the obsolete node, edge, or prefixed properties; replay is idempotent |

`eshu-conformance replay` also runs the bundled `correlation-dsl` check.

## Related pages

- [Collector Authoring](collector-authoring.md)
- [Extend Eshu](../extend/index.md)
- [Contributing](../contributing.md)
- [Correlation admission decisions](../operate/correlation-admission-decisions.md)
