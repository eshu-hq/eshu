# go/internal/contract/service/catalog

Dependency-neutral service catalog contracts shared between
`go/internal/storage/postgres` and `go/internal/reducer/servicecatalog`.

## Exports

- `ServiceCatalogCorrelationResolutionNotReadyFailureClass`,
  `RuntimeNotReadyFailureClass` — non-counting readiness retry classes.
- `ServiceMaterializationRow`, `ServiceMaterializationTx` — narrow lineage
  transaction surfaces.
- `ServiceDocumentationRecord`, `ServiceIncidentRecord`,
  `ServiceVulnerabilityRecord` — service-scoped evidence records.
