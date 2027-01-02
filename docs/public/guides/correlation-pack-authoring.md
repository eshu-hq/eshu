<!-- docs-catalog
title: Correlation Pack Authoring
description: How to author, validate, test, diff, and deploy a correlation-pack/v1 rule pack.
type: how-to
audience: contributor, maintainer, operator
entrypoint: false
landing: false
-->

# Correlation Pack Authoring

Use this guide to write a `correlation-pack/v1` rule pack, prove its behavior
offline, and deploy it into `eshu-reducer` without modifying Go code in Eshu
core.

A correlation pack is a pure YAML or JSON document. Core decodes it with
`github.com/eshu-hq/eshu-sdk/rulepack` (`pack.Decode`), checks every bound and
reference, and evaluates facts in process. A pack never receives a database
handle; every decision routes through core admission, and core's generic graph
writers apply and retract admitted intents.

Start from the checked-in starter directory at
[`templates/rule-pack/`](https://github.com/eshu-hq/eshu/tree/main/templates/rule-pack),
which includes a working pack, a digest-pinned `manifest.yaml`, conformance
fixtures, and a 5-minute walkthrough.

## Where the contract and bundled packs live

| Location | Purpose |
| --- | --- |
| `github.com/eshu-hq/eshu-sdk/rulepack` (`rulepack/v0.2.0`) | Published Go SDK for decoding, validating, evaluating, manifest parsing, and six-cell conformance testing. |
| `specs/schemas/correlation-pack.v1.schema.json` | Draft 2020-12 JSON Schema for `correlation-pack/v1` documents (`$id: https://eshu.dev/schemas/correlation-pack/v1/correlation-pack.v1.schema.json`). |
| `specs/schemas/rule-pack-manifest.v1.schema.json` | Draft 2020-12 JSON Schema for `rule-pack-manifest/v1` manifests (`$id: https://eshu.dev/schemas/rule-pack-manifest/v1/rule-pack-manifest.v1.schema.json`). |
| `go/internal/correlation/pack/bundled/` | 13 first-party bundled packs (11 AWS infrastructure and posture packs under `aws/` and 2 code-metadata packs under `code/`) wired via `manifest.yaml`. |
| `go/internal/correlation/rules/packs/` | 13 first-party correlation packs covering IaC, container, and unified multi-cloud runtime drift domains. |
| `templates/rule-pack/` | Copy-and-customize starter pack, manifest, fixtures, and cookbook. |

Add a `# yaml-language-server: $schema=<path-to-schema>` comment on line 1 of
each pack and manifest file for inline editor validation and autocompletion in
VS Code, JetBrains IDEs, and Neovim (`yamlls`).

## Write the pack

Every `correlation-pack/v1` document declares these sections:

| Section | What to declare |
| --- | --- |
| `api_version` | `correlation-pack/v1` |
| `metadata` | `name`, `version` (`MAJOR.MINOR.PATCH`), `domain`, optional `description` and `owner` |
| `inputs` | Fact kinds the pack reads, with optional `schema_version` and `same_scope` (default) or `cross_scope` |
| `indexes` | Optional buckets over `extract_key` rules (`mark_ambiguous` default or `first_writer_wins`) |
| `rules` | `extract_key`, `match`, `rollup`, `admit`, `derive`, and `explain` rules |
| `limits` | All six hard bounds (`max_rules`, `max_matches`, `max_for_each`, `max_intents`, `max_expression_depth`, `max_input_facts`); a pack may lower a core cap, never raise it |
| `outputs` | `node`, `edge`, `node_properties`, or `finding` templates |
| `retraction.key` | A key built from `left`, `key`, and the `for_each` variable so tombstoned inputs retract prior writes |

`truth_ceiling` may be `derived` (default), `partial`, or `fallback`. `exact`
is rejected because authoritative core evidence reserves it. Unknown fields,
missing limits, and unbounded caps fail closed.

Keep synthetic fact IDs and ARNs in fixtures. Start from
`templates/rule-pack/packs/example.yaml` or one of the 13 bundled packs under
`go/internal/correlation/pack/bundled/` when the join shape is similar.

## Write companion fixtures

Both `eshu pack test` and `eshu-conformance correlation-dsl` evaluate a pack
against a fixture corpus. Pass `--fixtures <path>` (or `-fixtures <path>`), or
place one of these beside the pack:

- `<pack>.fixtures.yaml`
- `<stem>.fixtures.yaml`
- `<stem>.fixtures/` containing `corpus.yaml`, `fixtures.yaml`, or `cases.yaml`
- `fixtures.yaml` or `corpus.yaml` in the same directory

The fixture document uses the same schema (`schema_version: 1`) as
`templates/rule-pack/testdata/corpus.yaml` and the bundled corpus at
`go/tools/internal/conformance/testdata/correlation-dsl/corpus.yaml`:

- `positive`: cases that must admit and emit the expected intent kinds (and
  verify truth clamping when an input fact carries `partial` or `fallback`)
- `negative`: cases that must suppress graph writes, still emit
  `admission_decision`, and match any declared `expect_state` and
  `expect_reason`
- `ambiguous`: cases that must abstain with bounded `CompetingWith`
- `retraction`: cases with sibling writes, a tombstoned left fact, a remaining
  sibling, and `expected_retracted_keys` naming the exact `retraction_key`
  literals that must disappear

A fact with `tombstone: true` is omitted from the remaining evaluation. Pack
and fixture reads stay confined to their containing directory (escaping
symlinks fail closed), and fixture YAML documents are decoded strictly (unknown
fields and trailing documents fail closed).

## Validate, test, and diff with `eshu pack`

The standalone `eshu-cli` binary ships three offline-first commands built on
`github.com/eshu-hq/eshu-sdk/rulepack`:

| Command | Purpose |
| --- | --- |
| `eshu pack validate <path> [--manifest <manifest.yaml>] [--json]` | Decodes a pack file or directory, validates bounds and references, prints the canonical `sha256:` digest, and checks manifest grants when `--manifest` is passed. |
| `eshu pack test [path] [--fixtures <path>] [--shard k/n] [--list-cells] [--json]` | Runs the offline six-cell `correlation-dsl` conformance suite with zero containers or databases. |
| `eshu pack diff <path> [--baseline <old.yaml>] [--facts <facts.yaml>] [--json]` | Previews added, removed, and changed decisions and graph intents against local facts offline, or against a running API when `--service-url` or `--profile` is set. |

Inside a checkout of `eshu-hq/eshu`, you can also run the core conformance
runner directly. It executes the same six cells from `eshu-sdk/rulepack` and
drives core's generic Cypher writers against an in-memory recorder on
retraction cases:

```bash
cd go/tools
go run ./cmd/eshu-conformance correlation-dsl -list-cells
go run ./cmd/eshu-conformance correlation-dsl -json
go run ./cmd/eshu-conformance correlation-dsl -shard 1/2 -json
go run ./cmd/eshu-conformance correlation-dsl \
  -pack ../../templates/rule-pack/packs/example.yaml \
  -fixtures ../../templates/rule-pack/testdata/corpus.yaml
```

Omit `-pack` to run the bundled corpus across all shipped first-party packs.

| Cell | What a pass means |
| --- | --- |
| `schema-validation` | Strict decode, validate, and digest match across YAML and JSON; invalid and unbounded packs are rejected |
| `positive-admission` | Expected decisions admit and emit `node`, `edge`, `node_properties`, `finding`, and `admission_decision` intents; weaker evidence clamps truth |
| `negative-suppression` | Near-miss, missing, predicate-false, and stale inputs write no graph intents |
| `ambiguous-abstention` | Colliding `mark_ambiguous` buckets and tied `group_by` confidences abstain with zero graph writes |
| `determinism` | Reverse and shuffled fact orders produce byte-identical intent digests |
| `retraction-lifecycle` | A tombstoned input retracts only `expected_retracted_keys`; sibling writes stay; generic Cypher writers retract obsolete nodes, edges, or prefixed properties; replay is idempotent |

`eshu-conformance replay` also runs the bundled `correlation-dsl` check.

## Deploy an operator pack directory

To load your own packs into `eshu-reducer` beside the 13 embedded first-party
packs, place a `manifest.yaml` (`api_version: rule-pack-manifest/v1`) and your
pack YAML files in a read-only directory and set `ESHU_RULE_PACK_DIR` on the
reducer process:

```bash
export ESHU_RULE_PACK_DIR=/etc/eshu/rule-packs
```

At startup, `eshu-reducer` opens the directory through `os.Root` and fails
closed if any pack is missing a matching canonical `sha256:` `digest`, exceeds
1 MiB, traverses outside the directory or uses a symlink, names an unknown
worker lane or readiness phase, collides with a built-in domain, or writes a
label or edge type not granted in `manifest.yaml`. Add each custom domain to
the matching lane's `ESHU_REDUCER_CLAIM_DOMAINS` list so reducer workers claim
its work items.

## Related pages

- [Rule-Pack Starter Template](https://github.com/eshu-hq/eshu/tree/main/templates/rule-pack)
- [Reducer Plugin Authoring](reducer-plugin-authoring.md)
- [Collector Authoring](collector-authoring.md)
- [Extend Eshu](../extend/index.md)
- [Correlation admission decisions](../operate/correlation-admission-decisions.md)
