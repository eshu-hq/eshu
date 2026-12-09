// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// errTopologyGraphUnconfigured reports a graph reader built without a graph.
var errTopologyGraphUnconfigured = errors.New("kubernetes topology graph reader is required")

// TopologyNeighbor is one bounded neighborhood hop with its provenance.
type TopologyNeighbor struct {
	Section string `json:"-"`
	// Path is the edge types from the anchor to the neighbor; a leading "~"
	// marks an inbound edge.
	Path             []string `json:"path"`
	Label            string   `json:"label"`
	ID               string   `json:"id"`
	Name             string   `json:"name,omitempty"`
	Namespace        string   `json:"namespace,omitempty"`
	ClusterID        string   `json:"cluster_id,omitempty"`
	ResourceType     string   `json:"resource_type,omitempty"`
	EvidenceSource   string   `json:"evidence_source"`
	ResolutionMethod string   `json:"resolution_method"`
	// ScopeID and RepoID drive the grant filter and are never serialized.
	ScopeID string `json:"-"`
	RepoID  string `json:"-"`
}

// TopologyReader reads the bounded live Kubernetes graph neighborhood.
type TopologyReader interface {
	// ReadTopology returns up to perHopLimit neighbors per hop for the node
	// anchorLabel {uid: uid}, in hop-table order then neighbor id.
	ReadTopology(ctx context.Context, anchorLabel, uid string, perHopLimit int) ([]TopologyNeighbor, error)
}

// GraphTopologyReader implements TopologyReader and RepoLiveObjectBinder
// over the canonical graph (#12231's materialized topology).
type GraphTopologyReader struct {
	Graph querycontract.GraphQuery
}

// NewGraphReaders returns the repo binder and topology reader over graph, or
// two nil interfaces when graph is nil, so the handler answers 503 rather than
// failing each read.
func NewGraphReaders(graph querycontract.GraphQuery) (RepoLiveObjectBinder, TopologyReader) {
	if graph == nil {
		return nil, nil
	}
	reader := GraphTopologyReader{Graph: graph}
	return reader, reader
}

// ReadTopology runs one uid-anchored statement per hop of anchorLabel.
func (g GraphTopologyReader) ReadTopology(ctx context.Context, anchorLabel, uid string, perHopLimit int) ([]TopologyNeighbor, error) {
	if g.Graph == nil {
		return nil, errTopologyGraphUnconfigured
	}
	hops, ok := topologyHops[anchorLabel]
	if !ok {
		return nil, nil
	}
	statements := TopologyCypherFor(anchorLabel)
	var out []TopologyNeighbor
	for i, h := range hops {
		rows, err := g.Graph.Run(ctx, statements[i], map[string]any{"uid": uid, "limit": perHopLimit})
		if err != nil {
			return nil, fmt.Errorf("read kubernetes topology %s %s: %w", anchorLabel, strings.Join(h.path, ">"), err)
		}
		for _, row := range rows {
			n := TopologyNeighbor{
				Section: h.section, Path: h.path,
				ID: str(row["neighbor_id"]), Label: str(row["neighbor_label"]),
				Name: str(row["name"]), Namespace: str(row["namespace"]), ClusterID: str(row["cluster_id"]),
				ResourceType: str(row["resource_type"]), ScopeID: str(row["scope_id"]), RepoID: str(row["repo_id"]),
				EvidenceSource: str(row["evidence_source"]), ResolutionMethod: str(row["resolution_method"]),
			}
			if n.ID == "" {
				continue
			}
			out = append(out, n)
		}
	}
	return out, nil
}

// repoBindingAppsCypher reads the GitOps applications that deploy one
// repository, anchored on the Repository id constraint.
const repoBindingAppsCypher = `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(app:KubernetesGitOpsApplication)
RETURN DISTINCT app.cluster_id AS cluster_id, app.uid AS uid
ORDER BY cluster_id, uid
LIMIT $limit`

// repoBindingWorkloadsCypher reads the live workloads those applications
// sync. It is a separate statement, not a UNION, so a backend that drops a
// UNION branch cannot silently lose half the binding.
const repoBindingWorkloadsCypher = `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)
RETURN DISTINCT w.cluster_id AS cluster_id, w.uid AS uid
ORDER BY cluster_id, uid
LIMIT $limit`

// RepoBindingCypher returns the binding statements for the PROFILE proof.
func RepoBindingCypher() []string {
	return []string{repoBindingAppsCypher, repoBindingWorkloadsCypher}
}

// BindRepoLiveObjects resolves the live object keys one repository deploys
// through KubernetesGitOpsApplication-[:DEPLOYS_FROM]->Repository and the
// application's SYNCS_RESOURCE workloads, bounded by limit.
func (g GraphTopologyReader) BindRepoLiveObjects(ctx context.Context, repoID string, limit int) (RepoBinding, error) {
	if g.Graph == nil {
		return RepoBinding{}, errTopologyGraphUnconfigured
	}
	seen := map[ObjectKey]struct{}{}
	var keys []ObjectKey
	truncated := false
	for _, stmt := range RepoBindingCypher() {
		rows, err := g.Graph.Run(ctx, stmt, map[string]any{"repo_id": repoID, "limit": limit + 1})
		if err != nil {
			return RepoBinding{}, fmt.Errorf("bind repository live kubernetes objects: %w", err)
		}
		if len(rows) > limit {
			truncated = true
		}
		for _, row := range rows {
			k := ObjectKey{ClusterID: str(row["cluster_id"]), ObjectID: str(row["uid"])}
			if k.ClusterID == "" || k.ObjectID == "" {
				continue
			}
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].ClusterID != keys[j].ClusterID {
			return keys[i].ClusterID < keys[j].ClusterID
		}
		return keys[i].ObjectID < keys[j].ObjectID
	})
	if len(keys) > limit {
		keys, truncated = keys[:limit], true
	}
	return RepoBinding{Keys: keys, Truncated: truncated}, nil
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}
