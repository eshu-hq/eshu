// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package topology materializes the kubernetes_topology_materialization
// reducer domain (#12231). It projects one cluster generation's live
// Kubernetes objects into canonical graph nodes (KubernetesService,
// KubernetesIngress, KubernetesNode, KubernetesPVC, KubernetesSecret,
// KubernetesExternalSecret, KubernetesGatewayRoute, and
// KubernetesGitOpsApplication) and resolves the intra-cluster edges between
// them and the existing KubernetesWorkload nodes: OWNS_WORKLOAD,
// SELECTS_POD, ROUTES_TO_SERVICE, SCHEDULED_ON, MOUNTS_PVC, USES_SECRET_REF,
// and MATERIALIZES_SECRET.
//
// [Build] is pure. It decodes facts through the schemadecode seam, keeps the
// latest observation per uid, and resolves edges two ways. Collector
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
// [Handler] waits for the canonical-nodes-committed phase of the
// KubernetesWorkload keyspace, so edges never resolve against uncommitted
// workload nodes. It then writes nodes, then edges, then retracts. A
// complete snapshot (payload reconcile_complete with cluster_id, and no
// quarantined fact) retracts stale edges and nodes cluster-wide. Any other
// snapshot retracts stale edges only from the sources it observed and keeps
// every node. Retracts run after the writes, so a failure never removes
// current truth.
//
// The package never imports the graph backend. The [Writer] port is
// implemented by storage/cypher/kubernetes/topology.GraphWriter, and
// TestLabelsMatchWriterVocabulary holds the label and edge vocabulary in
// lockstep with it.
package topology
