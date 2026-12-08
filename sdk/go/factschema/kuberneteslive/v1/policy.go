// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// NetworkPolicy is the schema-version-1 typed payload for the
// "kubernetes_live.network_policy" fact kind: one live networking.k8s.io/v1
// NetworkPolicy's selector and rule-count metadata. It records how many
// ingress and egress rules exist, not the rule bodies. ObjectID is the sole
// required field.
type NetworkPolicy struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the policy's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the policy's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// PodSelector is .spec.podSelector.matchLabels. Optional. An empty
	// selector (podSelector: {}, which in Kubernetes selects every pod in the
	// namespace) and an unobserved selector both encode as an absent key and
	// decode to nil, and matchExpressions are not carried. Readers must not
	// infer "selects all pods" or "selects none" from a nil PodSelector.
	PodSelector map[string]string `json:"pod_selector,omitempty"`

	// PolicyTypes are .spec.policyTypes (Ingress, Egress). Optional.
	PolicyTypes []string `json:"policy_types,omitempty"`

	// IngressRuleCount is len(.spec.ingress). Optional.
	IngressRuleCount *int32 `json:"ingress_rule_count,omitempty"`

	// EgressRuleCount is len(.spec.egress). Optional.
	EgressRuleCount *int32 `json:"egress_rule_count,omitempty"`

	// Labels are the policy's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// HPA is the schema-version-1 typed payload for the "kubernetes_live.hpa"
// fact kind: one live autoscaling HorizontalPodAutoscaler's scale target and
// replica bounds. Desired and current replica counts are OBSERVED status, the
// min and max bounds are declared spec. ObjectID is the sole required field.
type HPA struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the autoscaler's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the autoscaler's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// ScaleTargetKind is .spec.scaleTargetRef.kind (for example Deployment).
	// Optional.
	ScaleTargetKind *string `json:"scale_target_kind,omitempty"`

	// ScaleTargetName is .spec.scaleTargetRef.name. Optional.
	ScaleTargetName *string `json:"scale_target_name,omitempty"`

	// ScaleTargetAPIVersion is .spec.scaleTargetRef.apiVersion. Optional.
	ScaleTargetAPIVersion *string `json:"scale_target_api_version,omitempty"`

	// MinReplicas is .spec.minReplicas. Optional.
	MinReplicas *int32 `json:"min_replicas,omitempty"`

	// MaxReplicas is .spec.maxReplicas. Optional.
	MaxReplicas *int32 `json:"max_replicas,omitempty"`

	// CurrentReplicas is .status.currentReplicas. Optional.
	CurrentReplicas *int32 `json:"current_replicas,omitempty"`

	// DesiredReplicas is .status.desiredReplicas. Optional.
	DesiredReplicas *int32 `json:"desired_replicas,omitempty"`

	// Labels are the autoscaler's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// PDB is the schema-version-1 typed payload for the "kubernetes_live.pdb"
// fact kind: one live policy/v1 PodDisruptionBudget's selector, budget, and
// observed disruption status. MinAvailable and MaxUnavailable are Kubernetes
// IntOrString values rendered as strings ("1" or "50%"). ObjectID is the sole
// required field.
type PDB struct {
	// ObjectID is the collector-derived stable identity for this live object.
	// Required.
	ObjectID string `json:"object_id"`

	// ClusterID is the operator-declared cluster identity. Optional.
	ClusterID *string `json:"cluster_id,omitempty"`

	// Namespace is the budget's namespace. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// Name is the budget's name. Optional.
	Name *string `json:"name,omitempty"`

	// UID is the raw Kubernetes metadata.uid. Optional.
	UID *string `json:"uid,omitempty"`

	// GroupVersionResource is the object's api-group/version/resource label.
	// Optional.
	GroupVersionResource *string `json:"group_version_resource,omitempty"`

	// Selector is .spec.selector.matchLabels. Optional. An empty selector
	// (which policy/v1 treats as selecting every pod in the namespace) and an
	// unobserved selector both decode to nil, and matchExpressions are not
	// carried, so readers must not infer pod coverage from a nil Selector.
	Selector map[string]string `json:"selector,omitempty"`

	// MinAvailable is .spec.minAvailable as a string. Optional.
	MinAvailable *string `json:"min_available,omitempty"`

	// MaxUnavailable is .spec.maxUnavailable as a string. Optional.
	MaxUnavailable *string `json:"max_unavailable,omitempty"`

	// CurrentHealthy is .status.currentHealthy. Optional.
	CurrentHealthy *int32 `json:"current_healthy,omitempty"`

	// DesiredHealthy is .status.desiredHealthy. Optional.
	DesiredHealthy *int32 `json:"desired_healthy,omitempty"`

	// DisruptionsAllowed is .status.disruptionsAllowed. Optional.
	DisruptionsAllowed *int32 `json:"disruptions_allowed,omitempty"`

	// ExpectedPods is .status.expectedPods. Optional.
	ExpectedPods *int32 `json:"expected_pods,omitempty"`

	// Labels are the budget's labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// CorrelationAnchors are redaction-safe join anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
