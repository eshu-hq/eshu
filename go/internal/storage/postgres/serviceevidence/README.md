# storage/postgres/serviceevidence

`serviceevidence` owns the Postgres evidence loaders, catalog resolver,
lineage transaction adapter, workload precondition/projection reads, and ECS
binding declaration census supporting service-catalog, incident-routing, and
workload materialization.

## Ownership boundary

- `service_catalog_id_resolver.go` (`ServiceCatalogIDResolver`,
  `NewServiceCatalogIDResolver`, `ErrAmbiguousCatalogService`) resolves a
  workload id to its single active catalog service id and fails closed on
  ambiguity.
- `service_documentation_evidence.go` (`ServiceDocumentationEvidenceLoader`,
  `NewServiceDocumentationEvidenceLoader`) loads active documentation facts
  referencing each requested catalog service using durable external identity.
- `service_incident_evidence_loader.go` (`ServiceIncidentEvidenceLoader`,
  `NewServiceIncidentEvidenceLoader`, `ServiceIncidentEvidenceQuery`) loads
  active PagerDuty routing evidence through durable correlations with a
  fail-closed repository uniqueness gate, in unbounded (reducer) and bounded
  (report) variants.
- `service_materialization_beginner.go` (`ServiceMaterializationBeginner`) and
  `service_materialization_schema.go` adapt `db.Beginner` for atomic
  per-service ownership lineage transactions.
- `service_vulnerability_advisory_loader.go`
  (`ServiceVulnerabilityAdvisoryLoader`,
  `NewServiceVulnerabilityAdvisoryLoader`, `SupplyChainAdvisoriesForReposArms`,
  `SupplyChainAdvisoryRecord`) streams supply-chain impact supports per
  repository under the shared call-budget tracker.
- `incident_routing_evidence_loader.go` (`IncidentRoutingEvidenceLoader`,
  `NewIncidentRoutingEvidenceLoader`, `SeedFactLister`) loads raw incident and
  routing envelopes via `SeedFactLister` plus bounded `PagerDutyDeclaration`
  rows from `content_entities`.
- `workload_candidate_precondition.go` (`WorkloadCandidateStore`,
  `NewWorkloadCandidateStore`, `HydrateScopeWorkloadCandidateFactsByIDsQuery`,
  `HydrateScopeOverlayEnvironmentFileFactsByIDsQuery`) serves the value-aware
  candidate precondition probe and SQL-projected scope-local candidate and
  overlay-environment file reads.
- `ecs_binding_declaration_census.go` (`ECSBindingDeclarationCensusStore`,
  `NewECSBindingDeclarationCensusStore`) reads the filtered active-generation
  ECS service declaration closure under a fail-closed ceiling.

## Dependencies

Depends only on `db`, `array`, `backfill`, `internal/pgshared`,
`supply/fanout`, `facts`, `facts/incident`, `contract/fact/load`,
`contract/incident`, `contract/reducer`, `contract/service/catalog`, and
`telemetry`. Never imports the parent `storage/postgres` package.

## Telemetry

`ServiceVulnerabilityAdvisoryLoader` records per-call drain samples and read
outcomes via `supply/fanout.RecordSupplyChainImpactSupportsDrain` and
`telemetry.Instruments.RecordSupplyChainImpactSupportsRead`. The remaining
stores emit no standalone metrics or spans; caller wiring wraps the database
handle with `InstrumentedDB` and records reducer-level telemetry.
