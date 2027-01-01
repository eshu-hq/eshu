# Correlation Pack

## Purpose

`correlation/pack` is the contract for `api_version: correlation-pack/v1`
documents: declarative rule packs that a loader can read from YAML or JSON and
the `evaluator` sub-package can run. It owns the typed shape, the strict
decoder, the canonical digest, and the validator. It does not evaluate
anything.

The older `correlation/rules` package still holds the fourteen first-party
packs as Go values for the legacy `engine`. This package is the successor
contract those packs migrate to.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["pack document\n(YAML or JSON)"] --> B["pack.Decode\nstrict + defaults"]
  B --> C["Pack.Validate\nbounds + references"]
  C --> D["Pack.Digest\nsha256 of canonical JSON"]
  C --> E["evaluator.Evaluate\nfacts in, decisions + intents out"]
  D --> E
  E --> F["core admission\nwrites the graph"]
```

## Ownership boundary

- Owns: `Pack` and its nested types, `Decode`, `Pack.Normalized`,
  `Pack.Validate`, `Pack.Digest`, `WeakerOf`, the hard caps
  re-exported from `github.com/eshu-hq/eshu-sdk/rulepack`, and the truth-level
  scale (`TruthLevel`, `CoreTruthCeiling`).
- Does not own: running a pack (`evaluator`), the legacy rule schema
  (`rules`), candidate and state types (`model`), or graph writes.
- `specs/schemas/correlation-pack.v1.schema.json` describes the same shape for
  authors and editors. The Go decoder is the enforcing implementation.

## Pack shape

| Section | Purpose |
| --- | --- |
| `metadata` | `name`, `version` (MAJOR.MINOR.PATCH), `domain`, optional `description` and `owner`. |
| `inputs` | Fact kinds the pack reads, each with an optional `schema_version` (`MAJOR.MINOR.PATCH`) and scope mode: `same_scope` (default) joins only facts that share a `ScopeID`, `cross_scope` joins across scopes. |
| `indexes` | Bucket the keys of one `extract_key` rule (or multiple via `rules`). `conflict_policy` is `first_writer_wins` (first fact in sorted scope/ID order) or `mark_ambiguous` (default; the match abstains). |
| `rules` | `extract_key` computes a key (optionally gated by `when` and/or per list element with `for_each`), `match` looks it up (with optional `joins` for multi-hop/3-way lookups), `rollup` classifies grouped items (by subject fact or across facts with `group_by_key`, collecting `unique_values` or `max_int`) into a deterministic fail-closed summary, `admit` decides with a three-valued `when` predicate and a confidence, `derive` emits outputs, `explain` attaches a message. |
| `tie_policy` | `abstain_ambiguous` (default) or `abstain_on_conflict`. Neither breaks a tie by identifier order. |
| `duplicate_policy` | Optional. `first_writer_wins`, `last_writer_wins`, or `max_source_order_key` collapses duplicate node/node_properties intents that share an identity. Empty keeps fail-closed intent collision. |
| `truth_ceiling` | `derived` (default), `partial`, or `fallback`. `exact` is rejected. |
| `limits` | `max_rules`, `max_matches`, `max_for_each`, `max_intents`, `max_expression_depth`, `max_input_facts`. All required. |
| `outputs` | `node`, `edge` (supporting composite `from_keys`/`to_keys` and parallel `edge_identity_keys`), `node_properties`, or `finding` templates a `derive` rule emits. |
| `retraction` | The key a later run uses to retract what this run wrote. |

Expressions pick one source (`ref`, `literal`, `coalesce`, `concat`, `stable_id`,
`join_list`, `map_kv`) and then apply a chain from the closed normalizer set:
`trim`, `lower`, `upper`, `arn_tail`, `strip_prefix`, `strip_suffix`,
`regex_extract`, `cidr_canonical`. Regexes must be valid RE2 and anchored with
`^` and `$` around the whole pattern.

## Exported surface

- `Decode(data) (Pack, error)` — strict parse, defaults, validate; errors wrap
  `ErrDecode` (and `ErrInvalid` for contract violations).
- `Pack.Validate`, `Pack.Normalized`, `Pack.Digest` (`sha256:<hex>`).
- Enums: `RuleKind`, `ScopeMode`, `ConflictPolicy`, `TiePolicy`, `TruthLevel`,
  `OutputKind`, `NormalizerOp`, `PredicateOp`, `AggregateMode`, `RollupCollectMode`.
- `WeakerOf(a, b)`.
- Hard caps: `HardMaxRules`, `HardMaxMatches`, `HardMaxForEach`,
  `HardMaxIntents`, `HardMaxExpressionDepth`, `HardMaxInputFacts`,
  `HardMaxRecords` (100,000 — bounds total extracted records per `Evaluate`
  run across all `extract_key` rules, so a run's total extracted records, not
  just its input fact count, must fit under that bound, failing closed with
  `ErrInputLimit`), and the list-size caps re-exported from
  `github.com/eshu-hq/eshu-sdk/rulepack`.

## Dependencies

Delegates the `correlation-pack/v1` types, strict decoder, canonical digest,
validator, and hard caps to `github.com/eshu-hq/eshu-sdk/rulepack`. Tests also
import `apicontract` and the reducer admission `decision` package to pin the
shared truth-level and state vocabularies; production code does not.

## Telemetry

None. Decoding and validation are pure. The evaluator returns counters for the
caller to emit.

## Gotchas / invariants

- A JSON document is detected by a leading `{`. YAML flow mappings that start
  with `{` therefore get the stricter JSON rules.
- `encoding/json` keeps the last of two equal keys and matches struct tags
  case-insensitively (`"API_VERSION"` binds `api_version`, and `"TIE_POLICY"`
  overwrites `tie_policy`). The decoder therefore walks the token stream
  against the `Pack` type and rejects duplicate keys and any struct key that is
  not an exact json tag. `yaml.v3` rejects both natively.
- `Rule.Confidence`, `Rule.MinConfidence`, and `Rule.MaxMatches` are pointers.
  An `admit` rule must set both confidences and a `match` rule must set
  `max_matches`; a stray value, even `0`, on any other rule kind is rejected.
  An explicit `0` stays in the marshaled JSON, so it matches the schema.
- List order is part of the pack and changes the digest. Map key order does not.
- Bounds are static as well as per node: one expression may have at most
  `HardMaxExprCost` nodes and one predicate at most `HardMaxPredicateCost`
  evaluations per candidate, where an aggregate multiplies its element cost by
  its `max`. This stops nested aggregates and wide coalesce from multiplying.
- `retraction.key` is validated without `right`, so a decision that lost its
  join can still be retracted.
- Rule fields outside a rule's kind are errors, so nothing that looks meaningful
  is silently ignored.
- Adding an enum member or a field is a contract change: update the JSON Schema
  in the same change. The schema test fails otherwise.

## Related docs

- `go/internal/correlation/pack/evaluator/README.md` — how a pack runs
- `go/internal/correlation/rules/README.md` — the legacy rule-pack schema
- `docs/internal/design/ecosystem-scaling-architecture.md` — Tier 2 direction
