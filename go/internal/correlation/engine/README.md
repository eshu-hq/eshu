# Correlation Engine

## Purpose

`correlation/engine` applies a validated `correlation-pack/v1` pack
(`pack.Pack`) to a candidate slice through `correlation/pack/evaluator` and
emits deterministic, ordered admission results. Equal top-confidence competing
candidates abstain as `CandidateStateAmbiguous` with zero derive writes; a
strictly higher candidate confidence wins and supersedes lower-confidence
peers. Results are returned in stable `(CorrelationKey, State, ID)` order.

## Where this fits in the pipeline

```mermaid
flowchart TB
  A["engine.Evaluate\n(pack, candidates)"] --> B["pack.Normalized + Validate"]
  B --> C["group by CorrelationKey\npack/evaluator.Evaluate"]
  C --> D["resolveTiedGroups\n(strict confidence wins;\nequal ties abstain ambiguous)"]
  D --> F["sortEvaluationResults\n(CorrelationKey, State, ID)"]
  F --> G["engine.Evaluation\n(OrderedRuleNames, Results)"]
```

## Ownership boundary

- Owns: candidate-to-evaluator-fact projection, `CorrelationKey` batching,
  per-candidate confidence tie resolution over `pack/evaluator`, and result
  sort order.
- Delegates confidence and structural admission checks to
  `correlation/admission` and rule execution to `correlation/pack/evaluator`.
- Does not own: pack definitions (`correlation/rules`, `correlation/pack`),
  explain rendering, or graph writes.

## Internal flow

`Evaluate` normalizes and validates the `pack.Pack`, extracts the admission
confidence threshold and structural `admission.EvidenceRequirement` selectors
from the pack's `admit` rule, converts candidates to evaluator facts grouped by
`CorrelationKey`, runs `correlation/pack/evaluator.Evaluate` with full
`extract_key`, `match`, `admit`, `derive`, and `explain` semantics, and
projects decisions and intents back onto `engine.Result` (`RulePack`,
`MatchCounts`, `Explanation`, `CompetingWith`, `Intents`). Competing admitted
candidates with equal top confidence abstain as `CandidateStateAmbiguous`
(`tie_policy: abstain_ambiguous`); a strictly higher-confidence candidate wins
and marks lower-confidence peers `CandidateStateSuperseded`.

Results are sorted by `(CorrelationKey ascending, admitted before
non-admitted, ID ascending)` with `slices.SortFunc`.

## Exported surface

- `Result` — one candidate's evaluated state, `RulePack` name, `MatchCounts`
  map keyed by match rule name, `Explanation` fields from `explain` rules,
  `CompetingWith` peer IDs on ambiguous/superseded decisions, and `Intents`
  emitted by `derive` rules.
- `Evaluation` — `OrderedRuleNames` (canonical normalized rule order) and
  `Results` (post-sort).
- `Evaluate(p pack.Pack, candidates []model.Candidate) (Evaluation, error)` —
  the evaluation entry point. Returns an error if pack validation fails or if
  any candidate fails validation. Partial evaluations are not returned.

See `doc.go` for the godoc contract.

## Dependencies

- `correlation/admission` — confidence threshold and structural evidence gate.
- `correlation/model` — candidate, evidence atom, candidate state, rejection
  reason.
- `correlation/pack` and `correlation/pack/evaluator` — declarative
  `correlation-pack/v1` execution.
- Standard library: `cmp`, `fmt`, `maps`, `slices`, `strings`.

## Telemetry

None. `Evaluate` is a pure function. Callers attach telemetry (spans,
counters, structured logs) around it.

## Gotchas / invariants

- **DETERMINISM: rule order** — `OrderedRuleNames` reflects the canonical
  normalized rule order from `pack.Pack.Normalized()`.
- **DETERMINISM: result sort** — final results are sorted by
  `(CorrelationKey, State, ID)` in `sortEvaluationResults`. Within a
  `CorrelationKey`, admitted candidates sort before non-admitted; ties within
  a state sort by `ID` ascending.
- **DETERMINISM: tie handling** — in `resolveTiedGroups`, equal-confidence
  competing candidates abstain as `CandidateStateAmbiguous` with zero derive
  writes (never breaking ties by lexicographic ID); a strictly higher
  candidate confidence wins, re-evaluates through `pack/evaluator` so its
  `Intents` carry both the admitted `admission_decision` and the pack's
  `derive` output(s), and marks lower-confidence peers
  `CandidateStateSuperseded` with `lost_tie_break`.
- **No partial results** — `Evaluate` returns `(Evaluation{}, err)` on the
  first validation or evaluation error. There are no partial result returns on
  error.
- **MatchCounts only for RuleKindMatch** — non-match rule kinds do not add
  entries to `MatchCounts`.
- **Rejection reason order** — `low_confidence` is appended before
  `structural_mismatch` because the confidence check runs first in
  `buildResult`. Tests rely on this order.
- **Evidence slice is not re-sorted** — the engine does not reorder
  `candidate.Evidence`; callers that render evidence sort independently.

## Related docs

- `go/internal/correlation/admission/README.md` — confidence and structural gate
- `go/internal/correlation/rules/README.md` — embedded first-party packs
- `go/internal/correlation/model/README.md` — shared types
- ADR: `docs/public/reference/relationship-mapping.md`
