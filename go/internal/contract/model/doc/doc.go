// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package doc

import (
	"context"
	"time"
)

// Labels and relationship types this package owns or anchors (#12263).
const (
	// LabelDocument is the node label for one documentation document. It is
	// MERGEd on uid alone, backed by the documentation_document uid
	// uniqueness constraint.
	LabelDocument = "DocumentationDocument"
	// AnchorAlertRule is owned by the observability topology writer; the
	// document writer only MATCHes it.
	AnchorAlertRule = "AlertRule"
	// AnchorWorkItem is owned by the work item writer; the document writer
	// only MATCHes it.
	AnchorWorkItem = "WorkItem"
	// RelDocumentedIn is (:AlertRule)-[:DOCUMENTED_IN]->(:DocumentationDocument).
	RelDocumentedIn = "DOCUMENTED_IN"
	// RelReferencesWorkItem is (:DocumentationDocument)-[:REFERENCES_WORK_ITEM]->(:WorkItem).
	RelReferencesWorkItem = "REFERENCES_WORK_ITEM"
)

// FamilyDocument names the document graph write port. It is the family
// label on eshu_dp_graph_bridge_writes_total.
const FamilyDocument = "documentation_document_graph"

// Evidence sources stamped on what the document writer writes.
const (
	// EvidenceSourceDocument stamps DocumentationDocument nodes.
	EvidenceSourceDocument = "reducer/documentation-document"
	// EvidenceSourceAlertRule stamps the AlertRule DOCUMENTED_IN bridge. It
	// differs from the observability topology writer's own DOCUMENTED_IN
	// evidence source, so neither writer's retract can remove the other's
	// edges.
	EvidenceSourceAlertRule = "reducer/documentation-alert-rule"
	// EvidenceSourceWorkItem stamps the DocumentationDocument
	// REFERENCES_WORK_ITEM bridge so retracts touch only this bridge's edges.
	EvidenceSourceWorkItem = "reducer/documentation-work-item"
)

// Fence is the generation-aware write fence (#12769); see fenced.Fence.
type Fence struct {
	GenerationID string
	Token        int64
	ObservedAt   time.Time
}

// Document is one DocumentationDocument node. SourceURL is the document's
// trimmed canonical URI; an AlertRule whose runbook_url equals it exactly,
// with no other document carrying the same URL, gets DOCUMENTED_IN.
// ReferencedWorkItemKeys lists the deduplicated, sorted work item keys from
// structured work_item links in this document; an unambiguous WorkItem with
// that work_item_key gets REFERENCES_WORK_ITEM.
type Document struct {
	UID                    string
	DocumentID             string
	SourceURL              string
	ReferencedWorkItemKeys []string
	Fence                  Fence
	Properties             map[string]any
}

// Deletion is a document the writer removes, with every edge on it, when
// Fence is not older than the stored node's fence.
type Deletion struct {
	UID   string
	Fence Fence
}

// Sweep removes this scope's DocumentationDocument nodes whose uid is not
// in Keep, when Fence is not older than the stored node's. Only a complete
// generation sweeps: a delta generation does not enumerate every document.
type Sweep struct {
	Keep  []string
	Fence Fence
}

// Write is one scope's document graph projection.
type Write struct {
	ScopeID      string
	GenerationID string
	Documents    []Document
	Deletions    []Deletion
	// Sweep is nil for a delta generation and for a generation that loaded
	// no fact, so there is no fence to sweep with.
	Sweep *Sweep
}

// BuildStats counts what the builder kept out of the write.
type BuildStats struct {
	// UndecodableSkipped counts documentation_document facts the typed
	// decode seam rejected.
	UndecodableSkipped int
}

// WriteStats counts what one write changed.
type WriteStats struct {
	NodesCreated  int
	NodesDeleted  int
	EdgesCreated  int
	EdgesDeleted  int
	PropertiesSet int
	// FenceRejected counts node updates, deletions, and sweeps a stored
	// node's fence outranked, when the executor reports counted writes.
	FenceRejected int
}

// Writer persists the document graph. The storage/cypher documentation
// writer implements it.
type Writer interface {
	WriteDocumentGraph(ctx context.Context, write Write) (WriteStats, error)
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

// TargetKindRepositoryRemoteURL is the target kind of a documentation edge.
const TargetKindRepositoryRemoteURL = "repository_remote_url"
