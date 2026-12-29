# reach

Source, import-graph, and call-graph vulnerability reachability classifiers for
Go, JS/TS, Python, and JVM workloads, plus zero-retention parser file folding.

## Ownership

- `go_reachability*.go`, `go_applicability.go`:
  `ClassifyGoVulnerabilityReachability` and `GoVulnerabilityFinding` across
  `go.mod` module requirements, `govulncheck` frames, and advisory symbol sets.
- `js_ts_reachability.go`, `python_reachability.go`, `jvm_reachability.go`,
  `reachability.go`: per-repository import, call, decorator, and SCIP symbol
  indexes applied to supply-chain impact findings.
- `file_payload_typed.go`, `file_reachability_fold.go`: typed JSON projection
  (`DecodeTypedFileEnvelope`) and streaming fold (`FileReachabilityFold`,
  `AppendEvidenceFactIDs`) so large git scopes do not retain raw `file` fact
  payloads in memory.

## Dependencies

Tier 5 subpackage under `go/internal/reducer/supplychain`: depends on `finding`,
`version`, and `advisory`.
