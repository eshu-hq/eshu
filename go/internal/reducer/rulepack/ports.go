// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// FactReader is the read subset the handler needs. It mirrors
// reader.FactReader method for method, so a bound reader satisfies it; it is
// declared here because importing the storage reader into the reducer tree
// would close an import cycle (reader -> pgshared -> workflow -> reducer).
type FactReader interface {
	ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error)
	ListActiveFactsByKinds(ctx context.Context, factKinds []string) ([]facts.Envelope, error)
}

// SnapshotReader runs read with a FactReader bound to ONE shared snapshot, so
// every pack input sees one point-in-time view. The app layer adapts
// *reader.Reader to it.
type SnapshotReader interface {
	WithSnapshot(ctx context.Context, read func(FactReader) error) error
}

// NodeWriter is the node subset of *generic.GenericNodeWriter the handler uses.
// WriteNodesCounted reports how many rows were written, so rows a foreign
// writer owns (skipped by PreserveForeignOwner) are counted, not hidden.
type NodeWriter interface {
	WriteNodesCounted(ctx context.Context, spec generic.NodeWriteSpec, rows []map[string]any, prov generic.Provenance) (int64, error)
	RetractNodesByScope(ctx context.Context, spec generic.NodeRetractSpec) error
}

// EdgeWriter is the edge subset of *generic.GenericEdgeWriter the handler uses.
type EdgeWriter interface {
	WriteEdges(ctx context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, prov generic.Provenance) error
	RetractEdges(ctx context.Context, spec generic.EdgeRetractSpec) error
}

// PropertyWriter is the property subset of *generic.GenericNodePropertyWriter
// the handler uses. It always runs under the pack's mandatory ProvenancePrefix.
// WriteNodePropertiesCounted reports how many rows matched an existing node, so
// rows whose target node is missing are counted, not hidden.
type PropertyWriter interface {
	WriteNodePropertiesCounted(ctx context.Context, spec generic.NodePropertyWriteSpec, rows []map[string]any, prov generic.Provenance) (int64, error)
	RetractNodeProperties(ctx context.Context, spec generic.NodePropertyRetractSpec) error
}

// CountedEdgeWriter is the optional counted edge-write subset of
// *generic.GenericEdgeWriter used by packs that set require_edge_endpoints so
// missing endpoints defer with NodesNotReadyError instead of silently writing
// zero edges.
type CountedEdgeWriter interface {
	WriteEdgesCounted(ctx context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, prov generic.Provenance) (int64, error)
}

// RepoNodeRetracter is the optional repository-anchored retract subset of
// *generic.GenericNodeWriter used by packs that configure delta_retraction.
type RepoNodeRetracter interface {
	RetractNodesByRepoIDs(ctx context.Context, spec generic.NodeRepoRetractSpec, repoIDs []string) error
	RetractNodesByRepoPaths(ctx context.Context, spec generic.NodeRepoRetractSpec, pathsByRepoID map[string][]string) error
}

// RepoEdgeRetracter is the optional repository-anchored retract subset of
// *generic.GenericEdgeWriter used by packs that configure delta_retraction.
type RepoEdgeRetracter interface {
	RetractEdgesByRepoIDs(ctx context.Context, spec generic.EdgeRepoRetractSpec, repoIDs []string) error
	RetractEdgesByTargetRepoPaths(ctx context.Context, spec generic.EdgeRepoRetractSpec, pathsByRepoID map[string][]string) error
}

var (
	_ NodeWriter        = (*generic.GenericNodeWriter)(nil)
	_ EdgeWriter        = (*generic.GenericEdgeWriter)(nil)
	_ CountedEdgeWriter = (*generic.GenericEdgeWriter)(nil)
	_ PropertyWriter    = (*generic.GenericNodePropertyWriter)(nil)
	_ RepoNodeRetracter = (*generic.GenericNodeWriter)(nil)
	_ RepoEdgeRetracter = (*generic.GenericEdgeWriter)(nil)
)
