// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

const (
	// ResourceTypeAWSAccount identifies an AWS account relationship target.
	ResourceTypeAWSAccount = "aws_account"
	// ResourceTypeGeneric identifies a generic AWS resource fallback target.
	ResourceTypeGeneric = "aws_resource"

	// ResourceTypeEC2VPC identifies an EC2 VPC.
	ResourceTypeEC2VPC = "aws_ec2_vpc"
	// ResourceTypeEC2Subnet identifies an EC2 subnet.
	ResourceTypeEC2Subnet = "aws_ec2_subnet"
	// ResourceTypeEC2SecurityGroup identifies an EC2 security group.
	ResourceTypeEC2SecurityGroup = "aws_ec2_security_group"
	// ResourceTypeEC2SecurityGroupRule identifies an EC2 security group rule.
	ResourceTypeEC2SecurityGroupRule = "aws_ec2_security_group_rule"
	// ResourceTypeEC2NetworkInterface identifies an EC2 network interface.
	ResourceTypeEC2NetworkInterface = "aws_ec2_network_interface"
	// ResourceTypeEC2Volume identifies an EBS volume observed through EC2.
	ResourceTypeEC2Volume = "aws_ec2_volume"
	// ResourceTypeEC2Instance identifies an EC2 instance.
	ResourceTypeEC2Instance = "aws_ec2_instance"
	// ResourceTypeEC2AMI identifies an EC2 AMI (machine image). It is the
	// #5717 node-class target of the instance->AMI relationship the EC2
	// scanner emits (RelationshipEC2InstanceUsesAMI): the AMI materializes as
	// an ordinary CloudResource node under this resource_type, carrying only
	// identity (account/region/resource_id, with Name set to the bare resource
	// id like every other EC2 resource type) — no rich state, owner, or
	// creation-date metadata, since that requires a DescribeImages call the
	// EC2 scanner does not make (see awscloud.ResourceTypeEC2AMI doc).
	ResourceTypeEC2AMI = "aws_ec2_ami"

	// ResourceTypeIAMRole identifies an IAM role.
	ResourceTypeIAMRole = "aws_iam_role"
	// ResourceTypeIAMUser identifies an IAM user.
	ResourceTypeIAMUser = "aws_iam_user"
	// ResourceTypeIAMGroup identifies an IAM group.
	ResourceTypeIAMGroup = "aws_iam_group"
	// ResourceTypeIAMPolicy identifies an IAM policy.
	ResourceTypeIAMPolicy = "aws_iam_policy"
	// ResourceTypeIAMInstanceProfile identifies an IAM instance profile.
	ResourceTypeIAMInstanceProfile = "aws_iam_instance_profile"
	// ResourceTypeIAMPrincipal identifies a principal from an IAM trust policy.
	ResourceTypeIAMPrincipal = "aws_iam_principal"

	// ResourceTypeS3Bucket identifies an S3 bucket.
	ResourceTypeS3Bucket = "aws_s3_bucket"
	// ResourceTypeKMSKey identifies a KMS key.
	ResourceTypeKMSKey = "aws_kms_key"
	// ResourceTypeSecretsManagerSecret identifies a Secrets Manager secret.
	ResourceTypeSecretsManagerSecret = "aws_secretsmanager_secret"
	// ResourceTypeSSMParameter identifies an SSM parameter.
	ResourceTypeSSMParameter = "aws_ssm_parameter"
	// ResourceTypeDynamoDBTable identifies a DynamoDB table.
	ResourceTypeDynamoDBTable = "aws_dynamodb_table"
	// ResourceTypeRDSDBInstance identifies an RDS DB instance.
	ResourceTypeRDSDBInstance = "aws_rds_db_instance"
	// ResourceTypeLambdaFunction identifies a Lambda function.
	ResourceTypeLambdaFunction = "aws_lambda_function"

	// ResourceTypeAutoScalingGroup identifies an EC2 Auto Scaling group.
	ResourceTypeAutoScalingGroup = "aws_autoscaling_group"
	// ResourceTypeEC2LaunchTemplate identifies an EC2 launch template.
	ResourceTypeEC2LaunchTemplate = "aws_ec2_launch_template"
	// ResourceTypeWAFv2WebACL identifies an AWS WAFv2 web ACL.
	ResourceTypeWAFv2WebACL = "aws_wafv2_web_acl"
	// ResourceTypeOpenSearchDomain identifies an Amazon OpenSearch Service domain.
	ResourceTypeOpenSearchDomain = "aws_opensearch_domain"
	// ResourceTypeVPCFlowLog identifies a VPC flow log.
	ResourceTypeVPCFlowLog = "aws_vpc_flow_log"
	// ResourceTypeVPCEndpoint identifies a VPC endpoint.
	ResourceTypeVPCEndpoint = "aws_vpc_endpoint"
	// ResourceTypeVPCPeeringConnection identifies a VPC peering connection.
	ResourceTypeVPCPeeringConnection = "aws_vpc_peering_connection"
	// ResourceTypeEC2TransitGateway identifies an EC2 Transit Gateway.
	ResourceTypeEC2TransitGateway = "aws_ec2_transit_gateway"
	// ResourceTypeEC2TransitGatewayAttachment identifies an EC2 Transit Gateway attachment.
	ResourceTypeEC2TransitGatewayAttachment = "aws_ec2_transit_gateway_attachment"
	// ResourceTypeVPCRouteTable identifies a VPC route table.
	ResourceTypeVPCRouteTable = "aws_vpc_route_table"
	// ResourceTypeCloudTrailTrail identifies a CloudTrail trail.
	ResourceTypeCloudTrailTrail = "aws_cloudtrail_trail"
	// ResourceTypeGuardDutyDetector identifies a GuardDuty detector.
	ResourceTypeGuardDutyDetector = "aws_guardduty_detector"
	// ResourceTypeELBv2LoadBalancer identifies an ELBv2 load balancer (ALB/NLB/GWLB).
	ResourceTypeELBv2LoadBalancer = "aws_elbv2_load_balancer"
	// ResourceTypeELBv2Listener identifies an ELBv2 listener.
	ResourceTypeELBv2Listener = "aws_elbv2_listener"
	// ResourceTypeELBv2Rule identifies an ELBv2 listener rule.
	ResourceTypeELBv2Rule = "aws_elbv2_rule"
	// ResourceTypeELBv2TargetGroup identifies an ELBv2 target group.
	ResourceTypeELBv2TargetGroup = "aws_elbv2_target_group"
	// ResourceTypeRoute53HostedZone identifies a Route 53 hosted zone.
	ResourceTypeRoute53HostedZone = "aws_route53_hosted_zone"
)
