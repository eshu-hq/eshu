# writer

Transactional replace-set persistence (`PostgresSupplyChainImpactWriter`),
fencing-token admission, changed-CVE/advisory-group diffing, first-seen
stamping, and publish latency budget evaluation.

## Ownership

- `writer.go`, `retract.go`, `supports.go`, `statement_timings.go`,
  `impact_write_contract.go`: advisory-locked replace-set transaction, fencing
  CAS admission, batched fact/support upserts, tombstone retraction, and
  per-statement duration histograms.
- `changed.go`, `dirty_capture.go`, `fanout_identity_gate.go`,
  `rekey_signals.go`, `affected_product_diff.go`, `suppression_diff.go`,
  `suppression_walk.go`: content/identity digest comparison, winners dirty-key
  staging, advisory-group re-key outcome classification, and own-scope
  product/suppression diffs.
- `first_seen.go`, `publish_latency_budget.go`, `go_evidence_lock.go`,
  `protected_publication.go`: monotonic `first_seen` claim stamping, publish
  latency cohort verdicts, Go-evidence generation lock verification, and
  protected scan publication set marshaling.

## Dependencies

Tier 7 subpackage under `go/internal/reducer/supplychain`: depends on `finding`,
`suppress`, `version`, `advisory`, and `evaluate`.
