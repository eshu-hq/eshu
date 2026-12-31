// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package topology materializes the kubernetes_topology_materialization
// reducer domain (#12231, #13458, #13461). It projects one cluster
// generation's live Kubernetes objects into canonical graph nodes
// (KubernetesService, KubernetesIngress, KubernetesNode, KubernetesPVC,
// KubernetesSecret, KubernetesExternalSecret, KubernetesGatewayRoute,
// KubernetesGitOpsApplication, and KubernetesCrossplaneResource) and resolves
// the intra-cluster edges between them and the existing KubernetesWorkload
// nodes: OWNS_WORKLOAD, SELECTS_POD, ROUTES_TO_SERVICE, SCHEDULED_ON,
// MOUNTS_PVC, USES_SECRET_REF, and MATERIALIZES_SECRET.
//
// [ResolveBridges] adds the cross-domain and cross-cluster bridges through
// [CrossScopeLookup]: Node, PVC, and dynamic CrossplaneResource BACKED_BY an
// AWS CloudResource (EC2, EBS/EFS, or exact AWS ARN correlation anchor);
// Ingress, Service, and GatewayRoute EXPOSED_VIA a
// load-balancer CloudResource or DNSRecord; ExternalSecret
// READS_REMOTE_SECRET a Secrets Manager or SSM CloudResource;
// GitOpsApplication DEPLOYS_FROM one or more Repository nodes (supporting
// multi-source applications); Argo CD Application SYNCS_RESOURCE a
// KubernetesWorkload (unified across single-cluster and hub-and-spoke
// topologies via cross-scope active GitOps application lookup with
// region-suffixed destination-name, server-to-cluster, compound label, and
// cluster-suffix affinity checks, allowing cross-cluster instance-label binds
// only when the external application is affirmatively pinned to the workload
// cluster); and KubernetesWorkload BINDS_LIVE_WORKLOAD a WorkloadInstance
// across the syncing application's resolved repositories (disambiguated by
// bound namespace environment, then workload cluster_id). A bounded
// environment-indexed exact-name fallback runs when the syncing application's
// resolved repository pool has zero WorkloadInstance candidates for the
// workload's exact name (including synced apps with no ingested repos) or when
// a GitOps-tracked workload has no ambiguous sync conflict and no live
// SYNCS_RESOURCE edge (such as an unavailable split-hub collector), failing
// closed whenever 0 or >1 candidates match and requiring exact cluster or
// bound namespace match for unsynced instance-label workloads.
// ApplicationSets and unrendered Go template specs ({{...}}) are excluded from
// KubernetesGitOpsApplication graph node materialization. Each bridge fails
// closed: zero candidates skip as unresolved and more than one as ambiguous. The Crossplane
// AWS bridge also counts each exact ARN anchor as linked, unresolved, or
// ambiguous in Bridges.CrossplaneAWSOutcomes, which the handler emits as
// eshu_dp_kubernetes_topology_crossplane_aws_bridge_total. Bare IP
// literals in a status load-balancer list are ignored, since no balancer DNS
// name or alias target is an IP. A hostname that several DNS records share
// (split-horizon private and public zones) binds each record only when they
// all point at one comparable target. A GatewayRoute with no balancer
// hostname of its own is EXPOSED_VIA the one in-scope ELB its bound DNS
// records all alias, and only when the cluster's AWS scope is known.
//
// [Build] is pure. It decodes facts through the schemadecode seam, keeps the
// latest observation per object (later observed_at, then fact id) for node
// rows and for every per-object reference set (ingress and route backends,
// ExternalSecret targets, Argo applications, pod templates, namespace
// environments, PersistentVolumes), so the snapshot never depends on load
// order, and resolves edges two ways. Collector
// relationship facts (owner_reference, selector_match, ingress_to_service)
// need both endpoints observed in the same generation. Name references
// (nodeName, pvc and secret refs, ingress and route backends, TLS secret
// names, ExternalSecret targets) resolve within the object's namespace
// through a (namespace, name) index built from the same generation: a name
// with no match is skipped as unresolved, and a name two objects claim is
// skipped as ambiguous. No edge is ever guessed. Secret nodes carry metadata
// only, and GitOps repository URLs pass through
// [objects.StripURLCredentials], which drops any URL that may still hold a
// credential.
//
// The same bridge resolution also derives Bridges.Ownership (#13488, #13679):
// the owning repository of each local GitOps application (deploys_from) and
// each bound or synced workload (binds_live_workload whenever
// BINDS_LIVE_WORKLOAD uniquely resolves a WorkloadInstance repository,
// including environment-indexed fallback bindings and unsynced split-hub
// spokes, else gitops_deploys_from from its syncing application's single
// resolved repository). An application with an ambiguous source key (two or
// more repositories for one canonical URL) or more than one resolved
// repository fails closed with no row, unless the workload binding uniquely
// disambiguates it; an unresolved external source key is tolerated. Nothing
// propagates through OWNS_WORKLOAD. The handler persists the rows through
// OwnershipWriter into kubernetes_live_object_ownership_current (and
// kubernetes_live_objects_current.owning_repo_id) after the bridge retracts.
//
// [Handler] waits for the canonical-nodes-committed phase of the
// KubernetesWorkload keyspace, so edges never resolve against uncommitted
// workload nodes. It resolves the bridges before any write, then writes
// nodes, edges, and bridges, then retracts. A
// complete snapshot (payload reconcile_complete with cluster_id, and no
// quarantined fact) retracts stale edges and nodes cluster-wide. When Writer
// also implements [AbsentNodeRetractor] (assuming a 1:1 scope-to-cluster_id
// mapping for EvidenceSource), any reconcile_complete snapshot retracts absent
// nodes by desired uid set per label whose source fact kind had zero
// quarantined facts, superseding RetractStaleKubernetesTopologyNodes on
// complete snapshots and covering same-generation reopens and isolated kind
// quarantines (reporting reconciliation="per_label" when quarantined facts
// protect a subset of labels). On a partial cluster snapshot carrying
// cluster_id (without reconcile_complete), AbsentNodeRetractor may retract
// absent KubernetesGitOpsApplication nodes strictly when at least one concrete
// application was built, zero GitOps or warning facts were quarantined, and
// every kubernetes_live.warning fact in the generation is proven non-GitOps
// (invalid_owner_reference or allowlisted Crossplane scopes), reporting
// reconciliation="per_label" while keeping stale-edge retraction observed-only
// and ownership pruning disabled. Any other partial snapshot retracts stale
// edges only from the sources it observed and keeps every node. Retracts run
// after the writes, so a failure never removes current truth. Bridges retract
// by desired set per observed source, plus a cluster-wide prior-generation
// sweep on a complete snapshot.
//
// The package never imports the graph backend. The [Writer] port is
// implemented by storage/cypher/kubernetes/topology.GraphWriter, and
// TestLabelsMatchWriterVocabulary holds the label and edge vocabulary in
// lockstep with it.
package topology
