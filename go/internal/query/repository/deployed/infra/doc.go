// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package infra serves GET /api/v0/repositories/{repo_id}/deployed-infrastructure
// and exposes bounded deployed-infrastructure summary handles for repository and
// service story surfaces under platform_impact.context_overview.
//
// Reads traverse live IaC state/cloud provenance (MATCHES_STATE, TRACKS_STATE,
// APPLIED_AS, CloudResource.owning_repo_id), runtime image build provenance
// (BUILT_FROM, RUNS_IMAGE, AWS_lambda_function_uses_image, USES), workload
// deployment usage (DEFINES, INSTANCE_OF, USES), and DNS hops (ROUTES_TO,
// IN_ZONE, DNSRecord.owning_repo_id) using indexed seeks and scoped-grant
// filtering.
//
// Handler.LiveKubernetes attaches the bounded live_kubernetes section, the live
// objects kubernetes.LiveEnricher binds to the repository. Handler.Observability
// and Handler.IncidentFleet attach the bounded observability and incidents
// sections through obsassets.ObservabilityEnricher and incident.FleetEnricher.
// A failed enrichment read keeps the graph trace and adds its partial reason
// (PartialReasonLiveKubernetesReadFailed, PartialReasonObservabilityReadFailed,
// PartialReasonIncidentsReadFailed). When include_security_findings=true is
// requested, bounded post-pagination enrichment attaches active
// :CloudSecurityFinding and :ToxicCombinationFinding summaries to CloudResource
// items on the returned page (zero extra queries when false/default).
package infra
