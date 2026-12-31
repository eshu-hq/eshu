# Correlation Engine

## Purpose

`correlation/engine` applies a validated rule pack to a candidate slice and
emits deterministic, ordered admission results. It sorts rules by
`(Priority ascending, Name ascending)`, delegates confidence and structural
gating to `correlation/admission`, performs tie-breaking among admitted
candidates that share a correlation key by confidence then ID, and returns
results in a stable `(CorrelationKey, State, ID)` order.

## Where this fits in the pipeline

```mermaid
flowchart TB
  A["engine.Evaluate\n(pack, candidates)"] --> B["RulePack.Validate"]
  B --> C["sort rules by\n(Priority asc, Name asc)"]
  C --> D["for each candidate:\nadmission.Evaluate"]
  D --> E["append rejection reasons\n(low_confidence, structural_mismatch)"]
  E --> F["admitWinners\ntie-break by\n(Confidence desc, ID asc)"]
  F --> G["sort results by\n(CorrelationKey, State, ID)"]
  G --> H["engine.Evaluation\n(OrderedRuleNames, Results)"]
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
rejected, ID ascending)` with `slices.SortFunc`.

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

- **DETERMINISM: rule sort** — rules are sorted by `(Priority ascending, Name
  ascending)` before evaluation (`engine.go:31`). Two rules with the same
  priority sort by name. `OrderedRuleNames` in the returned `Evaluation`
  reflects this ordering.
- **DETERMINISM: result sort** — final results are sorted by
  `(CorrelationKey, State, ID)` (`engine.go:71`). Within a `CorrelationKey`,
  admitted candidates sort before rejected; ties within a state sort by
  `ID` ascending.
- **DETERMINISM: tie-break** — `admitWinners` (`engine.go:92`) uses
  `compareCandidates` (`engine.go:115`): higher `Confidence` wins; equal
  `Confidence` breaks by lower lexicographic `ID`. The loser receives
  rejection reason `lost_tie_break`.
- **No partial results** — `Evaluate` returns `(Evaluation{}, err)` on the
  first validation error. There are no partial result returns on error.
- **MatchCounts only for RuleKindMatch** — non-match rule kinds do not add
  entries to `MatchCounts`. A key absent from the map means either the rule
  is not a match rule, or the pack has no match rule by that name.
- **Rejection reason order** — `low_confidence` is appended before
  `structural_mismatch` because the confidence check runs first
  (`engine.go:57-62`). Tests rely on this order.
- **Evidence slice is not re-sorted** — the engine does not reorder
  `candidate.Evidence`; callers that render evidence sort independently.

## Related docs

- `go/internal/correlation/admission/README.md` — confidence and structural gate
- `go/internal/correlation/rules/README.md` — rule-pack schema and first-party packs
- `go/internal/correlation/model/README.md` — shared types
- ADR: `docs/public/reference/relationship-mapping.md`
