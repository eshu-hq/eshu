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
}

// TopologyRead is one anchor's granted neighborhood.
type TopologyRead struct {
	// Neighbors holds up to perHopLimit granted neighbors per hop, in
	// hop-table order then neighbor id.
	Neighbors []TopologyNeighbor
	// Withheld sums, per section, each hop's exact count of distinct
	// neighbors the grant withholds.
	Withheld map[string]int
}

// TopologyReader reads the bounded live Kubernetes graph neighborhood.
type TopologyReader interface {
	// ReadTopology reads the node anchorLabel {uid: uid}. The grant applies
	// inside each statement, before its perHopLimit.
	ReadTopology(ctx context.Context, anchorLabel, uid string, grant ResourceGrant, perHopLimit int) (TopologyRead, error)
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
func (g GraphTopologyReader) ReadTopology(ctx context.Context, anchorLabel, uid string, grant ResourceGrant, perHopLimit int) (TopologyRead, error) {
	read := TopologyRead{Withheld: map[string]int{}}
	if g.Graph == nil {
		return read, errTopologyGraphUnconfigured
	}
	hops, ok := topologyHops[anchorLabel]
	if !ok {
		return read, nil
	}
	statements := TopologyCypherFor(anchorLabel)
	for i, h := range hops {
		rows, err := g.Graph.Run(ctx, statements[i], TopologyGrantParams(grant, map[string]any{"uid": uid, "limit": perHopLimit}))
		if err != nil {
			return TopologyRead{}, fmt.Errorf("read kubernetes topology %s %s: %w", anchorLabel, strings.Join(h.path, ">"), err)
		}
		for _, row := range rows {
			read.Withheld[h.section] += intValue(row["withheld"])
			read.Neighbors = append(read.Neighbors, hopNeighbors(h, row["neighbors"])...)
		}
	}
	return read, nil
}

// hopNeighbors decodes one hop's collected neighbor maps, sorted by id.
func hopNeighbors(h topologyHop, value any) []TopologyNeighbor {
	items, _ := value.([]any)
	out := make([]TopologyNeighbor, 0, len(items))
	for _, item := range items {
		row, _ := item.(map[string]any)
		n := TopologyNeighbor{
			Section: h.section, Path: h.path,
			ID: str(row["neighbor_id"]), Label: str(row["neighbor_label"]),
			Name: str(row["name"]), Namespace: str(row["namespace"]), ClusterID: str(row["cluster_id"]),
			ResourceType: str(row["resource_type"]), EvidenceSource: str(row["evidence_source"]),
			ResolutionMethod: str(row["resolution_method"]),
		}
		if n.ID != "" {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// repoBindingAppsCypher reads the GitOps applications that deploy one
// repository, anchored on the Repository id constraint.
const repoBindingAppsCypher = `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(app:KubernetesGitOpsApplication)
WHERE $all_scopes OR coalesce(app.scope_id, '') IN $grant_ids
RETURN DISTINCT app.cluster_id AS cluster_id, app.uid AS uid
ORDER BY cluster_id, uid
LIMIT $limit`

// repoBindingWorkloadsCypher reads the live workloads those applications
// sync. It is a separate statement, not a UNION, so a backend that drops a
// UNION branch cannot silently lose half the binding. KubernetesWorkload
// carries no scope_id, so the grant binds the SYNCS_RESOURCE edge's.
const repoBindingWorkloadsCypher = `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[s:SYNCS_RESOURCE]->(w:KubernetesWorkload)
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT w.cluster_id AS cluster_id, w.uid AS uid
ORDER BY cluster_id, uid
LIMIT $limit`

// RepoBindingCypher returns the binding statements for the PROFILE proof.
func RepoBindingCypher() []string {
	return []string{repoBindingAppsCypher, repoBindingWorkloadsCypher}
}

// BindRepoLiveObjects resolves the live object keys one repository deploys
// through KubernetesGitOpsApplication-[:DEPLOYS_FROM]->Repository and the
// application's SYNCS_RESOURCE workloads, bounded by limit. A grant that does
// not include repoID reads nothing and returns NotGranted, so the binding's
// size never discloses an ungranted repository. Otherwise the grant applies
// inside both statements, before their LIMIT, so objects in clusters outside
// the grant neither evict granted ones nor mark the binding truncated.
func (g GraphTopologyReader) BindRepoLiveObjects(ctx context.Context, repoID string, grant ResourceGrant, limit int) (RepoBinding, error) {
	if g.Graph == nil {
		return RepoBinding{}, errTopologyGraphUnconfigured
	}
	if !grant.allowsID(repoID) {
		return RepoBinding{NotGranted: true}, nil
	}
	return g.bind(ctx, RepoBindingCypher(), TopologyGrantParams(grant, map[string]any{"repo_id": repoID}), limit, "bind repository live kubernetes objects")
}

// bind runs each binding statement with params and limit+1 rows, then merges,
// deduplicates and bounds the keys.
func (g GraphTopologyReader) bind(ctx context.Context, statements []string, params map[string]any, limit int, op string) (RepoBinding, error) {
	params["limit"] = limit + 1
	seen := map[ObjectKey]struct{}{}
	var keys []ObjectKey
	truncated := false
	for _, stmt := range statements {
		rows, err := g.Graph.Run(ctx, stmt, params)
		if err != nil {
			return RepoBinding{}, fmt.Errorf("%s: %w", op, err)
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

// intValue reads a graph count, which the Bolt driver returns as int64.
func intValue(v any) int {
	switch t := v.(type) {
	case int64:
		return int(t)
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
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
