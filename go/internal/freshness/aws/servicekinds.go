// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	awsfreshness "github.com/eshu-hq/eshu/go/internal/contract/freshness/aws"
)

// GlobalRegion aliases the Layer 0 scheduling region for global families.
const GlobalRegion = awsfreshness.GlobalRegion

// SupportedServiceKinds aliases the Layer 0 schedulable service kinds.
var SupportedServiceKinds = awsfreshness.SupportedServiceKinds

// SupportsServiceKind aliases the Layer 0 membership check.
var SupportsServiceKind = awsfreshness.SupportsServiceKind

// IsGlobalServiceKind aliases the Layer 0 global-family check.
var IsGlobalServiceKind = awsfreshness.IsGlobalServiceKind

// Service-kind constants used by EventBridge normalization in this package;
// values mirror the Layer 0 vocabulary pinned by the service-kind tests.
const (
	serviceAPIGateway     = "apigateway"
	serviceAPIGatewayV2   = "apigatewayv2"
	serviceCloudFront     = "cloudfront"
	serviceCloudWatch     = "cloudwatch"
	serviceCloudWatchLogs = "cloudwatchlogs"
	serviceDynamoDB       = "dynamodb"
	serviceEC2            = "ec2"
	serviceECR            = "ecr"
	serviceECS            = "ecs"
	serviceEKS            = "eks"
	serviceELBv2          = "elbv2"
	serviceEventBridge    = "eventbridge"
	serviceGlue           = "glue"
	serviceIAM            = "iam"
	serviceLambda         = "lambda"
	serviceRDS            = "rds"
	serviceRedshift       = "redshift"
	serviceRoute53        = "route53"
	serviceS3             = "s3"
	serviceSecretsManager = "secretsmanager"
	serviceSecurityHub    = "securityhub"
	serviceSNS            = "sns"
	serviceSQS            = "sqs"
	serviceSSM            = "ssm"
)
