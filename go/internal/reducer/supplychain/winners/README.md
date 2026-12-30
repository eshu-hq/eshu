# winners

Materialized supply-chain impact winners read-model maintenance, partition lease
coordination, and enrichment latency/carry budget classifiers.

## Ownership

`SupplyChainImpactWinnersMaintainer` drives both full and keyed resweeps of the
Postgres winners projection (`supply_chain_impact_winners`). Dirty keys captured
in writer transactions, generation pointer activations, and scanner publications
feed `SupplyChainImpactKeyedWinnersMaintainer` ticks under bounded partition
leases (`lease.go`). The package also owns the pure enrichment carry and
enrichment latency budget evaluators (`enrichment_carry.go`,
`enrichment_latency_budget.go`).

## Dependencies

Leaf subpackage of `go/internal/reducer/supplychain` (Tier 0): imports shared
`facts`, `telemetry`, `clock`, `reducer/facts/payload`, and `supplychain/core/cvss`
without depending on sibling `supplychain` evaluation or writer subpackages.
