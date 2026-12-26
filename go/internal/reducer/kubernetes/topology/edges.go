// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"maps"
	"slices"
	"sort"
)

// edgeResolver turns one generation's relationships and name references into
// edge rows. Every edge connects two objects observed in the same
// generation: a name that matches no object is skipped as unresolved, and a
// name two objects claim is skipped as ambiguous, so no edge is guessed.
type edgeResolver struct {
	b       *builder
	skipped map[string]int
	byName  map[string]map[nsName][]string
	edges   map[edgeKey]map[string]any
}

type edgeKey struct{ relType, source, target string }

func newEdgeResolver(b *builder, skipped map[string]int) *edgeResolver {
	r := &edgeResolver{b: b, skipped: skipped, byName: map[string]map[nsName][]string{}, edges: map[edgeKey]map[string]any{}}
	for _, label := range []string{serviceLabel, nodeLabel, pvcLabel, secretLabel} {
		index := map[nsName][]string{}
		for _, uid := range slices.Sorted(maps.Keys(b.nodes[label])) {
			row := b.nodes[label][uid].row
			namespace, _ := row["namespace"].(string)
			name, _ := row["name"].(string)
			if name == "" {
				continue
			}
			key := nsName{namespace, name}
			index[key] = append(index[key], uid)
		}
		r.byName[label] = index
	}
	return r
}

// resolve returns the sorted, deduplicated edge rows. Collector relationship
// facts are applied first, so when a name reference reaches the same edge the
// relationship's resolution method is the one kept.
func (r *edgeResolver) resolve() []map[string]any {
	r.applyRelationships()
	r.applyWorkloadRefs()
	r.applyRouteRefs(ingressLabel, r.b.ingresses, resolutionIngressBackend)
	r.applyRouteRefs(gatewayRouteLabel, r.b.routes, resolutionRouteBackendRef)
	r.applyTargets()
	r.applyArgoSyncs()

	keys := make([]edgeKey, 0, len(r.edges))
	for key := range r.edges {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].relType != keys[j].relType {
			return keys[i].relType < keys[j].relType
		}
		if keys[i].source != keys[j].source {
			return keys[i].source < keys[j].source
		}
		return keys[i].target < keys[j].target
	})
	out := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		out = append(out, r.edges[key])
	}
	return out
}

func (r *edgeResolver) applyRelationships() {
	rels := append([]relationship(nil), r.b.relationships...)
	sort.Slice(rels, func(i, j int) bool {
		if rels[i].kind != rels[j].kind {
			return rels[i].kind < rels[j].kind
		}
		if rels[i].from != rels[j].from {
			return rels[i].from < rels[j].from
		}
		return rels[i].to < rels[j].to
	})
	for _, rel := range rels {
		switch rel.kind {
		case resolutionOwnerReference:
			// owner_reference runs owned -> owner; the edge runs owner -> owned.
			if r.isWorkload(rel.to) && r.isWorkload(rel.from) {
				r.add(relOwnsWorkload, workloadLabel, rel.to, workloadLabel, rel.from, resolutionOwnerReference)
				continue
			}
		case resolutionSelectorMatch:
			if r.isNode(serviceLabel, rel.from) && r.isWorkload(rel.to) {
				r.add(relSelectsPod, serviceLabel, rel.from, workloadLabel, rel.to, resolutionSelectorMatch)
				continue
			}
		case resolutionIngressToSvc:
			if r.isNode(ingressLabel, rel.from) && r.isNode(serviceLabel, rel.to) {
				r.add(relRoutesToService, ingressLabel, rel.from, serviceLabel, rel.to, resolutionIngressToSvc)
				continue
			}
		default:
			continue
		}
		r.skipped[skipEndpointMissing]++
	}
}

func (r *edgeResolver) applyWorkloadRefs() {
	for _, uid := range slices.Sorted(maps.Keys(r.b.workloads)) {
		refs := r.b.workloads[uid]
		if refs.nodeName != "" {
			r.addByName(relScheduledOn, workloadLabel, uid, nodeLabel, nsName{"", refs.nodeName}, resolutionNodeName)
		}
		for _, name := range refs.pvcRefs {
			r.addByName(relMountsPVC, workloadLabel, uid, pvcLabel, nsName{refs.namespace, name}, resolutionPVCRef)
		}
		for _, name := range refs.secretRefs {
			r.addByName(relUsesSecretRef, workloadLabel, uid, secretLabel, nsName{refs.namespace, name}, resolutionSecretRef)
		}
	}
}

func (r *edgeResolver) applyRouteRefs(label string, refsByUID map[string]routeRefs, method string) {
	for _, uid := range slices.Sorted(maps.Keys(refsByUID)) {
		refs := refsByUID[uid]
		for _, backend := range refs.backends {
			r.addByName(relRoutesToService, label, uid, serviceLabel, backend, method)
		}
		for _, name := range refs.tlsSecrets {
			if refs.tlsNamespace == "" {
				r.skipped[skipAmbiguous]++
				continue
			}
			r.addByName(relUsesSecretRef, label, uid, secretLabel, nsName{refs.tlsNamespace, name}, resolutionTLSSecret)
		}
	}
}

func (r *edgeResolver) applyTargets() {
	for _, uid := range slices.Sorted(maps.Keys(r.b.targets)) {
		r.addByName(relMaterializesSecret, externalSecretLabel, uid, secretLabel, r.b.targets[uid], resolutionTargetSecret)
	}
}

func (r *edgeResolver) addByName(relType, sourceLabel, sourceUID, targetLabel string, target nsName, method string) {
	uids := r.byName[targetLabel][target]
	switch len(uids) {
	case 0:
		r.skipped[skipUnresolved]++
	case 1:
		r.add(relType, sourceLabel, sourceUID, targetLabel, uids[0], method)
	default:
		r.skipped[skipAmbiguous]++
	}
}

func (r *edgeResolver) add(relType, sourceLabel, sourceUID, targetLabel, targetUID, method string) {
	key := edgeKey{relType, sourceUID, targetUID}
	if _, ok := r.edges[key]; ok {
		return
	}
	r.edges[key] = map[string]any{
		"relationship_type": relType,
		"source_label":      sourceLabel,
		"target_label":      targetLabel,
		"source_uid":        sourceUID,
		"target_uid":        targetUID,
		"resolution_method": method,
		"cluster_id":        r.clusterOf(sourceLabel, sourceUID),
	}
}

func (r *edgeResolver) isWorkload(uid string) bool {
	_, ok := r.b.workloads[uid]
	return ok
}

func (r *edgeResolver) isNode(label, uid string) bool {
	_, ok := r.b.nodes[label][uid]
	return ok
}

func (r *edgeResolver) clusterOf(label, uid string) any {
	if label == workloadLabel {
		return optionalString(r.b.workloads[uid].cluster)
	}
	cluster, _ := r.b.nodes[label][uid].row["cluster_id"].(string)
	return optionalString(cluster)
}
