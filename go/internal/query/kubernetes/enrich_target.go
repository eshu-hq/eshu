// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
)

// TargetLiveObjectBinder resolves the live objects that reach one
// cross-domain graph target (a CloudResource or DNSRecord) through the
// #12231 bridge edges.
type TargetLiveObjectBinder interface {
	BindTargetLiveObjects(ctx context.Context, targetLabel, uid string, grant ResourceGrant, limit int) (RepoBinding, error)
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
// live source whose scope_id the grant binds before ORDER BY ... LIMIT. Every
// bridge source label is a topology node that carries scope_id. It returns
// nil for a label with no exact live key.
func TargetBindingCypherFor(targetLabel string) []string {
	bridges := targetBridges[targetLabel]
	out := make([]string, 0, len(bridges))
	for _, b := range bridges {
		out = append(out, fmt.Sprintf(`MATCH (t:%s {uid: $uid})<-[:%s]-(k:%s)
WHERE $all_scopes OR coalesce(k.scope_id, '') IN $grant_ids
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
// targetLabel {uid: uid} node through its bridges, bounded by limit. The
// grant applies inside each statement, so objects in clusters outside it
// neither evict granted ones nor mark the binding truncated. An empty grant
// reads nothing and returns NotGranted.
func (g GraphTopologyReader) BindTargetLiveObjects(ctx context.Context, targetLabel, uid string, grant ResourceGrant, limit int) (RepoBinding, error) {
	if g.Graph == nil {
		return RepoBinding{}, errTopologyGraphUnconfigured
	}
	if grant.empty() {
		return RepoBinding{NotGranted: true}, nil
	}
	return g.bind(ctx, TargetBindingCypherFor(targetLabel), TopologyGrantParams(grant, map[string]any{"uid": uid}), limit,
		"bind "+targetLabel+" live kubernetes objects")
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
	binding, err := e.TargetBinder.BindTargetLiveObjects(ctx, label, uid, grant, RepoBindingMaxObjects)
	if err != nil {
		return newLiveSection(LiveSectionReadFailed), fmt.Errorf("bind live kubernetes objects for %s: %w", label, err)
	}
	return e.lookupBound(ctx, binding, grant)
}
