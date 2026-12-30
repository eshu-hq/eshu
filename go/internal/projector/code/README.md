# Code projector domains

## Function-summary projector intent

## Purpose

This package recognizes function-summary evidence for one immutable scope
generation and builds the reducer intent that persists or reconciles durable
`CodeFunctionSummary` graph truth. The scan-marker fallback lets an empty
finding set prune summaries for functions removed by the latest complete scan.

## Ownership

The package owns trigger selection, trigger-time typed decode for best-effort
repo-ID derivation, and the reducer-intent value. It does not admit schema
versions or quarantine malformed facts. Root `internal/projector` owns the fact
lookup, family order, lifecycle, queue writes, retries, and telemetry. The
reducer owns materialization-time decode, quarantine, persistence, and fixpoint
`TAINT_FLOWS_TO` projection.

This remains an in-process package boundary. It depends on Eshu's internal
facts, projector-intent, and reducer contracts, plus the public factschema SDK;
the move does not make it independently extractable.

## Contract

- `BuildFunctionSummaryReducerIntent` prefers the earliest `code_function_summary` finding;
  the earliest `code_dataflow_scanned` marker is the fallback.
- A finding always wins provenance regardless of cross-kind input order.
- `repo_id` comes from the winning fact, then falls back to the marker when
  both facts exist and the summary repo ID cannot be resolved.
- `full_snapshot` is true whenever the marker is present.
- Malformed payloads omit `repo_id`; they do not suppress the intent.
- `SourceSystem` is trimmed `CollectorKind` only.

The package emits no telemetry directly. Root enqueue and reducer execution,
duration, and quarantine signals remain unchanged.

## Verification

From `go/`, run:

```bash
scripts/go-test-run-guard.sh 20 '^Test(FunctionSummary|InterprocEvidence|TaintEvidence)ReducerIntent' -- \
  ./internal/projector/code -count=1
go test ./internal/projector/... -count=1
```

Related documentation:

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)


## Interprocedural-evidence projector intent

## Purpose

This package recognizes cross-function value-flow evidence for one immutable
scope generation and builds the reducer intent that materializes or reconciles
`TAINT_FLOWS_TO` graph truth. The marker fallback lets an empty scan
retract stale edges from an earlier generation.

## Ownership

The package owns trigger selection and the reducer-intent value. Root
`internal/projector` owns the fact lookup, family order, lifecycle, queue
writes, retries, and telemetry. The reducer owns payload decode, quarantine,
edge writes, and ledger-anchored stale-edge retraction.

This remains an in-process package boundary. It depends on Eshu's internal
facts, projector-intent, and reducer contracts; the move does not make it
independently extractable.

## Contract

- `BuildInterprocEvidenceReducerIntent` prefers `code_interproc_evidence`; the
  `code_dataflow_scanned` marker is the fallback.
- A finding always wins provenance regardless of cross-kind input order.
- `code_function_summary` does not trigger this domain.
- The entity key, reasons, fact ID, domain, and single-tier trimmed
  `CollectorKind` source label remain byte-for-byte compatible.
- This package does not decode payloads or check schema versions.

The package emits no telemetry directly. Root enqueue and reducer execution,
duration, and quarantine signals remain unchanged.

## Verification

From `go/`, run the three code-leaf contract packages together and then
`go test ./internal/projector/... -count=1`.

Related documentation:

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)


## Taint-evidence projector intent

## Purpose

This package recognizes value-flow taint evidence for one immutable scope
generation and builds the reducer intent that materializes or reconciles
`CodeTaintEvidence` graph truth. The marker fallback lets an empty
scan retract stale evidence from an earlier generation.

## Ownership

The package owns trigger selection and the reducer-intent value. Root
`internal/projector` owns the fact lookup, family order, lifecycle, queue
writes, retries, and telemetry. The reducer owns payload decode, quarantine,
node and edge writes, and stale-evidence retraction.

This remains an in-process package boundary. It depends on Eshu's internal
facts, projector-intent, and reducer contracts; the move does not make it
independently extractable.

## Contract

- `BuildTaintEvidenceReducerIntent` prefers `code_taint_evidence`; the
  `code_dataflow_scanned` marker is the fallback.
- A finding always wins provenance regardless of cross-kind input order.
- The entity key, reasons, fact ID, domain, and single-tier trimmed
  `CollectorKind` source label remain byte-for-byte compatible.
- This package does not decode payloads or check schema versions.

The package emits no telemetry directly. Root enqueue and reducer execution,
duration, and quarantine signals remain unchanged.

## Verification

From `go/`, run the three code-leaf contract packages together and then
`go test ./internal/projector/... -count=1`.

Related documentation:

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)
