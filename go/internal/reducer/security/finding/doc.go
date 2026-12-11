// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements DomainCloudSecurityFindingMaterialization, binding
// cloud_security_finding, cloud_resource_vulnerability_posture,
// cloud_trusted_advisor_check, cloud_trusted_advisor_resource, and security
// control-plane aws_resource facts into normalized :CloudSecurityFinding,
// :ResourceVulnerabilityPosture, and :TrustedAdvisorCheck graph nodes, verified
// :CloudResource and :ContainerImage AFFECTS edges, GuardDuty detector archived
// count metadata, and cloudposture Postgres read models.
package finding
