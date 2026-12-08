// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// GatewayRoute is the schema-version-1 typed payload for the
// "kubernetes_live.gateway_route" fact kind: one live Gateway API route
// (HTTPRoute, GRPCRoute, TLSRoute, TCPRoute, or UDPRoute) with its parent
// Gateways, hostnames, paths, and backend references. TLSSecretNames carries
// Secret object NAMES from the parent Gateway listeners only — never
// certificate or key material. ObjectID is the sole required field.
type GatewayRoute struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the route's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the route's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// RouteKind is the route kind (for example "HTTPRoute"). Optional.
	RouteKind *string `json:"route_kind,omitempty"`

	// GatewayClassName is the parent Gateway's gatewayClassName, when the
	// collector resolved it. Optional.
	GatewayClassName *string `json:"gateway_class_name,omitempty"`

	// Hostnames are .spec.hostnames. Optional.
	Hostnames []string `json:"hostnames,omitempty"`

	// LoadBalancerIngresses are the parent Gateway's .status.addresses
	// values. Optional.
	LoadBalancerIngresses []string `json:"load_balancer_ingresses,omitempty"`

	// ParentRefs are .spec.parentRefs. Optional.
	ParentRefs []GatewayParentRef `json:"parent_refs,omitempty"`

	// BackendRefs are the flattened rule backendRefs. Optional.
	BackendRefs []GatewayBackendRef `json:"backend_refs,omitempty"`

	// Paths are the flattened rule match path values. Optional.
	Paths []string `json:"paths,omitempty"`

	// TLSSecretNames are the parent listeners' certificateRefs Secret NAMES.
	// Optional.
	TLSSecretNames []string `json:"tls_secret_names,omitempty"`

	// Labels are the route's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors (the object id and
	// hostnames). Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// GatewayParentRef is one Gateway API parentRefs entry. Every field is
// optional.
type GatewayParentRef struct {
	// Group is the parent's API group. Optional.
	Group *string `json:"group,omitempty"`

	// Kind is the parent's kind (usually Gateway). Optional.
	Kind *string `json:"kind,omitempty"`

	// Namespace is the parent's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the parent's name. Optional.
	Name *string `json:"name,omitempty"`

	// SectionName is the targeted listener name. Optional.
	SectionName *string `json:"section_name,omitempty"`
}

// GatewayBackendRef is one Gateway API backendRefs entry. Every field is
// optional.
type GatewayBackendRef struct {
	// Group is the backend's API group ("" for core). Optional.
	Group *string `json:"group,omitempty"`

	// Kind is the backend's kind (usually Service). Optional.
	Kind *string `json:"kind,omitempty"`

	// Namespace is the backend's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the backend's name. Optional.
	Name *string `json:"name,omitempty"`

	// Port is the backend port number. Optional.
	Port *int32 `json:"port,omitempty"`

	// Weight is the traffic-split weight. Optional.
	Weight *int32 `json:"weight,omitempty"`
}
