// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package toxic owns the Phase 3 toxic-combination graph signal reader and
// Cypher writer (ToxicCombinationWriter), which queries bounded host risk
// signals across cloud, IAM, egress, lateral, SSM, and code/IaC subgraphs and
// projects :ToxicCombinationFinding nodes linked via
// (:ToxicCombinationFinding)-[:INVOLVES_RESOURCE]->(:CloudResource) without
// fabricating missing CloudResource nodes.
package toxic
