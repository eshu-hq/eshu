# Correlation

## Purpose

`correlation` aggregates the rule, engine, admission, and model
sub-packages and exposes lightweight reporting helpers (`Summary`,
`BuildSummary`) that fold one engine.Evaluation into operator-facing
counters. The root package does not perform evaluation or admission;
it depends on `correlation/engine` and `correlation/model` only to
derive deterministic summary counters and observability attributes from an
already-completed evaluation.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["raw evidence\n(facts / relationships)"] --> B["model.Candidate\nslice"]
  B --> C["engine.Evaluate\napply rules.RulePack"]
  C --> D["admission.Evaluate\nconfidence + structure gate"]
  D --> C
  C --> E["engine.Evaluation\nordered results"]
  E --> F["correlation.BuildSummary\noperator counters"]
  E --> H["reducer materialization\nprojection input"]
```

The evaluation entry point is engine.Evaluate. This root package sits at the
reporting layer, not the orchestration layer.

## Ownership boundary

- Owns: `Summary` shape, `BuildSummary` reduction logic, and the observability
  attribute shape derived from those counters.
- Does not own: rule-pack contents (rules), evaluation logic (engine),
  admission gating (admission), or candidate types (model).
- Does not write to the graph or queue. Callers in `go/internal/reducer`
  consume engine.Evaluation directly to feed projection input loaders.

## Exported surface

- `Summary` — counters for evaluated rules and one counter per admission state
  (`AdmittedCandidates`, `RejectedCandidates`, `ProvisionalCandidates`,
  `AmbiguousCandidates`, `MissingEvidenceCandidates`, `ConflictCandidates`,
  `StaleCandidates`, `SupersededCandidates`), plus the rejection-reason counters
  `ConflictCount`, `LowConfidenceCount`, and `StructuralMismatchCount`.
  `Summary.TotalCandidates` sums the state counters.
- `BuildSummary(evaluation engine.Evaluation) Summary` — reduces one
  evaluation pass into the counters above. `ConflictCount` increments for
  each rejection reason `lost_tie_break`; `LowConfidenceCount` for each
  `low_confidence`; `StructuralMismatchCount` for each `structural_mismatch`. `EvaluatedRules` is
  `len(evaluation.OrderedRuleNames)`, not the raw pack rule count.

See `doc.go` for the godoc contract.

## Dependencies

- `correlation/engine` — engine.Evaluation and engine.Result shapes.
- `correlation/model` — candidate state and rejection reason constants.

## Telemetry

None. `BuildSummary` returns plain Go data. Callers attach telemetry (e.g.,
reducer status surfaces, structured logs) around the summary they receive.

## Gotchas / invariants

- `Summary.EvaluatedRules` is derived from `engine.Evaluation.OrderedRuleNames`
  (`observability.go:20`), which reflects the sort-by-priority-then-name rule
  order, not the count of rules in the source rule pack.
- A single candidate can carry both rejection reasons `low_confidence` and
  `lost_tie_break`. `BuildSummary` walks all rejection reasons on every result,
  so one candidate can increment both `LowConfidenceCount` and `ConflictCount`.
- Every candidate state has a counter, so nothing is dropped:
  `TotalCandidates` equals the number of results. The legacy engine never
  returns `provisional` as a final state; if one reaches `BuildSummary` it is
  counted in `ProvisionalCandidates` and shows up as a pipeline bug rather than
  vanishing.
- `BuildSummary` is a pure reduction over an already-completed evaluation.
  It does not validate the evaluation or re-order results.

## Related docs

- `go/internal/correlation/model/README.md` — shared types
- `go/internal/correlation/rules/README.md` — rule-pack schema and first-party packs
- `go/internal/correlation/engine/README.md` — evaluation entry point
- `go/internal/correlation/admission/README.md` — confidence and structural gate
- ADR: `docs/public/reference/relationship-mapping.md`
