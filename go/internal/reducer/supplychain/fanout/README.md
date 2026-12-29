# fanout

Cross-scope holder discovery, adaptive key-range splitting, pending-holder
prefiltering, one-hop origin stamping, disjoint replay-flag clearing, and
`manifest_dependency` trigger execution.

## Ownership

- `fanout.go`, `state_write.go`, `collect.go`, `origin.go`, `stamp.go`:
  `FanoutRunner`, `SupplyChainImpactFanOut` port, `FanOutOrigin` stamp encoding
  (`FanOutStampJSON`, `CapFanOutStampCVEIDs`), continuation debt predicates
  (`IntentCarriesFanOutDebt`, `ScopedPassCVEIDs`), and disjoint replay-flag
  clearing.
- `split.go`, `key_range.go`, `prefilter.go`, `inflight_claims.go`,
  `inflight_narrow.go`: 17-bucket key-range definitions (`HolderKeyRanges`),
  adaptive hot-singleton coalescing, queued-holder prefiltering, and load-end
  in-flight claim narrowing.
- `manifest_trigger.go`, `manifest_change.go`, `dead_letter.go`, `signals.go`:
  `manifest_dependency` generation diffing/reopen flow, dead-letter visibility,
  and per-site fan-out latency histograms.

## Dependencies

Tier 9 subpackage under `go/internal/reducer/supplychain`: depends on `finding`,
`version`, `writer`, and `evidence`; orchestrated by `supplychain/core`.
