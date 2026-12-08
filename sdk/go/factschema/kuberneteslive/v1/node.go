// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Node is the schema-version-1 typed payload for the "kubernetes_live.node"
// fact kind: one live core/v1 Node's placement and health metadata (cloud
// provider id, instance type, topology, node group, kubelet version, and
// status conditions). Node is cluster-scoped, so it has no namespace field.
// ObjectID is the sole required field.
type Node struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Name is the Node's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// ProviderID is .spec.providerID (for example
	// "aws:///us-east-1a/i-0123456789abcdef0"), the cloud-instance join key.
	// Optional.
	ProviderID *string `json:"provider_id,omitempty"`

	// InstanceType is the node.kubernetes.io/instance-type label. Optional.
	InstanceType *string `json:"instance_type,omitempty"`

	// Zone is the topology.kubernetes.io/zone label. Optional.
	Zone *string `json:"zone,omitempty"`

	// Region is the topology.kubernetes.io/region label. Optional.
	Region *string `json:"region,omitempty"`

	// Nodegroup is the managed node group or pool name from the provider's
	// node-group label (for example eks.amazonaws.com/nodegroup). Optional.
	Nodegroup *string `json:"nodegroup,omitempty"`

	// KubeletVersion is .status.nodeInfo.kubeletVersion. Optional.
	KubeletVersion *string `json:"kubelet_version,omitempty"`

	// Ready reports the Ready condition's status as a boolean. Absent when
	// the collector did not observe a Ready condition. Optional.
	Ready *bool `json:"ready,omitempty"`

	// Unschedulable is .spec.unschedulable (true for a cordoned node).
	// Optional.
	Unschedulable *bool `json:"unschedulable,omitempty"`

	// Conditions are the node status conditions (type, status, reason; never
	// the message). Optional.
	Conditions []ObjectConditionSummary `json:"conditions,omitempty"`

	// Labels are the Node's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors (the object id and
	// the provider instance id). Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
