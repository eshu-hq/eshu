// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements DomainCloudSecurityFindingMaterialization, binding
// cloud_security_finding facts through schemadecode into normalized
// :CloudSecurityFinding graph nodes, verified :CloudResource AFFECTS edges, and
// per-(scope_id, source_service) lifecycle retractions.
package finding
