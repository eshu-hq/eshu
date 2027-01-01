// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readiness

// Non-counting retry failure classes for readiness-gate deferrals.
const (
	// DNSRecordNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	DNSRecordNodesNotReadyFailureClass = "dns_record_nodes_not_ready"
	// CloudResourceOwnershipNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	CloudResourceOwnershipNodesNotReadyFailureClass = "cloud_resource_ownership_nodes_not_ready"
	// EC2BlockDeviceKMSPostureNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	EC2BlockDeviceKMSPostureNodesNotReadyFailureClass = "ec2_block_device_kms_posture_nodes_not_ready"
	// EC2InstanceIdentityNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	EC2InstanceIdentityNodesNotReadyFailureClass = "ec2_instance_identity_nodes_not_ready"
	// EC2UsesProfileNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	EC2UsesProfileNodesNotReadyFailureClass = "ec2_uses_profile_nodes_not_ready"
	// IAMEscalationNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	IAMEscalationNodesNotReadyFailureClass = "iam_escalation_nodes_not_ready"
	// IAMInstanceProfileRoleNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	IAMInstanceProfileRoleNodesNotReadyFailureClass = "iam_instance_profile_role_nodes_not_ready"
	// EC2InternetExposureNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	EC2InternetExposureNodesNotReadyFailureClass = "ec2_internet_exposure_nodes_not_ready"
	// S3InternetExposureNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	S3InternetExposureNodesNotReadyFailureClass = "s3_internet_exposure_nodes_not_ready"
	// KubernetesTopologyNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	KubernetesTopologyNodesNotReadyFailureClass = "kubernetes_topology_nodes_not_ready"
	// KubernetesCorrelationNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	KubernetesCorrelationNodesNotReadyFailureClass = "kubernetes_correlation_nodes_not_ready"
	// ObservabilityCoverageNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	ObservabilityCoverageNodesNotReadyFailureClass = "observability_coverage_nodes_not_ready"
	// RDSPostureNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	RDSPostureNodesNotReadyFailureClass = "rds_posture_nodes_not_ready"
	// S3ExternalPrincipalGrantNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	S3ExternalPrincipalGrantNodesNotReadyFailureClass = "s3_external_principal_grant_nodes_not_ready"
	// S3LogsToNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	S3LogsToNodesNotReadyFailureClass = "s3_logs_to_nodes_not_ready"
	// SecurityGroupReachabilityNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	SecurityGroupReachabilityNodesNotReadyFailureClass = "security_group_reachability_nodes_not_ready"
	// WorkloadCloudRelationshipInstancesNotReadyFailureClass defers with a non-counting retryable failure class.
	WorkloadCloudRelationshipInstancesNotReadyFailureClass = "workload_cloud_relationship_instances_not_ready"
	// IAMCanAssumeNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	IAMCanAssumeNodesNotReadyFailureClass = "iam_can_assume_nodes_not_ready"
	// IAMCanPerformNodesNotReadyFailureClass defers with a non-counting retryable failure class.
	IAMCanPerformNodesNotReadyFailureClass = "iam_can_perform_nodes_not_ready"
	// IAMCanPerformTargetNotReadyFailureClass defers with a non-counting retryable failure class.
	IAMCanPerformTargetNotReadyFailureClass = "iam_can_perform_target_not_ready"
	// RulePackNodesNotReadyFailureClass is the ONE shared non-counting retry
	// class every declarative rule-pack domain defers with. The domain and the
	// missing readiness phase travel as bounded attributes on the typed error
	// (rulepack.NodesNotReadyError), never as a per-domain class constant.
	RulePackNodesNotReadyFailureClass = "rule_pack_nodes_not_ready"
)
