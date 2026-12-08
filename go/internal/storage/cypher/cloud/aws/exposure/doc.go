// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package exposure owns the AWS indirect public-exposure Cypher writer
// (IndirectExposureWriter), which projects (:CloudResource)-[:EXPOSED_VIA]->(:CloudResource)
// entry-point edges and disjoint indirect_exposure_* node properties onto
// pre-existing CloudResource nodes.
//
// Node property writes confirm CloudResource uid existence before MERGE via
// sourcecypher.FilterRowsToExistingCloudResourceUIDs so missing nodes are never
// fabricated, and generation-scoped retractions (generation_id <> $generation_id)
// dispatch sequentially via Execute (never ExecuteGroup) for NornicDB safety.
package exposure
