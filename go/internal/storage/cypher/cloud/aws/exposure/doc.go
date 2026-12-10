// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package exposure owns the AWS indirect public-exposure Cypher writer
// (IndirectExposureWriter), which projects (:CloudResource)-[:EXPOSED_VIA]->(:CloudResource)
// entry-point edges, disjoint indirect_exposure_* / indirect_exposure_tier /
// indirect_open_internet_ports component properties, and rank-synthesized
// canonical exposure_tier / open_internet_ports properties onto pre-existing
// CloudResource nodes.
//
// Node property writes confirm CloudResource uid existence before MERGE via
// sourcecypher.FilterRowsToExistingCloudResourceUIDs so missing nodes are never
// fabricated. Both generation-scoped retractions (generation_id <> $generation_id,
// for cross-generation write-then-retract) and scope-wide retractions
// (RetractScopeIndirectExposureEdges / RetractScopeIndirectExposureNodes, before
// same-generation refresh rewrites) dispatch sequentially via Execute (never
// ExecuteGroup) for NornicDB safety.
package exposure
