# Correlation Pack Evaluator

## Purpose

`correlation/pack/evaluator` executes a `correlation-pack/v1` pack. Given
facts, it produces decisions (one per candidate, with a state and a reason) and
intents (what core admission should write). It owns no storage and performs no
I/O.

## Where this fits in the pipeline

```mermaid
flowchart TB
  F["[]Fact\nsorted by kind, scope, id"] --> X["extract_key\nrecords, for_each bounded"]
  X --> I["indexes\nfirst_writer_wins or mark_ambiguous"]
  I --> M["match\nmax_matches bound"]
  M --> A["admit\nthree-valued when + confidence"]
  A --> T["tie policy\nabstain, never id order"]
  T --> D["derive + explain\noutputs, retraction key"]
  D --> R["Result\nDecisions, Intents, Stats"]
```

## Ownership boundary

- Owns: `Evaluate`, `Fact`, `Decision`, `Intent`, `Stats`, `Result`, the
  reason codes, and the evaluation semantics below.
- Does not own: the pack contract (`pack`), the candidate state vocabulary
  (`model`), or writing intents to the graph (core admission).

## Semantics

| Stage | Behaviour |
| --- | --- |
| Join | An index bucket with one fact matches. With several, `first_writer_wins` keeps the first by `(ScopeID, ID)` and counts the rest in `Stats.Shadowed`; `mark_ambiguous` returns `ambiguous` up to `max_matches` claimants and `conflict` past it. No bucket is `missing_evidence` (`no_match`). A `for_each` list longer than its bound is `conflict` (`for_each_overflow`); a missing or non-list target is `missing_evidence`. |
| Stale | A candidate that leans on a stale fact is `stale`. |
| Predicate | Three-valued. False is `rejected`, unknown is `missing_evidence`. `exists` is false only when the parent object is readable and lacks the key (or the value is empty after its normalizers); an unreadable path, or a present value a normalizer cannot parse, is unknown, with or without `normalize` and `coalesce`. `coalesce` is true on its first present branch and unknown when none is present and any branch was unknown. |
| Aggregate | `all`, `any`, `none` over a list. Empty, absent, non-list, or longer than `max` is unknown. A proven false beats an unknown element; a proven true beats an unknown element under `any`. |
| Confidence | At or above `min_confidence` admits. In `[provisional_min_confidence, min_confidence)` is `provisional`. Below is `rejected`. |
| Ties | Only candidates that share a `group_by` value compete. With no `group_by` a candidate competes with no one, so one-to-many joins stay intact. `abstain_ambiguous`: a strictly higher confidence wins and the rest are `superseded`; an equal top is `ambiguous`. `abstain_on_conflict`: all are `conflict`. `CompetingWith` and the `competing_with` intent property are capped at `limits.max_matches` (matching index lookup). |
| Truth | Decision truth is the weakest of the core ceiling, the pack ceiling, and the facts' evidence tiers. A fact with no tier counts as the core ceiling. |
| Outputs | Resolved only for admitted decisions. Any unresolved output or retraction key downgrades the decision to `missing_evidence` with no intents. Node IDs, edge endpoints, and required properties use non-empty evaluation, except a proven empty literal (Option D port tokens). `optional_properties` may keep a proven empty string. |
| Core admission mapping | Every decision emits an `admission_decision` intent whose `State` is a `model.CandidateState`. Five states match `decision.AdmissionState` (`admission_decisions_state_check`) 1:1 (`admitted`, `rejected`, `ambiguous`, `stale`, `missing_evidence`). The three pack-only states (`provisional`, `conflict`, `superseded`) are NOT valid raw values for `admission_decisions.state`: the reducer wiring layer must map them explicitly before persisting (`conflict` → `ambiguous`, `superseded` → `stale`, `provisional` → `rejected`, preserving the exact pack state and reason in decision metadata, unless a future migration widens `admission_decisions_state_check`). |

## Exported surface

- `Evaluate(pack.Pack, []Fact) (Result, error)` and `EvaluateForScope(pack.Pack, targetScopeID, []Fact) (Result, error)`, which limits same_scope inputs to one scope and leaves cross_scope inputs reading every scope.
- Types: `Fact`, `Decision`, `Intent`, `IntentKind`, `Stats`, `Result`.
- Reason codes: `ReasonNoMatch`, `ReasonKeyUnresolved`, `ReasonPredicateUnknown`,
  and the rest re-exported in `sdk_alias.go`.
- Errors: `ErrInvalidFact`, `ErrInputLimit`, `ErrIntentLimit`,
  `ErrIntentCollision`.

## Dependencies

Delegates to `github.com/eshu-hq/eshu-sdk/rulepack/evaluator` and wraps
`correlation/pack`.

## Telemetry

None here; the package has no runtime. `Result.Stats` carries `ByState`,
`ByReason`, `Shadowed`, `Clamped`, and counts of facts, records, decisions, and
intents. The caller that wires a pack into a reducer handler must emit them as
metrics, spans, or structured logs, and attach the pack name, version, and
digest. Each `admission_decision` intent already records the state, reason, and
confidence, so a rejected or abstained candidate stays visible.

## Gotchas / invariants

- The evaluator has no fallback. If evidence is absent the result is
  `missing_evidence`, never a guess.
- Two candidates in one `group_by` group that reach the same right fact still
  compete and abstain. Collapse them in the pack if that is not wanted.
- `retraction.key` may use `left`, `key`, and the for_each variable only; the
  validator rejects `right`. A decision with no usable right side therefore
  still carries a key, which is what lets a later run retract an earlier
  admitted write.
- Two decisions that produce the same intent identity with different content
  fail the run with `ErrIntentCollision`. Identical content is deduplicated.
- The intent bound counts admission_decision intents too, and exceeding it
  returns an error with no partial result. Extract rules that feed at least one
  admit rule fail fast with `ErrIntentLimit` during extraction when their
  decision fanout would exceed `limits.max_intents`, and all extract rules
  (including index sources and unconsumed matches) are capped at
  `pack.HardMaxRecords` (100,000 total extracted records per run, failing
  closed with `ErrInputLimit`).

## Related docs

- `go/internal/correlation/pack/README.md` — the pack contract
- `go/internal/correlation/README.md` — summary counters
