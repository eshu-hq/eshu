// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"sort"
)

// TargetLiveObjectBinder resolves the live objects that reach one
// cross-domain graph target (a CloudResource or DNSRecord) through the
// #12231 bridge edges.
type TargetLiveObjectBinder interface {
	BindTargetLiveObjects(ctx context.Context, targetLabel, uid string, limit int) (RepoBinding, error)
}

// targetBridge is one reverse bridge hop: live objects with sourceLabel reach
// the target through edge.
type targetBridge struct {
	edge        string
	sourceLabel string
}

// targetBridges is the closed table of exact reverse keys. The target writers
// set id = uid, so a resolved candidate id is the graph uid. Every other
// target label (static K8sResource manifests, Terraform, Argo CD, Flux,
// CloudFormation) has no exact key to a live object and binds nothing.
var targetBridges = map[string][]targetBridge{
	"CloudResource": {
		{edge: "BACKED_BY", sourceLabel: labelNode},
		{edge: "BACKED_BY", sourceLabel: labelPVC},
		{edge: "EXPOSED_VIA", sourceLabel: labelService},
		{edge: "EXPOSED_VIA", sourceLabel: labelIngress},
		{edge: "EXPOSED_VIA", sourceLabel: labelGatewayRoute},
		{edge: "READS_REMOTE_SECRET", sourceLabel: labelExternalSecret},
	},
	"DNSRecord": {
		{edge: "EXPOSED_VIA", sourceLabel: labelService},
		{edge: "EXPOSED_VIA", sourceLabel: labelIngress},
		{edge: "EXPOSED_VIA", sourceLabel: labelGatewayRoute},
	},
}

// TargetBindingCypherFor returns one statement per bridge of targetLabel:
// a uid seek on the target, one typed reverse hop, and a label-restricted
// live source. It returns nil for a label with no exact live key.
func TargetBindingCypherFor(targetLabel string) []string {
	bridges := targetBridges[targetLabel]
	out := make([]string, 0, len(bridges))
	for _, b := range bridges {
		out = append(out, fmt.Sprintf(`MATCH (t:%s {uid: $uid})<-[:%s]-(k:%s)
RETURN DISTINCT k.cluster_id AS cluster_id, k.uid AS uid
ORDER BY cluster_id, uid
LIMIT $limit`, targetLabel, b.edge, b.sourceLabel))
	}
	return out
}

// keyedTargetLabel returns the first label with an exact live key.
func keyedTargetLabel(labels []string) string {
	for _, l := range labels {
		if _, ok := targetBridges[l]; ok {
			return l
		}
	}
	return ""
}

// BindTargetLiveObjects resolves the live object keys that reach the
// targetLabel {uid: uid} node through its bridges, bounded by limit.
func (g GraphTopologyReader) BindTargetLiveObjects(ctx context.Context, targetLabel, uid string, limit int) (RepoBinding, error) {
	if g.Graph == nil {
		return RepoBinding{}, errTopologyGraphUnconfigured
	}
	seen := map[ObjectKey]struct{}{}
	var keys []ObjectKey
	truncated := false
	for _, stmt := range TargetBindingCypherFor(targetLabel) {
		rows, err := g.Graph.Run(ctx, stmt, map[string]any{"uid": uid, "limit": limit + 1})
		if err != nil {
			return RepoBinding{}, fmt.Errorf("bind %s live kubernetes objects: %w", targetLabel, err)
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

// ForGraphTarget returns the live objects that reach a resolved graph node
// with labels and uid, visible under grant. A node with no keyed label
// reports LiveSectionNoBinding without a read. Errors follow ForRepository.
func (e LiveEnricher) ForGraphTarget(ctx context.Context, labels []string, uid string, grant ResourceGrant) (LiveSection, error) {
	if e.Store == nil || e.TargetBinder == nil {
		return newLiveSection(LiveSectionUnavailable), nil
	}
	label := keyedTargetLabel(labels)
	if label == "" || uid == "" {
		return newLiveSection(LiveSectionNoBinding), nil
	}
	if grant.empty() {
		return newLiveSection(LiveSectionNotGranted), nil
	}
	binding, err := e.TargetBinder.BindTargetLiveObjects(ctx, label, uid, RepoBindingMaxObjects)
	if err != nil {
		return newLiveSection(LiveSectionReadFailed), fmt.Errorf("bind live kubernetes objects for %s: %w", label, err)
	}
	return e.lookupBound(ctx, binding, grant)
}
