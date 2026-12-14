// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package workitem writes the #12263 work item graph to Neo4j: WorkItem
// nodes, their LINKED_TO_REPO, CHILD_OF, BLOCKS, and RELATES_TO edges, and
// the (:Incident)-[:TRACKED_BY]->(:WorkItem) bridge. [Writer] implements the
// reducer/workitem/graphmodel Writer port.
//
// WorkItem is MERGEd on uid alone, backed by the work_item uid uniqueness
// constraint. Properties and the fence are stamped on create; a later write
// resyncs them only when its fence is not older (the generation-aware order
// of #12769) and its content hash differs, so a replay sets nothing.
// Repository and Incident anchors are MATCHed through their constraints and
// never created. A WorkItem target is seeked by work_item_key and must be the
// only WorkItem of the same scope and provider with that key.
//
// Every edge write and retract runs only when the stored node carries the
// row's exact fence, so an outranked write changes no edge. Each node's
// owned edges are reconciled against a type|direction|target keep list; the
// parent side reconciles inbound CHILD_OF by the children's parent_key. A
// tombstone DETACH DELETEs the node when its fence is not older. The node
// update and delete statements report fence-rejected rows through
// sourcecypher.CountedWriteExecutor.
//
// TRACKED_BY is written under an optimistic per-node claim (#12263 F1).
// [Writer.ClaimIncidentTracking] stamps a fresh token on each fence-winning
// WorkItem; [Writer.WriteIncidentTracking] merges and retracts only while
// the node still carries that fence and token, then removes the token it
// still holds; [Writer.ReleaseIncidentTracking] runs the same claim-scoped
// release on error paths after claiming. Every tracking statement takes the
// WorkItem write lock with a scratch-property SET and REMOVE before it reads
// a guard property, so a concurrent claim cannot interleave between the guard
// and the write. The claim and release statements report their counts the same
// way.
package workitem
