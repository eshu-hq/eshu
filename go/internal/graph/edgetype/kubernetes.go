// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package edgetype

// Live Kubernetes intra-cluster topology relationship types (#12231). They
// connect the live Kubernetes node labels the kubernetes topology materializer
// writes. Cross-domain bridge types are registered with their writers.
const (
	// OwnsWorkload is the "OWNS_WORKLOAD" graph relationship type from an
	// owning KubernetesWorkload to the workload its ownerReferences name.
	OwnsWorkload EdgeType = "OWNS_WORKLOAD"
	// RoutesToService is the "ROUTES_TO_SERVICE" graph relationship type from
	// a KubernetesIngress or KubernetesGatewayRoute to a backend
	// KubernetesService.
	RoutesToService EdgeType = "ROUTES_TO_SERVICE"
	// SelectsPod is the "SELECTS_POD" graph relationship type from a
	// KubernetesService to a KubernetesWorkload its selector matched, taken
	// only from the collector's selector_match relationship.
	SelectsPod EdgeType = "SELECTS_POD"
	// ScheduledOn is the "SCHEDULED_ON" graph relationship type from a
	// KubernetesWorkload to the KubernetesNode named by its nodeName.
	ScheduledOn EdgeType = "SCHEDULED_ON"
	// MountsPVC is the "MOUNTS_PVC" graph relationship type from a
	// KubernetesWorkload to a KubernetesPVC it mounts.
	MountsPVC EdgeType = "MOUNTS_PVC"
	// UsesSecretRef is the "USES_SECRET_REF" graph relationship type from a
	// workload, ingress, or gateway route to the metadata-only
	// KubernetesSecret it references by name.
	UsesSecretRef EdgeType = "USES_SECRET_REF" // #nosec G101 -- graph edge-type/node-label constant, not a credential
	// MaterializesSecret is the "MATERIALIZES_SECRET" graph relationship type
	// from a KubernetesExternalSecret to the KubernetesSecret it targets.
	MaterializesSecret EdgeType = "MATERIALIZES_SECRET" // #nosec G101 -- graph edge-type/node-label constant, not a credential
)
