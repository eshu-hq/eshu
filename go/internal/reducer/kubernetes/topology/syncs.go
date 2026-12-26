// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/environment"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

const (
	argoTrackingAnnotation = "argocd.argoproj.io/tracking-id"
	argoInstanceLabel      = "app.kubernetes.io/instance"
)

var relSyncsResource = string(edgetype.SyncsResource)

// argoAppRef is the Argo CD application a live workload names. namespace is
// set only in apps-in-any-namespace mode, where the reference reads
// <namespace>_<application>.
type argoAppRef struct{ namespace, name, method string }

// argoAppRefFrom reads the workload's Argo CD application reference. The
// tracking annotation (<app>:<group>/<kind>:<ns>/<name>) wins; the
// app.kubernetes.io/instance label (annotation or label) is the fallback Argo
// CD's label tracking mode writes. Argo application names are DNS-1123
// subdomains, which never contain "_", so the namespace split is exact.
func argoAppRefFrom(annotations, labels map[string]string) argoAppRef {
	if raw := strings.TrimSpace(annotations[argoTrackingAnnotation]); raw != "" {
		if app, _, found := strings.Cut(raw, ":"); found {
			return splitArgoApp(app, resolutionArgoTracking)
		}
	}
	for _, source := range []map[string]string{annotations, labels} {
		if raw := strings.TrimSpace(source[argoInstanceLabel]); raw != "" {
			return splitArgoApp(raw, resolutionArgoInstance)
		}
	}
	return argoAppRef{}
}

func splitArgoApp(raw, method string) argoAppRef {
	raw = strings.TrimSpace(raw)
	if namespace, name, found := strings.Cut(raw, "_"); found {
		return argoAppRef{namespace: strings.TrimSpace(namespace), name: strings.TrimSpace(name), method: method}
	}
	return argoAppRef{name: raw, method: method}
}

// isArgoApplicationGVR reports whether gvr is an Argo CD Application. An
// ApplicationSet is a generator, not the application a resource syncs from.
func isArgoApplicationGVR(gvr string) bool {
	return strings.HasPrefix(gvr, "argoproj.io/") && strings.HasSuffix(gvr, "/applications")
}

// applyArgoSyncs links each Argo CD Application to the live workloads that
// name it. Exactly one Application in the workload's cluster must match the
// name (and namespace, when the reference carries one); none is unresolved
// and several are ambiguous, so no edge is guessed.
func (r *edgeResolver) applyArgoSyncs() {
	type appKey struct{ cluster, namespace, name string }
	byName := map[appKey][]string{}
	for _, uid := range slices.Sorted(maps.Keys(r.b.argoApps)) {
		row := r.b.nodes[gitOpsApplicationLabel][uid].row
		cluster, _ := row["cluster_id"].(string)
		namespace, _ := row["namespace"].(string)
		name, _ := row["name"].(string)
		if name == "" {
			continue
		}
		byName[appKey{cluster, "", name}] = append(byName[appKey{cluster, "", name}], uid)
		byName[appKey{cluster, namespace, name}] = append(byName[appKey{cluster, namespace, name}], uid)
	}
	for _, workloadUID := range slices.Sorted(maps.Keys(r.b.workloads)) {
		refs := r.b.workloads[workloadUID]
		if refs.argo.name == "" {
			continue
		}
		matches := byName[appKey{refs.cluster, refs.argo.namespace, refs.argo.name}]
		switch len(matches) {
		case 0:
			r.skipped[skipUnresolved]++
		case 1:
			r.add(relSyncsResource, gitOpsApplicationLabel, matches[0], workloadLabel, workloadUID, refs.argo.method)
		default:
			r.skipped[skipAmbiguous]++
		}
	}
}

// addNamespace records the alias-recognized environment a namespace label
// binds. An unbound namespace records nothing, so no environment is invented.
func (b *builder) addNamespace(env facts.Envelope) error {
	ns, err := schemadecode.DecodeKubernetesLiveNamespace(env)
	if err != nil {
		return err
	}
	name := deref(ns.Namespace)
	if name == "" {
		return nil
	}
	// The latest observation of the namespace wins, bound or not, so a
	// newer fact that drops the environment label unbinds it.
	nsKey, key := nsName{deref(ns.ClusterID), name}, orderKey(env)
	if prior, ok := b.namespaceSeen[nsKey]; ok && prior.orderKey >= key {
		return nil
	}
	canonical, _ := environment.FromNamespaceLabels(ns.Labels)
	b.namespaceSeen[nsKey] = keyedNamespaceEnv{env: canonical, orderKey: key}
	return nil
}

// BridgeInputs is the per-generation identity the cross-domain bridge
// resolver needs beyond the node rows.
type BridgeInputs struct {
	// Workloads are the live workloads observed this generation, by uid.
	Workloads []WorkloadIdentity
	// NamespaceEnvironments maps (cluster, namespace) to the canonical
	// environment its labels bind. Unbound namespaces are absent.
	NamespaceEnvironments map[ClusterNamespace]string
}

// ClusterNamespace is one namespace within one cluster.
type ClusterNamespace struct{ ClusterID, Namespace string }

// WorkloadIdentity is the identity of one live workload.
type WorkloadIdentity struct {
	UID, ClusterID, Namespace, Name string
}

func (b *builder) bridgeInputs() BridgeInputs {
	out := BridgeInputs{NamespaceEnvironments: map[ClusterNamespace]string{}}
	for key, env := range b.namespaceEnvs {
		out.NamespaceEnvironments[ClusterNamespace{key.namespace, key.name}] = env
	}
	for _, uid := range slices.Sorted(maps.Keys(b.workloads)) {
		refs := b.workloads[uid]
		out.Workloads = append(out.Workloads, WorkloadIdentity{
			UID: uid, ClusterID: refs.cluster, Namespace: refs.namespace, Name: refs.name,
		})
	}
	return out
}
