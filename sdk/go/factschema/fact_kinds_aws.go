// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

const (
	// FactKindAWSResource is the "aws_resource" fact kind.
	FactKindAWSResource = "aws_resource"
	// FactKindAWSRelationship is the "aws_relationship" fact kind.
	FactKindAWSRelationship = "aws_relationship"
	// FactKindAWSDNSRecord is the "aws_dns_record" fact kind.
	FactKindAWSDNSRecord = "aws_dns_record"
	// FactKindAWSImageReference is the "aws_image_reference" fact kind.
	FactKindAWSImageReference = "aws_image_reference"
	// FactKindAWSSecurityGroupRule is the "aws_security_group_rule" fact kind.
	FactKindAWSSecurityGroupRule = "aws_security_group_rule"
	// FactKindAWSWarning is the "aws_warning" fact kind.
	FactKindAWSWarning = "aws_warning"
	// FactKindAWSServiceAttempt is the "aws_service_attempt" fact kind.
	FactKindAWSServiceAttempt = "aws_service_attempt"
	// FactKindAWSCloudTrailActivitySummary is the
	// "aws_cloudtrail_activity_summary" fact kind.
	FactKindAWSCloudTrailActivitySummary = "aws_cloudtrail_activity_summary"
	// FactKindEC2InstancePosture is the "ec2_instance_posture" fact kind.
	FactKindEC2InstancePosture = "ec2_instance_posture"
	// FactKindRDSInstancePosture is the "rds_instance_posture" fact kind.
	FactKindRDSInstancePosture = "rds_instance_posture"
	// FactKindS3BucketPosture is the "s3_bucket_posture" fact kind.
	FactKindS3BucketPosture = "s3_bucket_posture"
	// FactKindS3ExternalPrincipalGrant is the
	// "s3_external_principal_grant" fact kind.
	FactKindS3ExternalPrincipalGrant = "s3_external_principal_grant"
	// FactKindSSMHostApplication is the "aws_ssm_host_application" fact
	// kind: one allowlisted AWS:Application inventory row for one EC2
	// managed node in one dated capture (eshu-hq/eshu#9556).
	FactKindSSMHostApplication = "aws_ssm_host_application"
	// FactKindSSMHostPlatform is the "aws_ssm_host_platform" fact kind: the
	// platform observation for one EC2 managed node (eshu-hq/eshu#9556).
	FactKindSSMHostPlatform = "aws_ssm_host_platform"
	// FactKindAWSIAMPermission is the "aws_iam_permission" fact kind.
	FactKindAWSIAMPermission = "aws_iam_permission"
	// FactKindAWSResourcePolicyPermission is the
	// "aws_resource_policy_permission" fact kind.
	FactKindAWSResourcePolicyPermission = "aws_resource_policy_permission"
	// FactKindAWSIAMPrincipal is the "aws_iam_principal" fact kind.
	FactKindAWSIAMPrincipal = "aws_iam_principal"
)
