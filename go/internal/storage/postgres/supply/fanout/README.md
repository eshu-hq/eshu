# internal/storage/postgres/supply/fanout

Supply-chain impact fan-out write side: holder reopen/enqueue, supports
upserts, asset-dirty trigger claims, and first-seen claims. The
stuck-partial status read lives in `status/store`.

Reducer supply-chain handlers call `SupplyChainImpactFanOutStore` through
the fan-out port. Holder evidence reads (package, repository, SBOM
product, manifest generation) delegate to the evidence leaf; see
`evidence_delegates.go`. This package does not import the postgres root
package or any upward layer.

## Exported Surface

- `SupplyChainImpactFanOutStore` — the fan-out store: holder reopen,
  queued-holder reads, scope in-flight reads, and the mass/key-range
  holder reads, all bounded by the holder-read statement timeout.
- `SupplyChainImpactBeginner` / `TxView` — the supports writer
  transaction surface: support upserts (fact-id and row forms), retracted
  support deletion, stored-key telemetry holds, and commit-time counting.
  `ViewSupplyChainImpactTx` builds a view over shared pending state for
  the root winners transaction adapters.
- `SupplyChainImpactAssetDirtyTriggerStore` /
  `SupplyChainImpactAssetDirtyTriggerConsumer` — asset-dirty trigger
  claiming and holder reopen after commit.
- `SortedScopes`, `HolderMemberTokens`, `ApplyHolderMassProbeSettings` —
  holder-read helpers shared with the root package.

## Invariants

- Holder reads run in one short read-only transaction with the statement
  timeout scoped to it; a timeout fails the pass with the typed fan-out
  read timeout instead of proceeding without its holders.
- Reopen writes hold at most one row lock in `work_item_id` order and
  classify the locked row's state, so a surviving concurrent commit is
  never lost.
- Supports writes are counted only when their transaction commits; a
  failed commit clears the held counts.

## Verification

```bash
go -C go test -race -count=1 ./internal/storage/postgres/supply/fanout
```
