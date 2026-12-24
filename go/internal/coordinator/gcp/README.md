# GCP Scope Vocabulary

## Purpose

`internal/coordinator/gcp` defines the host-owned GCP scope vocabulary used
to plan and claim Cloud Asset Inventory (CAI) work: the parent scope kinds a
claim can shard by, stable scope-id derivation, and the bounded asset-family
and location normalizers that keep telemetry labels and scope identity free
of raw provider values.

The package is host-owned scheduling state (coordinator area, Refs #13256):
the GCP freshness trigger contract (`gcp/freshness`), the GCP planner,
freshness storage, and webhook intake import it, and it resolves to no
collector or satellite code, so the coordinator keeps scheduling GCP work
after the in-tree collector tree is deleted. The satellite collector meets
the host through the versioned intake contract and the factschema schemas,
never through a Go import.

## Exported Surface

- `ParentScopeKind` with `ParentScopeOrganization`, `ParentScopeFolder`, and
  `ParentScopeProject` - the bounded CAI parent scope kinds, with `Valid`.
- `DeriveScopeID` - the stable scope id in the form
  `gcp:<parent_kind>:<parent_id>:<asset_family>:<content_family>:<location_bucket>`.
- `AssetTypeFamily` - the bounded service family for a CAI asset type.
- `LocationBucket` - the normalized location bucket (`global` when blank).
- `ProjectIDFromFullName` - the project id segment of a CAI full resource
  name.
- `CollectorKind` - the durable `gcp` collector-kind value.

## Invariants

- Scope kinds are a closed enum; an unrecognized kind never enters a scope
  id or a telemetry label.
- Normalizers never fail: malformed asset types map to `unknown` and blank
  locations map to `global`, so planning keeps a bounded label set.
- Values here are wire-stable. Renaming one changes stored scope identity
  and must be treated as a contract change.
