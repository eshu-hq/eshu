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
// On an unsliced scope a source service's findings retract when the generation
// covers it: finding or posture facts, a control-plane resource, or a live
// aws_warning naming guardduty, securityhub, or inspector2. An empty generation
// retracts every listed service, and a finding-service slice retracts its own
// service whenever the pass runs. A warning covers its service whatever its
// kind or error class, because the collector attempted the service in this
// generation, so the service's records in the generation are its whole answer:
// whatever it did commit, including rows carried forward after a transient
// failure, stays active, and the rest retracts. An inspector2 warning also
// covers vulnerability postures. A generation with a covering warning is not
// empty. On a service-sliced scope only the slice's own warning counts. A
// finding-service warning whose account_id is not the scope's account is
// quarantined as input_invalid and covers nothing.
package finding
