// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Ingress is the schema-version-1 typed payload for the
// "kubernetes_live.ingress" fact kind: one live networking.k8s.io/v1
// Ingress's routing metadata (class, hostnames, path-to-backend rules,
// load-balancer ingress hostnames, and TLS Secret NAMES). ObjectID is the sole
// required field. TLSSecretNames carries Secret object names only — never
// certificate or key material.
type Ingress struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the Ingress's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the Ingress's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// IngressClass is .spec.ingressClassName (or the legacy class
	// annotation). Optional.
	IngressClass *string `json:"ingress_class,omitempty"`

	// Hostnames are the distinct rule hosts. Optional.
	Hostnames []string `json:"hostnames,omitempty"`

	// Paths are the flattened rule paths with their backends. Optional.
	Paths []IngressPath `json:"paths,omitempty"`

	// LoadBalancerIngresses are the hostnames or IPs from
	// .status.loadBalancer.ingress[]. Optional.
	LoadBalancerIngresses []string `json:"load_balancer_ingresses,omitempty"`

	// TLSSecretNames are the .spec.tls[].secretName values: Secret object
	// NAMES only. Optional.
	TLSSecretNames []string `json:"tls_secret_names,omitempty"`

	// Labels are the Ingress's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations are identity-binding and controller annotations,
	// allowlisted at the collector boundary to a fixed, small key set — never
	// the full annotation map. Optional.
	Annotations map[string]string `json:"annotations,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors (the object id and
	// hostnames). Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// IngressPath is one flattened .spec.rules[].http.paths[] entry. Every field
// is optional.
type IngressPath struct {
	// Host is the owning rule's host (empty for a host-less rule). Optional.
	Host *string `json:"host,omitempty"`

	// Path is the HTTP path. Optional.
	Path *string `json:"path,omitempty"`

	// PathType is Exact, Prefix, or ImplementationSpecific. Optional.
	PathType *string `json:"path_type,omitempty"`

	// BackendService is the backend Service name. Optional.
	BackendService *string `json:"backend_service,omitempty"`

	// BackendPort is the backend Service port rendered as a string: a number
	// ("80") or a port name ("http"). Optional.
	BackendPort *string `json:"backend_port,omitempty"`
}
