// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package graphmodel builds the #12263 work item graph projection: one
// WorkItem node per stored work_items_current row and the edges each node
// owns, plus the (:Incident)-[:TRACKED_BY]->(:WorkItem) bridge.
//
// [BuildGraph] is pure. It reads the stored winning rows the fenced
// read-model upsert kept, never the write's own payload, so a row the upsert
// refused as stale is projected as the row that outranked it. Each node
// carries that row's [Fence]; the writer refuses an older fence after a newer
// one with the generation-aware order of #12769.
//
// Edges come from exact Jira evidence only:
//
//   - LINKED_TO_REPO to every canonical repository id the read model linked.
//   - CHILD_OF to the WorkItem of the same scope and provider whose
//     work_item_key is the parent key. One Jira site maps to one collector
//     scope, so scope plus provider is the site.
//   - BLOCKS from blocker to blocked, from a Jira "Blocks" link that names an
//     inward or outward direction.
//   - RELATES_TO from a Jira "Relates" link, normalized to one edge from the
//     lexically smaller work_item_key.
//
// Any other link type writes nothing and counts as unresolved_skipped.
//
// TRACKED_BY joins a work item external link's url_fingerprint to the
// fingerprint of an active incident.record's sanitized URL. Both sides
// sanitize with [SanitizeURL], a copy of the Jira collector's sanitizer, and
// hash with [URLFingerprint]. A fingerprint that more than one distinct
// Incident carries is ambiguous and writes nothing. There is no free-text
// inference from titles or summaries.
//
// A [Projector] runs inside existing reducer handlers. The work item read
// model handler calls [Projector.ProjectWorkItems] after a committed write;
// the incident routing handler calls [Projector.ReconcileIncidentTracking]
// after a committed incident generation. Both write an item's full
// TRACKED_BY set under a fresh per-attempt claim (see [Writer]): claim, then
// read the active incidents, then write under the claim. The last claimer's
// set lands, and it read the incidents after it claimed, so TRACKED_BY
// converges whichever side commits last. The reconcile re-reads only the
// items linking a URL its incident generation carries; an item linking only
// a moved incident's old URL keeps its edge until its own write re-projects.
//
// It emits eshu_dp_graph_bridge_writes_total{family, outcome} for the
// work_item_graph and incident_work_item_tracking families (every
// TRACKED_BY count is under the latter), the span attributes
// work_item_graph.fence_rejected, work_item_graph.ambiguous_skipped,
// work_item_graph.tracking_not_claimed, and
// work_item_graph.tracking_claim_superseded, and the log "work item graph
// projection completed": INFO, or WARN with fence_rejection_reason
// stale_fence; a superseded tracking claim alone logs INFO with
// claim_superseded.
package graphmodel
