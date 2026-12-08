// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Service is the schema-version-1 typed payload for the
// "kubernetes_live.service" fact kind: one live core/v1 Service's routing
// metadata (type, cluster IP, ports, selector, and load-balancer ingress
// hostnames). ObjectID is the sole required field, matching the PodTemplate
// identity contract; every other field is optional because the collector can
// validly leave it empty (for example an ExternalName Service has no
// selector).
type Service struct {
	// ObjectID is the collector-derived stable identity for this live object
	// (ObjectIdentity.ObjectID()). Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the Service's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the Service's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid, carried as a property only.
	// Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// Type is .spec.type: ClusterIP, NodePort, LoadBalancer, or ExternalName.
	// Optional.
	Type *string `json:"type,omitempty"`

	// ClusterIP is .spec.clusterIP ("None" for a headless Service). Optional.
	ClusterIP *string `json:"cluster_ip,omitempty"`

	// ExternalName is .spec.externalName for an ExternalName Service.
	// Optional.
	ExternalName *string `json:"external_name,omitempty"`

	// Ports are the Service's declared ports. Optional.
	Ports []ServicePort `json:"ports,omitempty"`

	// Selector is .spec.selector, the pod label selector. Optional.
	Selector map[string]string `json:"selector,omitempty"`

	// LoadBalancerIngresses are the hostnames or IPs from
	// .status.loadBalancer.ingress[]. Optional.
	LoadBalancerIngresses []string `json:"load_balancer_ingresses,omitempty"`

	// Labels are the Service's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations are identity-binding and load-balancer annotations,
	// allowlisted at the collector boundary to a fixed, small key set — never
	// the full annotation map, whose values are unbounded and can embed
	// secret material. Optional.
	Annotations map[string]string `json:"annotations,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors (the object id and
	// load-balancer hostnames). Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// ServicePort is one entry of a Service's .spec.ports. Every field is
// optional.
type ServicePort struct {
	// Name is the port name. Optional.
	Name *string `json:"name,omitempty"`

	// Protocol is TCP, UDP, or SCTP. Optional.
	Protocol *string `json:"protocol,omitempty"`

	// Port is the Service port number. Optional.
	Port *int32 `json:"port,omitempty"`

	// TargetPort is the Kubernetes IntOrString target port rendered as a
	// string: a number ("8080") or a named container port ("http").
	// Optional.
	TargetPort *string `json:"target_port,omitempty"`

	// NodePort is the allocated node port for a NodePort or LoadBalancer
	// Service. Optional.
	NodePort *int32 `json:"node_port,omitempty"`
}
