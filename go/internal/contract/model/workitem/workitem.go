// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// Labels and relationship types this package owns (#12263).
const (
	// LabelWorkItem is the node label for one Jira issue. It is MERGEd on uid
	// alone, backed by the work_item_uid_unique constraint.
	LabelWorkItem = "WorkItem"
	// AnchorRepository and AnchorIncident are owned by other writers; the
	// graph writer only MATCHes them.
	AnchorRepository = "Repository"
	AnchorIncident   = "Incident"

	RelLinkedToRepo = "LINKED_TO_REPO"
	RelChildOf      = "CHILD_OF"
	RelBlocks       = "BLOCKS"
	RelRelatesTo    = "RELATES_TO"
	RelTrackedBy    = "TRACKED_BY"
)

// Families name the two graph write ports. Each is also the suffix of the
// evidence_source stamped on what it writes.
const (
	// FamilyWorkItem writes WorkItem nodes and the edges each owns.
	FamilyWorkItem = "work_item_graph"
	// FamilyIncidentTracking writes (:Incident)-[:TRACKED_BY]->(:WorkItem).
	FamilyIncidentTracking = "incident_work_item_tracking"
)

// Evidence sources stamped on nodes and edges.
const (
	EvidenceSourceWorkItem = "reducer/work-item-graph"
	// EvidenceSourceTracking is the TRACKED_BY bridge's own evidence source
	// (#12263 Fork 3), distinct from the WorkItem node and its edges.
	EvidenceSourceTracking = "reducer/incident-work-item-tracking"
)

// Fence is the generation-aware write fence (#12769); see fenced.Fence.
type Fence struct {
	GenerationID string
	Token        int64
	ObservedAt   time.Time
}

// Direction says which endpoint of a WorkItem-to-WorkItem edge the owning
// node is.
type Direction string

const (
	// Outbound means (owner)-[rel]->(target).
	Outbound Direction = "out"
	// Inbound means (target)-[rel]->(owner).
	Inbound Direction = "in"
)

// Edge is one desired WorkItem-to-WorkItem edge the node owns. TargetKey is
// the target's work_item_key in the same scope and provider.
type Edge struct {
	Type      string
	Direction Direction
	TargetKey string
}

// Node is one WorkItem and the full desired set of edges it owns.
type Node struct {
	UID      string
	Provider string
	// Key is the work_item_key, the anchor other WorkItems name.
	Key string
	// ParentKey is the parent work_item_key; CHILD_OF exists iff a single
	// WorkItem of the same scope and provider carries that key.
	ParentKey  string
	Fence      Fence
	Properties map[string]any
	// RepositoryIDs are the exact canonical repository ids LINKED_TO_REPO
	// targets.
	RepositoryIDs []string
	// Edges are the BLOCKS and RELATES_TO edges the node reports.
	Edges []Edge
}

// Deletion is a tombstoned work item. The writer deletes the node and its
// edges only when Fence is not older than the stored node's fence.
type Deletion struct {
	UID   string
	Fence Fence
}

// Write is one scope's WorkItem graph projection.
type Write struct {
	ScopeID      string
	GenerationID string
	Nodes        []Node
	Deletions    []Deletion
}

// TrackingRow is the full desired TRACKED_BY set for one WorkItem.
// IncidentUIDs are the Incident uids whose exact URL fingerprint matches one
// of the item's links; an empty list retracts every TRACKED_BY edge into the
// item. Fence is the stored winning row's fence: the writer claims and
// touches the edges only when the graph node carries exactly that fence.
type TrackingRow struct {
	UID          string
	ScopeID      string
	Fence        Fence
	IncidentUIDs []string
}

// WriteStats counts what one write changed.
type WriteStats struct {
	NodesCreated  int
	NodesDeleted  int
	EdgesCreated  int
	EdgesDeleted  int
	PropertiesSet int
	// FenceRejected counts node updates and deletions a stored node's fence
	// outranked, when the executor reports counted writes.
	FenceRejected int
	// TrackingReleased counts tracking rows whose own claim the write still
	// held at its final release, when the executor reports counted writes.
	TrackingReleased int
}

// ClaimResult reports what one ClaimIncidentTracking call claimed.
type ClaimResult struct {
	// Claimed counts rows whose WorkItem carried the row's exact fence and
	// now carries the claim token.
	Claimed int
	// Counted is false when the executor reports no counted writes; Claimed
	// and the write's TrackingReleased are then not meaningful.
	Counted bool
}

// Writer persists the work item graph. The storage/cypher workitem writer
// implements it.
//
// TRACKED_BY is written under an optimistic per-node claim (#12263 F1).
// ClaimIncidentTracking stamps claim on every WorkItem that carries its row's
// exact fence. The caller then reads the active incidents and passes the
// rebuilt rows with the same claim to WriteIncidentTracking, which merges and
// retracts only where the node still carries that claim and fence, and then
// removes the claim it still holds. A later claim supersedes an earlier one,
// so the last claimer's set, built from an incident read made after its
// claim, is the one that lands. claim must be unique per attempt and never
// reused on retry.
type Writer interface {
	WriteWorkItemGraph(ctx context.Context, write Write) (WriteStats, error)
	ClaimIncidentTracking(ctx context.Context, rows []TrackingRow, claim string) (ClaimResult, error)
	WriteIncidentTracking(ctx context.Context, rows []TrackingRow, claim string) (WriteStats, error)
	ReleaseIncidentTracking(ctx context.Context, rows []TrackingRow, claim string) error
}

// NodeUID is the WorkItem uid: a sha256 over the read model's own key
// (scope, provider, provider_work_item_id). One Jira site maps to one scope,
// so the uid is stable across work_item_key renames.
func NodeUID(scopeID, provider, providerWorkItemID string) string {
	sum := sha256.Sum256([]byte(LabelWorkItem + "\x00" + scopeID + "\x00" + provider + "\x00" + providerWorkItemID))
	return "work_item:" + hex.EncodeToString(sum[:])
}

// IncidentUID is the uid the #12236 PagerDuty topology writer gives an
// Incident node for providerIncidentID (reducer/incident pagerdutyNodeUID).
// A test in reducer/incident pins the two equal.
func IncidentUID(providerIncidentID string) string {
	sum := sha256.Sum256([]byte(AnchorIncident + "|pagerduty|" + strings.TrimSpace(providerIncidentID)))
	return hex.EncodeToString(sum[:])
}

// After reports whether f strictly outranks other.
func (f Fence) After(other Fence) bool {
	if f.GenerationID == other.GenerationID {
		if f.Token != other.Token {
			return f.Token > other.Token
		}
		return f.ObservedAt.After(other.ObservedAt)
	}
	if !f.ObservedAt.Equal(other.ObservedAt) {
		return f.ObservedAt.After(other.ObservedAt)
	}
	if f.Token != other.Token {
		return f.Token > other.Token
	}
	return f.GenerationID > other.GenerationID
}

// OrGeneration returns f with empty GenerationID set to generationID.
func (f Fence) OrGeneration(generationID string) Fence {
	if f.GenerationID == "" {
		f.GenerationID = generationID
	}
	return f
}

// edgeKey is the keep-list identity for one desired edge.
func edgeKey(e Edge) string { return e.Type + "|" + string(e.Direction) + "|" + e.TargetKey }

// EdgeKey is the keep-list identity the writer compares stored edges with.
func EdgeKey(e Edge) string { return edgeKey(e) }
