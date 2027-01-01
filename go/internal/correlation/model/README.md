# Correlation Model

## Purpose

`correlation/model` defines the shared types that every correlation
sub-package imports: `Candidate`, `EvidenceAtom`, `CandidateState`,
`RejectionReason`, and their `Validate` methods. Rules, engine, admission,
and explain all depend on these types to agree on the same identity, state
machine, and confidence contract.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["model.Candidate\n+ []EvidenceAtom"] --> B["rules.RulePack\nschema"]
  A --> C["engine.Evaluate\napply rules"]
  A --> D["admission.Evaluate\nconfidence + structure gate"]
  A --> E["explain.Render\nstable text"]
  B --> C
  C --> D
```

`model` is the dependency foundation. All other correlation packages import
it; it imports only the standard library.

## Ownership boundary

- Owns: `Candidate`, `EvidenceAtom`, `CandidateState`, `RejectionReason`,
  and their `Validate` methods.
- Does not own: rule schemas (`rules`), evaluation flow (`engine`), gating
  logic (`admission`), or rendering (`explain`).

## Exported surface

States:

- `CandidateState` — the eight admission states: `CandidateStateAdmitted`,
  `CandidateStateRejected`, `CandidateStateProvisional`,
  `CandidateStateAmbiguous`, `CandidateStateMissingEvidence`,
  `CandidateStateConflict`, `CandidateStateStale`, `CandidateStateSuperseded`.
  `Validate()` rejects unknown values. The legacy engine produces only
  admitted, rejected, and provisional; the pack evaluator produces all eight.

Rejection reasons:

- `RejectionReason` — `RejectionReasonLowConfidence`,
  `RejectionReasonStructuralMismatch`, `RejectionReasonLostTieBreak`.

Core types:

- `EvidenceAtom` — one normalized evidence record: `ID`, `SourceSystem`,
  `EvidenceType`, `ScopeID`, `Key`, `Value`, `Confidence`. `Validate()`
  requires non-blank `ID`, `SourceSystem`, `EvidenceType`, `ScopeID`, `Key`,
  and `Confidence` a finite number in `[0, 1]`. `Value` has no non-blank constraint.
- `Candidate` — one correlation candidate: `ID`, `Kind`, `CorrelationKey`,
  `Confidence`, `State`, `Evidence`, `RejectionReasons`. `Validate()` requires
  non-blank `ID`, `Kind`, `CorrelationKey`; `Confidence` a finite number in `[0, 1]`; valid
  `State`; all `Evidence` atoms valid.

See `doc.go` for the godoc contract.

## Dependencies

Delegates to `github.com/eshu-hq/eshu-sdk/rulepack/model` (standard library only).

## Telemetry

None. Pure data types.

## Gotchas / invariants

- `Confidence` on both `Candidate` and `EvidenceAtom` must be a finite number in
  `[0, 1]`. `ConfidenceInRange` is the single check: NaN fails every ordered
  comparison, so a bare `< 0 || > 1` test would let it through. `rules` and
  `admission` reuse it for thresholds.
- `CandidateStateProvisional` is the initial state before evaluation. The
  legacy `engine` must not return provisional candidates as final results; if
  one appears in an `engine.Evaluation`, it signals a pipeline bug. The
  `pack/evaluator` returns `provisional` as a legitimate final state for a
  confidence inside the rule's provisional band.
- `RejectionReasons` is a slice; a candidate can accumulate multiple reasons.
  `RejectionReasonLowConfidence` and `RejectionReasonStructuralMismatch` are
  appended by `engine.Evaluate` after consulting `admission.Evaluate`.
  `RejectionReasonLostTieBreak` is appended by the engine's tie-break pass.
- `Validate` trims whitespace when checking required string fields
  (`Candidate.Validate` and `EvidenceAtom.Validate` in
  `github.com/eshu-hq/eshu-sdk/rulepack/model`). A field containing only spaces
  is treated as blank.
- `EvidenceAtom.Value` is the only field with no non-blank constraint. It is
  an optional qualifier and may be empty.

## Related docs

- `go/internal/correlation/README.md` — root package and pipeline overview
- `go/internal/correlation/admission/README.md` — uses `Candidate` and
  `EvidenceAtom` for gate checks
- `go/internal/correlation/engine/README.md` — consumes and mutates
  `CandidateState` and `RejectionReasons`
- ADR: `docs/public/reference/relationship-mapping.md`
