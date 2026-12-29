# Supply namespace

`supply` is a path namespace, not a package with behavior. The name
"supplychain" is a glued compound, so it splits into nested directories
rather than staying glued (`docs/internal/naming.md` rule 3).

Its single child, `impact/`, declares the supply-chain impact snapshot
DTOs: the envelope-bearing views the Postgres storage layer produces and
the reducer consumes.
