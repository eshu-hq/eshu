// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements DomainCloudSecurityFindingMaterialization, binding
// cloud_security_finding, cloud_resource_vulnerability_posture,
// cloud_trusted_advisor_check, cloud_trusted_advisor_resource, security
// control-plane aws_resource, and aws_warning facts into normalized
// :CloudSecurityFinding, :ResourceVulnerabilityPosture, and
// :TrustedAdvisorCheck graph nodes, verified :CloudResource and :ContainerImage
// AFFECTS edges, GuardDuty detector archived count metadata, and cloudposture
// Postgres read models.
//
// On an unsliced scope each committed generation is a complete snapshot, so a
// pass that retracts findings retracts every source service the graph lists for
// the scope and marks the finding store write complete; a listed service the
// generation names nothing for is absent and keeps no findings. The pass
// retracts when the generation names a finding service (finding or posture
// facts, a control-plane resource, or a live aws_warning naming guardduty,
// securityhub, or inspector2) or holds no evidence at all, and a
// finding-service slice retracts its own service whenever the pass runs. A
// warning covers its service whatever its kind or error class, because the
// collector attempted the service in this generation, so the service's records
// in the generation are its whole answer: whatever it did commit, including
// rows carried forward after a transient failure, stays active, and the rest
// retracts. An inspector2 warning also covers vulnerability postures. On a
// service-sliced scope only the slice's own warning counts. A finding-service
// warning whose account_id is not the scope's account is quarantined as
// input_invalid and covers nothing. A warning that names no finding service,
// or on a service-sliced scope another slice's service, is skipped before the
// strict decode, so it can neither fail the work item nor count as
// input_invalid.
package finding
