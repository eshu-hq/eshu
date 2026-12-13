// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package visualization

import (
	"crypto/sha1" // #nosec G505 -- non-cryptographic stable node/edge ID digest for visualization identity, not a security primitive
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/evidence"
)

// This file and its sibling packet_merge.go left root package query for
// #6060, so a handler-family subpackage could build a VisualizationPacket
// without an import cycle through root's compatibility aliases, and moved
// from querycontract into this leaf for #6597. The query/visualization
// derivation route (the service-story, evidence-citation, and
// incident-context views) reaches it through plain type aliases and thin
// forwarders in query/visualization/packet.go. The builder methods its
// callers use (AddNode, AddEdge, Finalize) are exported, since a type alias
// cannot carry a foreign package's unexported methods.

const (
	// VisualizationMaxNodes bounds the number of nodes a visualization packet
	// may carry. Nodes beyond the limit are dropped and recorded in the
	// truncation block so a client can render a bounded, explainable subgraph
	// without unbounded payloads.
	VisualizationMaxNodes = 60
	// VisualizationMaxEdges bounds the number of edges a visualization packet
	// may carry. Edges beyond the limit are dropped and recorded in the
	// truncation block.
	VisualizationMaxEdges = 120
	// VisualizationMaxNextCalls bounds the recommended_next_calls an
	// unsupported packet may carry. A caller-supplied source response can list
	// any number of follow-up calls, so the packet keeps the leading ones in
	// caller order and records the cut in Limitations.
	VisualizationMaxNextCalls = 25
	// VisualizationNextCallsTruncatedReason is the limitation recorded when
	// recommended_next_calls was cut to VisualizationMaxNextCalls.
	VisualizationNextCallsTruncatedReason = "recommended_next_calls truncated to the leading entries (bounded)"
)

// VisualizationView names the derived-view family a packet was built from. It
// lets a client tell a service-story subgraph apart from an evidence-citation
// or incident-context subgraph without inspecting node shapes.
type VisualizationView string

const (
	// VisualizationViewServiceStory is the service-story dossier subgraph:
	// service identity plus upstream/downstream repository topology and the
	// dossier evidence_graph.
	VisualizationViewServiceStory VisualizationView = "service_story"
	// VisualizationViewEvidenceCitation is the evidence-citation subgraph: one
	// node per resolved citation handle, with no synthetic edges.
	VisualizationViewEvidenceCitation VisualizationView = "evidence_citation"
	// VisualizationViewIncidentContext is the incident-context subgraph: the
	// incident anchor plus one node per evidence-path slot and an edge per slot
	// transition.
	VisualizationViewIncidentContext VisualizationView = "incident_context"
	// VisualizationViewGraphQuery is the subgraph projected from the graph
	// nodes, relationships, and paths returned by an executed read-only Cypher
	// query. Unlike the other views it is derived from a live graph read rather
	// than from a prior answer response.
	VisualizationViewGraphQuery VisualizationView = "graph_query"
	// VisualizationViewUnsupported marks a packet that could not be derived from
	// the given response. It carries limitations and recommended next calls
	// instead of nodes and edges.
	VisualizationViewUnsupported VisualizationView = "unsupported"
)

// VisualizationNode is one bounded node in a visualization packet. Its ID is
// derived deterministically from the underlying entity or handle (never from
// iteration order), so the same source response always yields the same node ID.
type VisualizationNode struct {
	// ID is the stable, deterministic node identifier. It is derived from the
	// underlying entity/handle identity (repo id, entity id, slot, or
	// repo_id+relative_path), hashed into a short opaque token. Equal source
	// identities always produce the same ID.
	ID string `json:"id"`
	// Type classifies the node (service, repository, citation, incident,
	// evidence_slot).
	Type string `json:"type"`
	// Label is a bounded human-readable label for rendering.
	Label string `json:"label"`
	// Category is an optional sub-classification (source, deployment, service,
	// runtime, downstream, or an incident evidence slot) that a client may use
	// for layout or color.
	Category string `json:"category,omitempty"`
	// Role describes what the source evidence proves this node does in the
	// service story. It keeps a workload anchor distinct from source-code,
	// deployment-configuration, runtime, and downstream repository nodes.
	Role string `json:"role,omitempty"`
	// Roles preserves every source-proven role when canonical repository
	// observations reconcile to one node. Role remains the deterministic primary
	// role used by compatibility clients and layout.
	Roles []string `json:"roles,omitempty"`
	// CanonicalKey is a privacy-safe repository identity supplied by the source
	// evidence. Repository observations are reconciled only when this key is
	// non-empty and equal; display labels are never identity.
	CanonicalKey string `json:"canonical_key,omitempty"`
	// ScopeKey is a privacy-safe observation-scope discriminator. It remains
	// visible when canonical identity is unavailable so equal labels are not
	// presented as unexplained duplicates.
	ScopeKey string `json:"scope_key,omitempty"`
	// ScopeKeys preserves every privacy-safe observation scope represented by a
	// reconciled repository node. ScopeKey remains the deterministic first value
	// for compatibility clients.
	ScopeKeys []string `json:"scope_keys,omitempty"`
	// TruthLabel is an optional per-node truth label, carried straight from the
	// source response (for example an incident evidence-path truth label). It is
	// never synthesized here.
	TruthLabel string `json:"truth_label,omitempty"`
	// EvidenceHandle is an optional reference back to an evidence_citation
	// handle, so a rendered node maps to the citation that hydrates it. It is
	// populated only when the source response already carried the handle fields.
	EvidenceHandle *evidence.EvidenceCitationHandle `json:"evidence_handle,omitempty"`
	// EvidenceHandles preserves every supported observation handle when several
	// repository observations reconcile to one canonical visualization node.
	EvidenceHandles []evidence.EvidenceCitationHandle `json:"evidence_handles,omitempty"`
}

// VisualizationEdge is one bounded edge in a visualization packet. Source and
// Target are stable node IDs that match VisualizationNode.ID values in the same
// packet.
type VisualizationEdge struct {
	// ID is the stable, deterministic edge identifier, derived from the source
	// and target node IDs plus the relationship label.
	ID string `json:"id"`
	// Source is the stable ID of the originating node.
	Source string `json:"source"`
	// Target is the stable ID of the destination node.
	Target string `json:"target"`
	// Relationship is the relationship label (for example a graph relationship
	// type or an incident slot transition).
	Relationship string `json:"relationship"`
	// TruthLabel is an optional truth label carried from the source response (an
	// incident evidence truth label or a relationship confidence-derived label).
	// It is never synthesized beyond what the source provided.
	TruthLabel string `json:"truth_label,omitempty"`
	// EvidenceHandle is an optional reference back to an evidence_citation
	// handle for the relationship, when the source response carried one.
	EvidenceHandle *evidence.EvidenceCitationHandle `json:"evidence_handle,omitempty"`
	// EvidenceHandles preserves every supported relationship handle when
	// canonical endpoint reconciliation collapses duplicate evidence edges.
	EvidenceHandles []evidence.EvidenceCitationHandle `json:"evidence_handles,omitempty"`
}

// VisualizationLimits states the payload bounds and observed counts for a
// packet so a client can show "showing N of M" without recomputing.
type VisualizationLimits struct {
	// MaxNodes is the node bound applied (VisualizationMaxNodes).
	MaxNodes int `json:"max_nodes"`
	// MaxEdges is the edge bound applied (VisualizationMaxEdges).
	MaxEdges int `json:"max_edges"`
	// Ordering names the deterministic ordering contract ("stable_id").
	Ordering string `json:"ordering"`
	// NodeCount is the number of nodes retained in the packet.
	NodeCount int `json:"node_count"`
	// EdgeCount is the number of edges retained in the packet.
	EdgeCount int `json:"edge_count"`
}

// VisualizationTruncation records what a packet dropped to stay within bounds,
// so truncation is explicit and auditable rather than silent.
type VisualizationTruncation struct {
	// Truncated is true when any node or edge was dropped.
	Truncated bool `json:"truncated"`
	// DroppedNodeCount is how many nodes exceeded MaxNodes and were dropped.
	DroppedNodeCount int `json:"dropped_node_count"`
	// DroppedEdgeCount is how many edges were dropped: edges over MaxEdges plus
	// edges whose endpoints were dropped with the over-limit nodes.
	DroppedEdgeCount int `json:"dropped_edge_count"`
	// DroppedNodeIDs lists the stable IDs of dropped nodes, sorted, so a client
	// can name what is missing. It is itself bounded by MaxNodes.
	DroppedNodeIDs []string `json:"dropped_node_ids,omitempty"`
}

// VisualizationPacket is a compact, bounded, derived view of an existing
// story, evidence-citation, or incident-context query response. It exposes a
// renderable subgraph (nodes and edges) with stable identifiers, the source
// truth/freshness metadata, payload limits, and explicit truncation, so a
// client can draw an explainable subgraph without raw Cypher or a
// Neo4j-browser-only workflow.
//
// A visualization packet is a pure transformation of data the caller already
// received from an authorized query response. It performs no graph access and
// surfaces no field beyond what the source response already contained. It is a
// sibling of the AnswerPacket derived-view contract and shares its
// truth/freshness language and evidence-handle shape.
type VisualizationPacket struct {
	// View names the derived-view family the packet was built from.
	View VisualizationView `json:"view"`
	// Title is a short human-readable subject for the subgraph.
	Title string `json:"title,omitempty"`
	// Supported is false when no subgraph could be derived from the source
	// response; the packet then carries Limitations and RecommendedNextCalls.
	Supported bool `json:"supported"`
	// Nodes are the bounded, deterministically ordered nodes.
	Nodes []VisualizationNode `json:"nodes"`
	// Edges are the bounded, deterministically ordered edges.
	Edges []VisualizationEdge `json:"edges"`
	// Truth is a copy of the source response's TruthEnvelope, when one was
	// provided. It is the canonical truth metadata for the subgraph.
	Truth *querycontract.TruthEnvelope `json:"truth,omitempty"`
	// Limits states the payload bounds and retained counts.
	Limits VisualizationLimits `json:"limits"`
	// Truncation records what was dropped to stay within bounds.
	Truncation VisualizationTruncation `json:"truncation"`
	// Limitations carries bounded human-readable caveats (unsupported view,
	// truncation, missing source fields).
	Limitations []string `json:"limitations,omitempty"`
	// RecommendedNextCalls lists bounded follow-up calls in the same shape as the
	// evidence-citation recommended_next_calls convention.
	RecommendedNextCalls []map[string]any `json:"recommended_next_calls,omitempty"`
}

// VisualizationBuilder accumulates nodes and edges keyed by stable ID before a
// packet is finalized. It deduplicates by ID so the same underlying identity is
// never emitted twice regardless of how many source rows referenced it.
type VisualizationBuilder struct {
	view     VisualizationView
	title    string
	truth    *querycontract.TruthEnvelope
	nodes    map[string]VisualizationNode
	edges    map[string]VisualizationEdge
	nodeKeys []string
	edgeKeys []string
}

// NewVisualizationBuilder starts an empty builder for view, titled title.
func NewVisualizationBuilder(view VisualizationView, title string) *VisualizationBuilder {
	return &VisualizationBuilder{
		view:  view,
		title: strings.TrimSpace(title),
		nodes: map[string]VisualizationNode{},
		edges: map[string]VisualizationEdge{},
	}
}

// SetTruth attaches the source response's TruthEnvelope to the packet this
// builder will finalize. It is a setter rather than an exported field because
// VisualizationBuilder's fields must stay unexported for AddNode/AddEdge's
// dedup invariants. All three root callers -- the story, evidence-citation and
// graph-query view builders -- set the unexported truth field directly while
// the builder lived in their own package, so each of them takes SetTruth now
// (#6060). The graph-query builder additionally read the node and edge maps to
// decide emptiness, which is what Empty and EdgeCount below replace.
func (b *VisualizationBuilder) SetTruth(truth *querycontract.TruthEnvelope) {
	b.truth = truth
}

// Empty reports whether no node or edge has been added yet. A graph-query
// caller uses this to detect a Cypher result with no renderable graph
// entities before paying for Finalize's sort and truncation pass.
func (b *VisualizationBuilder) Empty() bool {
	return len(b.nodes) == 0 && len(b.edges) == 0
}

// EdgeCount reports how many edges have been added so far.
func (b *VisualizationBuilder) EdgeCount() int {
	return len(b.edges)
}

// AddNode records a node under its stable ID. Duplicate canonical observations
// merge semantic fields and provenance deterministically so input order cannot
// change the rendered role, scope, label, truth, or evidence handles.
func (b *VisualizationBuilder) AddNode(node VisualizationNode) {
	if node.ID == "" {
		return
	}
	node = normalizeVisualizationNode(node)
	if existing, exists := b.nodes[node.ID]; exists {
		existing = mergeVisualizationNodePresentation(existing, node)
		existing.Roles = mergeVisualizationRoles(existing.Roles, node.Roles)
		existing.Role = primaryVisualizationRole(existing.Roles)
		if category := visualizationCategoryForRole(existing.Role); category != "" {
			existing.Category = category
		}
		existing.ScopeKeys = mergeVisualizationStrings(existing.ScopeKeys, node.ScopeKeys)
		existing.ScopeKey = firstVisualizationString(existing.ScopeKeys)
		existing.TruthLabel = strongerVisualizationTruthLabel(existing.TruthLabel, node.TruthLabel)
		existing.EvidenceHandles = mergeVisualizationEvidenceHandles(
			existing.EvidenceHandles,
			node.EvidenceHandles,
			existing.EvidenceHandle,
			node.EvidenceHandle,
		)
		if len(existing.EvidenceHandles) > 0 {
			existing.EvidenceHandle = &existing.EvidenceHandles[0]
		}
		b.nodes[node.ID] = existing
		return
	}
	if len(node.EvidenceHandles) > 0 {
		node.EvidenceHandles = mergeVisualizationEvidenceHandles(node.EvidenceHandles, nil, node.EvidenceHandle)
		node.EvidenceHandle = &node.EvidenceHandles[0]
	}
	b.nodes[node.ID] = node
	b.nodeKeys = append(b.nodeKeys, node.ID)
}

// AddEdge records an edge under its stable ID. Endpoints with empty IDs are
// rejected so an edge never dangles. Duplicate canonical edges retain the
// strongest supported truth label and every evidence handle deterministically.
func (b *VisualizationBuilder) AddEdge(edge VisualizationEdge) {
	if edge.Source == "" || edge.Target == "" {
		return
	}
	edge.ID = VisualizationEdgeID(edge.Source, edge.Target, edge.Relationship)
	if existing, exists := b.edges[edge.ID]; exists {
		existing.TruthLabel = strongerVisualizationTruthLabel(existing.TruthLabel, edge.TruthLabel)
		existing.EvidenceHandles = mergeVisualizationEvidenceHandles(
			existing.EvidenceHandles,
			edge.EvidenceHandles,
			existing.EvidenceHandle,
			edge.EvidenceHandle,
		)
		if len(existing.EvidenceHandles) > 0 {
			existing.EvidenceHandle = &existing.EvidenceHandles[0]
		}
		b.edges[edge.ID] = existing
		return
	}
	if len(edge.EvidenceHandles) > 0 || edge.EvidenceHandle != nil {
		edge.EvidenceHandles = mergeVisualizationEvidenceHandles(edge.EvidenceHandles, nil, edge.EvidenceHandle)
		edge.EvidenceHandle = &edge.EvidenceHandles[0]
	}
	b.edges[edge.ID] = edge
	b.edgeKeys = append(b.edgeKeys, edge.ID)
}

// Finalize sorts nodes and edges by stable ID, enforces the node and edge
// bounds, drops edges whose endpoints fell outside the node bound, and records
// truncation. Ordering is by stable ID so the same source response always
// yields the same packet regardless of input order.
func (b *VisualizationBuilder) Finalize() VisualizationPacket {
	nodes := make([]VisualizationNode, 0, len(b.nodes))
	for _, node := range b.nodes {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })

	truncation := VisualizationTruncation{}
	if len(nodes) > VisualizationMaxNodes {
		dropped := nodes[VisualizationMaxNodes:]
		truncation.Truncated = true
		truncation.DroppedNodeCount = len(dropped)
		named := dropped[:min(len(dropped), VisualizationMaxNodes)]
		truncation.DroppedNodeIDs = make([]string, 0, len(named))
		for _, node := range named {
			truncation.DroppedNodeIDs = append(truncation.DroppedNodeIDs, node.ID)
		}
		nodes = nodes[:VisualizationMaxNodes]
	}

	retained := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		retained[node.ID] = struct{}{}
	}

	edges := make([]VisualizationEdge, 0, len(b.edges))
	for _, edge := range b.edges {
		_, srcOK := retained[edge.Source]
		_, dstOK := retained[edge.Target]
		if !srcOK || !dstOK {
			truncation.Truncated = true
			truncation.DroppedEdgeCount++
			continue
		}
		edges = append(edges, edge)
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
	if len(edges) > VisualizationMaxEdges {
		truncation.Truncated = true
		truncation.DroppedEdgeCount += len(edges) - VisualizationMaxEdges
		edges = edges[:VisualizationMaxEdges]
	}

	packet := VisualizationPacket{
		View:      b.view,
		Title:     b.title,
		Supported: true,
		Nodes:     nodes,
		Edges:     edges,
		Truth:     cloneTruthEnvelope(b.truth),
		Limits: VisualizationLimits{
			MaxNodes:  VisualizationMaxNodes,
			MaxEdges:  VisualizationMaxEdges,
			Ordering:  "stable_id",
			NodeCount: len(nodes),
			EdgeCount: len(edges),
		},
		Truncation: truncation,
	}
	if truncation.Truncated {
		packet.Limitations = appendVisualizationReason(packet.Limitations,
			"subgraph truncated to payload limits; some nodes or edges were dropped")
	}
	return packet
}

// UnsupportedVisualizationPacket returns an explicit unsupported packet that
// names why a subgraph could not be derived and recommends bounded next calls,
// rather than erroring opaquely. Truth is preserved when the source response
// supplied one.
func UnsupportedVisualizationPacket(
	view VisualizationView,
	truth *querycontract.TruthEnvelope,
	limitations []string,
	nextCalls []map[string]any,
) VisualizationPacket {
	if len(limitations) == 0 {
		limitations = []string{"no renderable subgraph could be derived from this response"}
	}
	if len(nextCalls) > VisualizationMaxNextCalls {
		nextCalls = nextCalls[:VisualizationMaxNextCalls:VisualizationMaxNextCalls]
		limitations = appendVisualizationReason(slices.Clone(limitations), VisualizationNextCallsTruncatedReason)
	}
	return VisualizationPacket{
		View:      VisualizationViewUnsupported,
		Supported: false,
		Nodes:     []VisualizationNode{},
		Edges:     []VisualizationEdge{},
		Truth:     cloneTruthEnvelope(truth),
		Limits: VisualizationLimits{
			MaxNodes: VisualizationMaxNodes,
			MaxEdges: VisualizationMaxEdges,
			Ordering: "stable_id",
		},
		Truncation:           VisualizationTruncation{},
		Limitations:          limitations,
		RecommendedNextCalls: nextCalls,
	}
}

// VisualizationNodeID derives a stable, opaque node ID from a kind plus the
// underlying identity parts. Equal identities always hash to the same ID, so
// node IDs are independent of iteration order.
func VisualizationNodeID(kind string, parts ...string) string {
	hash := sha1.New() // #nosec G401 -- non-cryptographic stable node ID digest for visualization identity, not a security primitive
	_, _ = fmt.Fprintf(hash, "%s\x00", kind)
	for _, part := range parts {
		_, _ = fmt.Fprintf(hash, "%s\x00", strings.TrimSpace(part))
	}
	return "viznode:" + hex.EncodeToString(hash.Sum(nil))[:16]
}

// VisualizationEdgeID derives a stable edge ID from its endpoints and label, so
// the same relationship between the same nodes always yields the same edge ID.
func VisualizationEdgeID(source, target, relationship string) string {
	hash := sha1.New() // #nosec G401 -- non-cryptographic stable edge ID digest for visualization identity, not a security primitive
	_, _ = fmt.Fprintf(hash, "%s\x00%s\x00%s\x00", source, target, strings.TrimSpace(relationship))
	return "vizedge:" + hex.EncodeToString(hash.Sum(nil))[:16]
}

// cloneTruthEnvelope and appendVisualizationReason are small, self-contained
// copies of querycontract/answer's CloneTruthEnvelope and the parent
// querycontract's AppendReason.
// They were duplicated for #6060, when this file lived beside root's
// originals and aliasing them would have pulled unrelated root files into
// the builder's compatibility surface. This package could now call those
// copies directly; the #6597 moves keep them so they change no code. Mirrors
// the registry family's package-local derefBool precedent (#6060).
func cloneTruthEnvelope(truth *querycontract.TruthEnvelope) *querycontract.TruthEnvelope {
	if truth == nil {
		return nil
	}
	cloned := *truth
	return &cloned
}

func appendVisualizationReason(reasons []string, reason string) []string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return reasons
	}
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}
