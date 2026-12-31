// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package serviceevidence owns Postgres storage loaders, resolvers, transaction
// adapters, and declaration/precondition stores for service-catalog,
// incident-routing, and workload-evidence materialization. It is a clean leaf of
// storage/postgres: it depends only on db, array, backfill, pgshared,
// supply/fanout, facts, contracts, and telemetry, and never imports the parent
// postgres package.
//
// [ServiceCatalogIDResolver] resolves a workload id to its durable Eshu catalog
// service id through active, exact/derived, non-provenance
// reducer_service_catalog_correlation facts, failing closed with
// [ErrAmbiguousCatalogService] when more than one active catalog service matches.
//
// [ServiceDocumentationEvidenceLoader] loads active, non-tombstoned
// documentation evidence referencing each catalog service without projecting
// generation-bearing fact_id or generation_id columns.
//
// [ServiceIncidentEvidenceLoader] loads active PagerDuty incident-routing
// evidence scoped to catalog service ids through [ServiceIncidentEvidenceQuery]
// (and its bounded report variant) with a fail-closed repository uniqueness gate.
//
// [ServiceMaterializationBeginner] adapts a [db.Beginner] into the reducer's
// service-materialization transaction surface for atomic lineage commits.
//
// [ServiceVulnerabilityAdvisoryLoader] streams per-repository supply-chain
// advisory findings from supply_chain_impact_finding_supports through
// [SupplyChainAdvisoriesForReposArms] under a shared per-call active-row budget.
//
// [IncidentRoutingEvidenceLoader] loads raw incident-context and routing fact
// envelopes through [SeedFactLister] plus bounded PagerDutyDeclaration rows
// from content_entities.
//
// [WorkloadCandidateStore] serves the workload candidate precondition probe
// (ScopeMayHoldWorkloadCandidates) and SQL-projected scope-local candidate and
// overlay-environment file fact reads (ListScopeWorkloadCandidateFacts,
// ListScopeOverlayEnvironmentFileFacts) with single-detoast lateral projection
// and O(N) tail-keys PK hydration.
//
// [ECSBindingDeclarationCensusStore] reads the filtered active-generation
// Terraform/Terragrunt ECS service declaration closure under a safety ceiling
// that reports incomplete with zero declarations when exceeded.
package serviceevidence
