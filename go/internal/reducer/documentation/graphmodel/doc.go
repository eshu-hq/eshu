// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package graphmodel builds the #12263 documentation graph projection:
// identity DocumentationDocument nodes, their (:AlertRule)-[:DOCUMENTED_IN]
// and (:DocumentationDocument)-[:REFERENCES_WORK_ITEM] bridges, and the
// DOCUMENTS_REPO rows built from documentation_link facts.
//
// [BuildWrite] is pure. For each document id, the fact with the winning
// [Fence] (generation-aware order, #12769) decides the outcome. A live fact
// projects a node (including deduplicated referenced_work_item_keys extracted
// from structured work_item links). A tombstone deletes it. A complete
// generation sweeps the scope's documents it no longer carries. A delta
// generation deletes only the changed documents that have no live fact.
//
// [LinkEdgeRows] reads only the collector's own link classification. A
// repository link becomes a row whose target_entity_id is the normalized
// https remote URL ([TargetKindRepositoryRemoteURL]), preserving multi-segment
// GitLab subgroup paths while stripping known web UI subpaths. The storage
// writer matches it against Repository.normalized_remote_url and requires
// exactly one match. Every other link kind writes nothing in LinkEdgeRows;
// work_item links converge via the two-sided REFERENCES_WORK_ITEM bridge.
//
// [Projector] runs after the documentation materialization handler has
// written the DOCUMENTS edges. It writes through the [Writer] port and
// records eshu_dp_graph_bridge_writes_total under family
// documentation_document_graph.
package graphmodel
