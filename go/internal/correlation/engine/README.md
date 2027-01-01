# Correlation Engine

## Purpose

`correlation/engine` applies a validated rule pack to a candidate slice and
emits deterministic, ordered admission results. For shipped declarative
`correlation-pack/v1` packs, it executes through `correlation/pack/evaluator`
with `abstain_ambiguous` tie handling (equal top-confidence ties abstain as
`ambiguous` with zero derive writes; strictly higher candidate confidence wins
and supersedes lower-confidence peers). For legacy inline test packs without a
declarative document, it sorts rules by `(Priority ascending, Name ascending)`,
delegates confidence and structural gating to `correlation/admission`, and
tie-breaks by confidence then ID. In both modes, results are returned in a
stable `(CorrelationKey, State, ID)` order.

## Where this fits in the pipeline

```mermaid
flowchart TB
  A["engine.Evaluate\n(pack, candidates)"] --> B["RulePack.Validate"]
  B -->|Declarative pack| C["group by CorrelationKey\npack/evaluator.Evaluate"]
  C --> D["resolveDeclarativeTiedGroups\n(strict confidence wins;\nequal ties abstain ambiguous)"]
  B -->|Legacy inline pack| E["sort rules by\n(Priority asc, Name asc)\nadmission.Evaluate + admitWinners"]
  D --> F["sortEvaluationResults\n(CorrelationKey, State, ID)"]
  E --> F
  F --> G["engine.Evaluation\n(OrderedRuleNames, Results)"]
```

## Ownership boundary

- Owns: rule ordering, per-candidate evaluation loop, tie-breaking among
  admitted candidates that share a `CorrelationKey`, and result sort order.
- Delegates confidence and structural checks to `correlation/admission`.
- Does not own: rule definitions, explain rendering, or graph writes.

## Internal flow

`Evaluate` validates the pack. When `rulePack.Declarative` is populated (every
shipped first-party pack loaded from `correlation/rules/packs/*.yaml`),
`Evaluate` converts candidates to evaluator facts grouped by `CorrelationKey`,
runs `correlation/pack/evaluator.Evaluate` with full `extract_key`, `match`,
`admit`, `derive`, and `explain` semantics, and projects decisions and intents
back onto `engine.Result` (`RulePack`, `MatchCounts`, `Explanation`,
`CompetingWith`, `Intents`). Competing admitted candidates with equal top
confidence abstain as `CandidateStateAmbiguous` (`tie_policy:
abstain_ambiguous`); a strictly higher-confidence candidate wins and marks
lower-confidence peers `CandidateStateSuperseded`.

For inline unit-test `rules.RulePack` values without `Declarative`, `Evaluate`
runs the legacy `admission.Evaluate` + `admitWinners` path.

Results are then sorted by `(CorrelationKey ascending, admitted before
non-admitted, ID ascending)` with `slices.SortFunc`.

## Exported surface

- `Result` — one candidate's evaluated state, `RulePack` name, `MatchCounts`
  map keyed by match rule name, `Explanation` fields from `explain` rules,
  `CompetingWith` peer IDs on ambiguous/superseded decisions, and `Intents`
  emitted by `derive` rules.
- `Evaluation` — `OrderedRuleNames` (post-sort / pipeline order) and `Results`
  (post-sort).
- `Evaluate(rulePack rules.RulePack, candidates []model.Candidate) (Evaluation, error)` —
  the evaluation entry point. Returns an error if pack validation fails or
  if any candidate fails validation. Partial evaluations are not returned.

See `doc.go` for the godoc contract.

## Dependencies

- `correlation/admission` — confidence threshold and structural evidence gate.
- `correlation/model` — candidate, evidence atom, candidate state, rejection
  reason.
- `correlation/pack` and `correlation/pack/evaluator` — declarative
  `correlation-pack/v1` execution.
- `correlation/rules` — rule pack, rule, rule kind.
- Standard library: `cmp`, `fmt`, `maps`, `slices`, `strings`.

## Telemetry

None. `Evaluate` is a pure function. Callers attach telemetry (spans,
counters, structured logs) around it.

## Gotchas / invariants

- **DETERMINISM: rule sort** — declarative packs use the canonical normalized
  rule order from `pack.Pack.Normalized()` (`evaluateDeclarative`,
  `engine.go:104`). Legacy inline test packs sort rules by `(Priority
  ascending, Name ascending)` before evaluation (`engine.go:49-55`).
  `OrderedRuleNames` in the returned `Evaluation` reflects this ordering.
- **DETERMINISM: result sort** — final results are sorted by
  `(CorrelationKey, State, ID)` in `sortEvaluationResults` (`engine.go:521`,
  invoked at `engine.go:91` and `engine.go:164`). Within a `CorrelationKey`,
  admitted candidates sort before non-admitted; ties within a state sort by
  `ID` ascending.
- **DETERMINISM: tie handling (declarative vs legacy)** — under declarative
  packs (`resolveDeclarativeTiedGroups`, `engine.go:270`), equal-confidence
  competing candidates abstain as `CandidateStateAmbiguous` with zero derive
  writes (never breaking ties by lexicographic ID); a strictly higher
  candidate confidence wins, re-evaluates through `pack/evaluator` so its
  `Intents` carry both the admitted `admission_decision` and the pack's
  `derive` output(s), and marks lower-confidence peers
  `CandidateStateSuperseded` with `lost_tie_break`. Only legacy inline test
  packs without `Declarative` run `admitWinners` (`engine.go:538`) and
  `compareCandidates` (`engine.go:561`), which break equal-confidence ties by
  lower lexicographic `ID`.
- **No partial results** — `Evaluate` returns `(Evaluation{}, err)` on the
  first validation or evaluation error. There are no partial result returns on
  error.
- **MatchCounts only for RuleKindMatch** — non-match rule kinds do not add
  entries to `MatchCounts`. A key absent from the map means either the rule
  is not a match rule, or the pack has no match rule by that name.
- **Rejection reason order** — `low_confidence` is appended before
  `structural_mismatch` because the confidence check runs first
  (`engine.go:76-81` for legacy packs, `engine.go:239-244` in
  `buildDeclarativeResult`). Tests rely on this order.
- **Evidence slice is not re-sorted** — the engine does not reorder
  `candidate.Evidence`; callers that render evidence sort independently.

## Related docs

- `go/internal/correlation/admission/README.md` — confidence and structural gate
- `go/internal/correlation/rules/README.md` — rule-pack schema and first-party packs
- `go/internal/correlation/model/README.md` — shared types
- ADR: `docs/public/reference/relationship-mapping.md`
