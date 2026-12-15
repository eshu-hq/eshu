// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package incident owns the PagerDuty incident-routing reducer family: exact
// graph-evidence materialization for one scope generation's declared,
// applied, and observed PagerDuty routing (#2161), plus the durable
// incident-to-repository correlation that resolves an applied PagerDuty
// service to its owning config repository through the Terraform
// backend-locator join.
//
// [IncidentRoutingMaterializationHandler] is the reducer intent handler for
// the contract package's DomainIncidentRoutingMaterialization. It loads the
// RAW incident-context and incident-routing fact envelopes through
// [IncidentRoutingEvidenceLoader], decodes each through the typed contracts
// seam (buildIncidentRoutingEvidenceInputs, exported for offline guards as
// [BuildIncidentRoutingEvidenceInputs]), and projects only full
// declared/applied/observed exact convergence — or exact live-only no-IaC
// evidence — into graph rows via [ExtractIncidentRoutingEvidenceRows]. The
// declared half stays storage-decoded from content_entities metadata through
// the shared [DecodeIncidentRoutingDeclaredEvidence] seam, never hand-mapped
// per call site.
// Drifted, stale, permission-hidden, ambiguous, unresolved, rejected,
// derived, and missing evidence stays provenance-only. A fact whose payload
// is missing a required field is quarantined per-fact as an input_invalid
// dead-letter (factdecode.PartitionDecodeFailures) rather than silently
// dropped or failing the whole intent; only a genuinely fatal decode error
// aborts the intent.
//
// [IncidentRepositoryCorrelationHandler] is the reducer intent handler for
// DomainIncidentRepositoryCorrelation. [BuildIncidentRepositoryCorrelations]
// groups applied PagerDuty service routing rows by provider service id,
// resolves each distinct (backend_kind, locator_hash) to its owning
// repository through the supplied [BackendRepositoryResolver] exactly once
// (memoized), and classifies each provider service id into exactly one
// exact/derived/ambiguous/unresolved/rejected decision. Only exact and
// derived decisions carry a durable repository edge and a non-empty
// RepositoryID; every weaker outcome stays provenance-only so a downstream
// scoped predicate fails closed. [PostgresIncidentRepositoryCorrelationWriter]
// persists every outcome — never only the edge-bearing ones — through the
// shared batched fact-insert path.
//
// Since #12236 the routing handler also materializes the PagerDuty graph
// topology when its writer implements [PagerDutyTopologyWriter]:
// [ExtractPagerDutyTopologyRows] builds PagerDutyService, EscalationPolicy,
// OnCallSchedule, and Incident nodes plus exact-ID edges (ESCALATES_VIA,
// ROUTES_TO_SCHEDULE, DEPENDS_ON_SERVICE, AFFECTS_SERVICE) and the
// incident-corroborated TRIGGERED_BY_RULE and PAGES_SERVICE bridges.
// Repository and Workload bridges (OWNED_BY_REPO, SUPPORTS_WORKLOAD) come
// only from the same exact declared/applied/observed convergence the
// routing evidence writer requires. Node rows carry sanitized structural
// identifiers only — never on-call contact details or routing keys.
//
// When [IncidentRoutingMaterializationHandler].WorkItemTracking is set, the
// handler calls [WorkItemTracking] after the graph phase of every
// non-superseded generation so Incident TRACKED_BY WorkItem edges re-resolve
// (#12263). The call passes the generation's raw facts, and an error fails the
// intent. The production implementation is the work item graph projector in
// reducer/workitem/graphmodel.
//
// When [IncidentRoutingMaterializationHandler].FindingCorrelation is set, the
// handler also calls it after the graph phase with the incident evidence
// joined from the generation's records and alerts, so TRIGGERED_BY_FINDING
// edges to CloudSecurityFinding nodes re-resolve (#12857). An error fails
// the intent. The production implementation is the bridge projector in
// reducer/incidentfinding.
//
// A #12436 zero-refresh intent (reducercontract.IsZeroRefresh) reaches the
// routing handler when a complete pagerduty or terraform_state generation
// carried no incident, incident-context, or incident-routing facts.
// zeroRefreshGate calls [IncidentReadModelProjector] ProbeScope before the
// raw evidence load: a superseded generation acks superseded with no graph or
// read-model call on every attempt; no prior read-model rows on the first
// attempt (AttemptCount <= 1) acks a zero-write success; otherwise the
// handler prunes both read models FIRST, under the advisory-locked
// active_generation_id fence in ReplaceScopeGeneration, and retracts routing
// graph evidence and writes the topology with complete=true SECOND. A
// Superseded answer from that fenced write stops the intent with zero graph
// calls, on zero-refresh and fact-triggered intents alike, so a stale intent
// never retracts a newer generation's evidence. A graph failure after the
// prune is retried with AttemptCount > 1, which bypasses the no-rows fast
// exit and reruns the idempotent zero-row prune and graph phase. It records
// eshu_dp_read_model_zero_refresh_total{lane="pagerduty"} (refreshed once,
// only after both phases land) and logs "read model zero-refresh evaluated".
package incident
