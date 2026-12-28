# Canonical Terraform State

## Purpose

This package builds Terraform state graph rows and statement-free write parts,
including broadened `MATCHES_STATE` resolution (`exact_address`,
`resolved_module_address`, `external_module_resource`, and
`external_module_declaration`, failing closed when candidate count != 1),
`TRACKS_STATE` (`(:TerraformBackend)-[:TRACKS_STATE]->(:TerraformStateResource)`)
projection and scoped retraction, and Terraform resource attribute promotion.

## Ownership boundary

The leaf owns query templates, row shaping, resolver contracts, and ordering of
Terraform state parts. The parent `cypher` package owns executable `Statement`
wrapping, the writer API, and canonical phase dispatch.

## Exported surface

- `BuildTerraformStateStatements` — build the ordered parts for one materialization
- `Part` — statement-free Cypher plus parameters and execution flags
- `TerraformStateOwnershipResolver`, `TerraformStateBackendOwnershipResolver`,
  `TerraformStateConfigMatchResolver`, and
  `TerraformStateExternalModuleMatchResolver` — resolver ports (`ResolveTerraformStateOwnership`
  resolves `(BackendKind, ScopeLocatorHash)` with fallback to `LocatorHash` and populates
  `OwningBackendUID` when the resolver implements `TerraformStateBackendOwnershipResolver`;
  `ResolveTerraformStateConfigMatchAmbiguity` additionally resolves external-module state
  resources by resolving the owning repo's `:TerraformModule` declarations first (indexed
  by `tf_module_repo_name` and failing closed on absent, local, or ambiguous/mixed
  declarations), deduplicating `(owning_repo_id, backend_uid, module_name)` and `(owning_repo_id, address)` (the declaration lookup also returns the owning `TerraformBackend` path so the outermost module name resolves only against declarations in that backend's stack directory, while inner names stay repo-wide)
  Bolt lookups, and matching `USES_MODULE` cross-repo `:TerraformResource` candidates only
  when target repository identity and any `//subdir` match the resolved git or cross-repo-local
  declaration; otherwise linking opaque external modules to the owning `:TerraformModule`
  declaration when the resolver implements `TerraformStateExternalModuleMatchResolver`).
- `ResolveTerraformStateMatchTarget` — normalizes state resource addresses via
  `tfconfigstate.ResourceAddressKey` and classifies `resolution_method` as
  `exact_address` or `resolved_module_address`.
- `TerraformStateTracksStateEdgeParts` / `TerraformStateTracksStateEdgePartsWithSummary` /
  `TerraformStateTracksStateEdgeRetractParts` — emit and delta-retract `TRACKS_STATE`
  edges anchored by `TerraformBackend.uid` and `TerraformStateResource.uid`, and classify
  skipped rows into bounded low-cardinality reasons (`ClassifyTracksStateRowSkip`,
  `SummarizeTerraformStateTracksStateSkips`, `TracksStateSkipSummary`).

See `doc.go` for the package contract.

## Dependencies

- `internal/correlation/drift/tfconfigstate` — shared `ResourceAddressKey` address normalizer
- `internal/projector/canonical` — materialization and resolver data contracts
- `internal/storage/cypher/infra/search` — backend-neutral search-key query clause

## Telemetry

This leaf defines the closed `TRACKS_STATE` skip-reason vocabulary and pure
batch summary (`TracksStateSkipSummary`); the parent `CanonicalNodeWriter`
emits `eshu_dp_canonical_terraform_tracks_state_skipped_total{reason}` and one
bounded batch summary log (`terraform state TRACKS_STATE edges skipped`) when
any row is skipped, alongside its existing phase instrumentation.

## Gotchas / invariants

- Preserve the order of migration, attribute removal, stale-content removal,
  upsert, resource retract, module/output upserts, then relationship retract
  before relationship upsert.
- `MATCHES_STATE` and `TRACKS_STATE` relationship retractions set `Drain` so the root
  executor can run them as standalone autocommit statements.
- Config-match candidate counts != 1 (both ambiguous > 1 and absent 0/malformed) fail closed.
- Transient ownership failures preserve existing `MATCHES_STATE` and `TRACKS_STATE` edges;
  supersession and authoritative ownership loss retract stale edges on delta cycles.

## Related docs

- `docs/internal/gates/cypher-performance.md`
- `go/internal/storage/cypher/README.md`
