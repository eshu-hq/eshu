# relationship

Layer 0 relationship evidence models (`EvidenceKind`, `RelationshipType`, `ResolutionSource`, `EvidenceFact`, `Assertion`, `Candidate`, `ResolvedRelationship`, `ResolvedRelationshipID`, `Generation`, `DedupeEvidenceFacts`), repository catalog and payload-anchor helpers (`CatalogEntry`, `RepositoryCatalogEntry`, `RepositoryCatalogPayloadKeys`, `CatalogPayloadAnchors`, `CatalogNonRepoIDPayloadAnchors`, `CatalogReferenceTokenStream`, `CatalogReferenceTokensFromJSON`, `CatalogReferenceKey`, `CatalogRepoIDValues`, `UnconditionalPayloadMarkers`), discovery statistics (`DiscoveryStats`, `ApplicationSetTemplateSourceStats`, `CrossplanePackageResolutionStats`, `FluxCrossRepoURLResolutionStats`, `PackerParseErrorStats`, `TerraformSchemaStats`), and the parameterized `EvidenceDiscoverer` port. `go/internal/relationships` aliases them; storage imports them here.

## Dependencies

Layer 0 only: standard library, `go/internal/graph/edgetype`, and `go/internal/contract/repo/identity`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
