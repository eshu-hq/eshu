# supply

Path namespace for the facts package's `chain` family (issue,
`docs/internal/naming.md` rule 3: a glued compound name splits into nested
directories rather than staying glued). This directory owns no runtime
behavior beyond naming the boundary.

| Child | Package | Owns |
| --- | --- | --- |
| `chain/` | `chain` | The supply-chain fact families: OCI registry, package registry, SBOM/attestation, vulnerability intelligence, and vulnerability suppression. See `chain/README.md` for the boundary. |

The envelope-bearing impact snapshot DTOs the Postgres storage layer
produces and the supply-chain reducer consumes live in the facts root
(`../impact_snapshot.go`, `../impact_snapshot_fold.go`): declarations only, so
storage constructs them without importing an upper package and the reducer
names them without a storage import.

`supplychain` is a named already-fixed violation in
`go/tools/internal/devcmd/naming-glue-gate/prompt.go`; `supply/chain` is its destuttered form,
matching `go/internal/query/supply/chain`. The facts root's
`compat_supply_chain.go` keeps every pre-move exported spelling for callers
that still reach these names as `facts.X`.
