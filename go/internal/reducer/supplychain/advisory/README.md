# advisory

Advisory provenance election, newest-copy tiebreaking, CVSS severity selection,
source retraction rules, OS deciding-record ranking, and anchor tier consensus.

## Ownership

- `newest_copy.go`, `provenance.go`, `provenance_selection.go`: newest-copy
  advisory election,reported/vector-derived/label severity precedence, and
  publish-instant parsing (`ParsePublishInstant`).
- `retraction.go`: per-observation retraction codes (`rejected`, `withdrawn`)
  and whole-finding advisory retraction decisions.
- `os_deciding_record.go`, `os_package_fleet_groups.go`,
  `representative_ranking.go`: OS advisory deciding-record election, fleet
  subject-digest grouping, and ecosystem/vendor representative ranking.
- `cve_group.go`, `anchor_consensus.go`, `anchor_tier.go`: CVE/alias group
  configuration (`SupplyChainAliasGroupConfig`) and repository anchor consensus.

## Dependencies

Tier 4 subpackage under `go/internal/reducer/supplychain`: depends on `finding`,
`suppress`, `version`, and `supplychain/core/cvss`.
