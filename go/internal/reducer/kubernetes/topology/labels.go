// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import "github.com/eshu-hq/eshu/go/internal/graph/edgetype"

// EvidenceSource stamps every node and edge this domain owns. It equals the
// storage writer's topology.EvidenceSource; TestEvidenceSourceMatchesWriter
// holds the two in lockstep.
const EvidenceSource = "reducer/kubernetes-topology"

// Graph labels the domain writes or matches. They equal the storage writer's
// closed vocabulary; TestLabelsMatchWriterVocabulary holds them in lockstep.
const (
	workloadLabel           = "KubernetesWorkload"
	serviceLabel            = "KubernetesService"
	ingressLabel            = "KubernetesIngress"
	nodeLabel               = "KubernetesNode"
	pvcLabel                = "KubernetesPVC"
	secretLabel             = "KubernetesSecret"         // #nosec G101 -- graph node-label constant, not a credential
	externalSecretLabel     = "KubernetesExternalSecret" // #nosec G101 -- graph node-label constant, not a credential
	gatewayRouteLabel       = "KubernetesGatewayRoute"
	gitOpsApplicationLabel  = "KubernetesGitOpsApplication"
	crossplaneResourceLabel = "KubernetesCrossplaneResource"
)

// nodeLabels are the labels this domain MERGEs, in sorted order. The workload
// label is excluded: DomainKubernetesWorkloadMaterialization owns it.
var nodeLabels = []string{
	crossplaneResourceLabel, externalSecretLabel, gatewayRouteLabel, gitOpsApplicationLabel, ingressLabel,
	nodeLabel, pvcLabel, secretLabel, serviceLabel,
}

// Resolution methods stamped on each edge so a reader can tell which
// evidence produced it.
const (
	resolutionOwnerReference           = "owner_reference"
	resolutionSelectorMatch            = "selector_match"
	resolutionIngressToSvc             = "ingress_to_service"
	resolutionIngressBackend           = "ingress_backend_service"
	resolutionRouteBackendRef          = "gateway_route_backend_ref"
	resolutionNodeName                 = "pod_node_name"
	resolutionPVCRef                   = "pod_pvc_ref"
	resolutionSecretRef                = "pod_secret_ref" // #nosec G101 -- edge resolution method constant, not a credential
	resolutionTLSSecret                = "tls_secret_name"
	resolutionTargetSecret             = "external_secret_target"
	resolutionArgoTracking             = "argocd_tracking_annotation"
	resolutionArgoTrackingCrossCluster = "argocd_tracking_annotation_cross_cluster"
	resolutionArgoInstance             = "argocd_instance_label"
	resolutionArgoInstanceCrossCluster = "argocd_instance_label_cross_cluster"
)

// Skip reasons recorded on eshu_dp_kubernetes_topology_refs_skipped_total.
const (
	skipUnresolved      = "unresolved"
	skipAmbiguous       = "ambiguous"
	skipEndpointMissing = "endpoint_missing"
)

// crossplaneOutcomeLinked is the outcome of a Crossplane AWS ARN anchor that
// resolved to exactly one CloudResource. The unresolved and ambiguous outcomes
// reuse skipUnresolved and skipAmbiguous, so the bounded outcome set on
// eshu_dp_kubernetes_topology_crossplane_aws_bridge_total is linked,
// unresolved, and ambiguous.
const crossplaneOutcomeLinked = "linked"

var (
	relOwnsWorkload       = string(edgetype.OwnsWorkload)
	relRoutesToService    = string(edgetype.RoutesToService)
	relSelectsPod         = string(edgetype.SelectsPod)
	relScheduledOn        = string(edgetype.ScheduledOn)
	relMountsPVC          = string(edgetype.MountsPVC)
	relUsesSecretRef      = string(edgetype.UsesSecretRef)
	relMaterializesSecret = string(edgetype.MaterializesSecret)
)
