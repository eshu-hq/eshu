// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package servicecatalog owns the service-catalog correlation family: matching
// service-catalog entity declarations (Backstage-shaped catalog-info.yaml
// facts, or any provider emitting the same fact kinds) against canonical
// repository evidence without letting catalog names create workloads, and the
// additive per-service evidence-generation lineage
// (ServiceMaterializationWrite / PostgresServiceMaterializationWriter) that
// commits alongside it. The lineage is keyed by (ingestion scope, service id):
// ServiceMaterializationWrite.ScopeID is the claimed intent's scope, it is part
// of ServiceMaterializationGenerationID, and the writer supersedes only within
// that scope, so two scopes that correlate one service id never retire each
// other's generations (issue #6475).
//
// It covers the correlation decision builder
// (BuildServiceCatalogCorrelationDecisions), the reducer handler
// (ServiceCatalogCorrelationHandler), the Postgres correlation writer
// (PostgresServiceCatalogCorrelationWriter), and the seven per-service
// materialization evidence families the handler commits into the same
// generation as ownership when their respective loaders are wired: deployment
// (ServiceEvidenceFamilyDeployment, keyed by ServiceDeploymentEvidenceKey over
// the resolved deployment relationship's identity), dependencies
// (ServiceEvidenceFamilyDependencies, sharing deployment's resolved
// relationships and keyed by ServiceDependencyEvidenceKey), runtime
// (ServiceEvidenceFamilyRuntime, keyed by ServiceRuntimeEvidenceKey over the
// durable platform/environment/workload identity), docs
// (ServiceEvidenceFamilyDocs), incidents (ServiceEvidenceFamilyIncidents), and
// vulnerabilities (ServiceEvidenceFamilyVulnerabilities). Each family is
// evidence attached to a service, not a separate reducer domain: the
// service_materialization_* files are ServiceCatalogCorrelationHandler's own
// methods and evidence builders, not a sibling family that happens to share a
// filename prefix (issue #6061).
//
// The package never imports the parent reducer package. Everything it needs
// from the reducer's shared vocabulary comes from leaf packages instead:
// contract for the domain, intent, and result types plus the
// ServiceCatalogCorrelationFactKind fact-kind constant; factload for fact
// loading; factdecode for quarantine handling; factwrite for the batched
// fact-row writer; payloadcore for payload accessors and identity helpers;
// schemadecode for the sdk/go/factschema decode seam (service-catalog entity,
// ownership, and repository-link facts); and packages/source for the exact
// and canonicalized repository-URL matching the classifier shares with the
// packages/correlation family. The reducer root keeps a
// compatibility surface (the service-catalog stanza of compat_correlation.go) that aliases
// this family's exported symbols back for its own remaining callers
// (cmd/reducer, internal/storage/postgres, and the still-in-root
// supply_chain_impact and service_runtime_instance_lookup families), so the
// import direction stays one-way: root depends on servicecatalog, never the
// reverse.
//
// CorpusFencedResolvedRelationshipLoader is declared here rather than
// imported. The reducer root owns an identical interface
// (correlated_workload_projection_input_loader.go) shared by the workload and
// deployable-unit families, and importing the root to reach it would invert
// the one-way dependency above. Go interfaces are structural, so a local
// declaration with the same method set is satisfied by the same concrete
// implementation root wires in, without duplicating any logic. The
// taint package resolves the same problem the same way.
//
// The deployment and dependency families read resolved relationships only
// through that fused, single-snapshot corpus-fenced read (#7258). While any
// active scope's relationship generation is retired-or-pending the handler
// returns a retryable error classed
// ServiceCatalogCorrelationResolutionNotReadyFailureClass before writing
// anything, so no correlation fact is re-written on retry and no service
// generation is committed from a partial resolved set. The class is enrolled
// as a non-counting reducer retry class in internal/storage/postgres.
//
// The runtime family is fenced the same way (#7816). Nothing orders
// service_catalog_correlation after workload_materialization, so on a first
// drain the runtime read could return zero WorkloadInstance rows just before
// the producer's MERGE, and the handler committed an empty runtime family that
// nothing repairs. Before the runtime read and before any write the handler
// asks RuntimeProducerReadiness for each correlated repository's
// RuntimeProducerDomains work items at the repository scope's active
// generation. Any pending, retrying, claimed, or running row defers the intent
// with RuntimeNotReadyFailureClass (non-counting); absent or terminal rows are
// ready, so a repository without workloads never waits. The wait is bounded
// by crossscope.ProducerReadinessMaxWait, measured per in-flight repository
// from the newest in-flight producer row's last-workable time,
// GREATEST(COALESCE(reopened_at, created_at), COALESCE(last_attempt_at,
// created_at), COALESCE(visible_at, created_at), COALESCE(claim_until,
// created_at)); the catalog intent's own cycle anchor is log-only.
// claim_until is non-NULL only on claimed and running rows. Only when every
// in-flight repository is past the bound does the handler proceed and commit
// what it reads, possibly an empty runtime family; a zero producer anchor
// keeps deferring. A producer row that is polling a non-counting readiness
// class, or whose worker heartbeats, refreshes its anchor and never counts as
// exceeded; only a starved row or a dead worker's row whose lease expired 30
// minutes ago does. A handler that heartbeats forever without finishing holds
// the catalog: the reducer lease policy's gap, tracked in #8211. The producer
// set is pinned
// against every WorkloadInstance and RUNS_ON writer in source by
// TestRuntimeProducerSetCoversEveryRuntimeWriter. The repo_dependency shared
// projection's RUNS_ON writer is fenced through its pending
// shared_projection_intents rows (the Layer 0 shared-intent producer
// domains, readiness.RuntimeSharedIntentProducerDomainNames,
// RuntimeProducerState.RunsOnIntentsPending), bounded from the intent's
// created_at (#8169). A generation the fence let commit with an incomplete
// family (no_producer, bound_exceeded) is repaired by the
// workload_materialization ACK, which reopens the succeeded catalog rows
// whose decisions name its repository and flags any claimed or running row
// (go/internal/storage/postgres, service_catalog_runtime_retrigger.go).
//
// Telemetry: the correlation handler increments
// eshu_dp_service_catalog_correlations_total (labeled by domain and outcome)
// for every correlation decision, and
// eshu_dp_service_catalog_correlation_guardrails_total (labeled by domain and
// guardrail) whenever the candidate_fanout, dropped_ambiguous_candidate, or
// missing_anchor_entity guardrail fires -- kept separate from the decision
// counter so a guardrail event is never miscounted as a decision outcome.
// The runtime fence records one eshu_dp_service_catalog_runtime_readiness_total
// (domain, outcome = ready, no_producer, deferred, bound_exceeded) per fenced
// pass and logs every deferral and bound overrun with summed producer state
// counts, up to 10 in-flight repository ids, producer_elapsed against
// producer_max_wait (negative while the anchor lies in the future),
// producer_newest_claim_until, the catalog's elapsed_since_cycle_start,
// runs_on_intents_pending, and producer_kind (workload_materialization,
// repo_dependency, or both).
// Facts rejected for a malformed payload feed the shared
// eshu_dp_reducer_input_invalid_facts_total counter through factdecode
// instead of a family-specific one. The service-materialization evidence
// families register no instrument of their own; their writes are covered by
// the same eshu_dp_reducer_executions_total /
// eshu_dp_reducer_run_duration_seconds pair every reducer handler execution
// emits.
package servicecatalog
