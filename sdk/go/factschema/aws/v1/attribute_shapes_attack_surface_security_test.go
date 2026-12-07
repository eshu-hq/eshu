// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"reflect"
	"testing"
)

func TestDecodeResourceWAFv2WebACLAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"scope":                " REGIONAL ",
					"default_action":       "ALLOW",
					"rule_count":           float64(5),
					"managed_rule_groups":  []any{"AWSManagedRulesCommonRuleSet", " AWSManagedRulesKnownBadInputsRuleSet "},
					"has_l7_managed_rules": true,
					"has_rate_limit_rule":  true,
					"custom_rule_count":    float64(2),
					"ip_set_rule_count":    float64(1),
					"logging_enabled":      true,
					"log_destination_arns": []any{"arn:aws:logs:us-east-1:1:log-group:aws-waf-logs-prod"},
				},
			},
		}
		got, err := DecodeResourceWAFv2WebACLAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Scope != "REGIONAL" || got.DefaultAction != "ALLOW" {
			t.Fatalf("Scope/DefaultAction = (%q, %q)", got.Scope, got.DefaultAction)
		}
		if got.RuleCount == nil || *got.RuleCount != 5 ||
			got.CustomRuleCount == nil || *got.CustomRuleCount != 2 ||
			got.IPSetRuleCount == nil || *got.IPSetRuleCount != 1 {
			t.Fatalf("counts = (%v, %v, %v)", got.RuleCount, got.CustomRuleCount, got.IPSetRuleCount)
		}
		if !reflect.DeepEqual(got.ManagedRuleGroups, []string{"AWSManagedRulesCommonRuleSet", "AWSManagedRulesKnownBadInputsRuleSet"}) {
			t.Fatalf("ManagedRuleGroups = %v", got.ManagedRuleGroups)
		}
		if got.HasL7ManagedRules == nil || !*got.HasL7ManagedRules ||
			got.HasRateLimitRule == nil || !*got.HasRateLimitRule ||
			got.LoggingEnabled == nil || !*got.LoggingEnabled {
			t.Fatalf("bools = (%v, %v, %v)", got.HasL7ManagedRules, got.HasRateLimitRule, got.LoggingEnabled)
		}
		if !reflect.DeepEqual(got.LogDestinationARNs, []string{"arn:aws:logs:us-east-1:1:log-group:aws-waf-logs-prod"}) {
			t.Fatalf("LogDestinationARNs = %v", got.LogDestinationARNs)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceWAFv2WebACLAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceWAFv2WebACLAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"scope", 1, "attributes.scope"},
			{"default_action", false, "attributes.default_action"},
			{"rule_count", "5", "attributes.rule_count"},
			{"managed_rule_groups", "AWSManagedRulesCommonRuleSet", "attributes.managed_rule_groups"},
			{"has_l7_managed_rules", "yes", "attributes.has_l7_managed_rules"},
			{"has_rate_limit_rule", 1, "attributes.has_rate_limit_rule"},
			{"custom_rule_count", float64(1.5), "attributes.custom_rule_count"},
			{"ip_set_rule_count", "1", "attributes.ip_set_rule_count"},
			{"logging_enabled", "true", "attributes.logging_enabled"},
			{"log_destination_arns", []any{123}, "attributes.log_destination_arns[0]"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceWAFv2WebACLAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestDecodeResourceOpenSearchDomainAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"engine_version":             " OpenSearch_2.11 ",
					"vpc_id":                     "vpc-1",
					"subnet_ids":                 []any{"subnet-1", "subnet-2"},
					"security_group_ids":         []any{"sg-1"},
					"endpoint_type":              "vpc",
					"advanced_security_enabled":  true,
					"enforce_https":              true,
					"node_to_node_encryption_on": true,
					"encryption_at_rest_enabled": true,
					"public_access_possible":     false,
				},
			},
		}
		got, err := DecodeResourceOpenSearchDomainAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.EngineVersion != "OpenSearch_2.11" || got.VPCID != "vpc-1" || got.EndpointType != "vpc" {
			t.Fatalf("got = %+v", got)
		}
		if !reflect.DeepEqual(got.SubnetIDs, []string{"subnet-1", "subnet-2"}) ||
			!reflect.DeepEqual(got.SecurityGroupIDs, []string{"sg-1"}) {
			t.Fatalf("network = (%v, %v)", got.SubnetIDs, got.SecurityGroupIDs)
		}
		if got.FineGrainedAccessControlEnabled == nil || !*got.FineGrainedAccessControlEnabled ||
			got.EnforceHTTPS == nil || !*got.EnforceHTTPS ||
			got.NodeToNodeEncryptionEnabled == nil || !*got.NodeToNodeEncryptionEnabled ||
			got.EncryptionAtRestEnabled == nil || !*got.EncryptionAtRestEnabled ||
			got.PublicAccessPossible == nil || *got.PublicAccessPossible {
			t.Fatalf("posture flags = %+v", got)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceOpenSearchDomainAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceOpenSearchDomainAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"engine_version", 2, "attributes.engine_version"},
			{"vpc_id", 2, "attributes.vpc_id"},
			{"subnet_ids", "subnet-1", "attributes.subnet_ids"},
			{"security_group_ids", 7, "attributes.security_group_ids"},
			{"endpoint_type", true, "attributes.endpoint_type"},
			{"advanced_security_enabled", "true", "attributes.advanced_security_enabled"},
			{"enforce_https", 1, "attributes.enforce_https"},
			{"node_to_node_encryption_on", "true", "attributes.node_to_node_encryption_on"},
			{"encryption_at_rest_enabled", "true", "attributes.encryption_at_rest_enabled"},
			{"public_access_possible", "false", "attributes.public_access_possible"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceOpenSearchDomainAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestDecodeResourceVPCFlowLogAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"resource_id":          " vpc-123 ",
					"traffic_type":         "ALL",
					"log_destination_type": "cloud-watch-logs",
					"log_destination":      "arn:aws:logs:us-east-1:1:log-group:/aws/vpc/flow",
					"log_group_name":       "/aws/vpc/flow",
					"flow_log_status":      "ACTIVE",
				},
			},
		}
		got, err := DecodeResourceVPCFlowLogAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := ResourceVPCFlowLogAttributes{
			ResourceID:         "vpc-123",
			TrafficType:        "ALL",
			LogDestinationType: "cloud-watch-logs",
			LogDestination:     "arn:aws:logs:us-east-1:1:log-group:/aws/vpc/flow",
			LogGroupName:       "/aws/vpc/flow",
			FlowLogStatus:      "ACTIVE",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got = %+v, want %+v", got, want)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceVPCFlowLogAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceVPCFlowLogAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		for _, key := range []string{
			"resource_id",
			"traffic_type",
			"log_destination_type",
			"log_destination",
			"log_group_name",
			"flow_log_status",
		} {
			_, err := DecodeResourceVPCFlowLogAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{key: 99}},
			})
			assertShapeError(t, err, "attributes."+key)
		}
	})
}

func TestDecodeResourceCloudTrailTrailAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"is_multi_region_trail":         true,
					"is_organization_trail":         false,
					"home_region":                   " us-east-1 ",
					"s3_bucket_name":                "org-cloudtrail",
					"s3_key_prefix":                 "AWSLogs",
					"cloudwatch_logs_log_group_arn": "arn:aws:logs:us-east-1:1:log-group:cloudtrail:*",
					"logging_enabled":               true,
				},
			},
		}
		got, err := DecodeResourceCloudTrailTrailAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.IsMultiRegionTrail == nil || !*got.IsMultiRegionTrail ||
			got.IsOrganizationTrail == nil || *got.IsOrganizationTrail ||
			got.IsLogging == nil || !*got.IsLogging {
			t.Fatalf("bools = (%v, %v, %v)", got.IsMultiRegionTrail, got.IsOrganizationTrail, got.IsLogging)
		}
		if got.HomeRegion != "us-east-1" || got.S3BucketName != "org-cloudtrail" ||
			got.S3KeyPrefix != "AWSLogs" || got.CloudWatchLogsLogGroupARN != "arn:aws:logs:us-east-1:1:log-group:cloudtrail:*" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceCloudTrailTrailAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceCloudTrailTrailAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"is_multi_region_trail", "true", "attributes.is_multi_region_trail"},
			{"is_organization_trail", 0, "attributes.is_organization_trail"},
			{"home_region", 1, "attributes.home_region"},
			{"s3_bucket_name", true, "attributes.s3_bucket_name"},
			{"s3_key_prefix", 3, "attributes.s3_key_prefix"},
			{"cloudwatch_logs_log_group_arn", []any{"arn"}, "attributes.cloudwatch_logs_log_group_arn"},
			{"logging_enabled", "true", "attributes.logging_enabled"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceCloudTrailTrailAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestDecodeResourceGuardDutyDetectorAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"status":                       " ENABLED ",
					"finding_publishing_frequency": "FIFTEEN_MINUTES",
					"publishing_destination_arns":  []any{"arn:aws:s3:::gd-findings"},
					"publishing_destination_types": []any{"S3"},
				},
			},
		}
		got, err := DecodeResourceGuardDutyDetectorAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := ResourceGuardDutyDetectorAttributes{
			Status:                     "ENABLED",
			FindingPublishingFrequency: "FIFTEEN_MINUTES",
			PublishingDestinationARNs:  []string{"arn:aws:s3:::gd-findings"},
			PublishingDestinationTypes: []string{"S3"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got = %+v, want %+v", got, want)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceGuardDutyDetectorAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceGuardDutyDetectorAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"status", 1, "attributes.status"},
			{"finding_publishing_frequency", false, "attributes.finding_publishing_frequency"},
			{"publishing_destination_arns", "arn:aws:s3:::gd-findings", "attributes.publishing_destination_arns"},
			{"publishing_destination_types", []any{"S3", 2}, "attributes.publishing_destination_types[1]"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceGuardDutyDetectorAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestAttackSurfaceResourceTypeAndWarningConstants(t *testing.T) {
	t.Parallel()

	resourceTypes := []struct {
		name string
		got  string
		want string
	}{
		{"ResourceTypeAutoScalingGroup", ResourceTypeAutoScalingGroup, "aws_autoscaling_group"},
		{"ResourceTypeEC2LaunchTemplate", ResourceTypeEC2LaunchTemplate, "aws_ec2_launch_template"},
		{"ResourceTypeWAFv2WebACL", ResourceTypeWAFv2WebACL, "aws_wafv2_web_acl"},
		{"ResourceTypeOpenSearchDomain", ResourceTypeOpenSearchDomain, "aws_opensearch_domain"},
		{"ResourceTypeVPCFlowLog", ResourceTypeVPCFlowLog, "aws_vpc_flow_log"},
		{"ResourceTypeVPCEndpoint", ResourceTypeVPCEndpoint, "aws_vpc_endpoint"},
		{"ResourceTypeVPCPeeringConnection", ResourceTypeVPCPeeringConnection, "aws_vpc_peering_connection"},
		{"ResourceTypeEC2TransitGateway", ResourceTypeEC2TransitGateway, "aws_ec2_transit_gateway"},
		{"ResourceTypeEC2TransitGatewayAttachment", ResourceTypeEC2TransitGatewayAttachment, "aws_ec2_transit_gateway_attachment"},
		{"ResourceTypeVPCRouteTable", ResourceTypeVPCRouteTable, "aws_vpc_route_table"},
		{"ResourceTypeCloudTrailTrail", ResourceTypeCloudTrailTrail, "aws_cloudtrail_trail"},
		{"ResourceTypeGuardDutyDetector", ResourceTypeGuardDutyDetector, "aws_guardduty_detector"},
		{"ResourceTypeELBv2LoadBalancer", ResourceTypeELBv2LoadBalancer, "aws_elbv2_load_balancer"},
		{"ResourceTypeELBv2Listener", ResourceTypeELBv2Listener, "aws_elbv2_listener"},
		{"ResourceTypeELBv2Rule", ResourceTypeELBv2Rule, "aws_elbv2_rule"},
		{"ResourceTypeELBv2TargetGroup", ResourceTypeELBv2TargetGroup, "aws_elbv2_target_group"},
		{"ResourceTypeRoute53HostedZone", ResourceTypeRoute53HostedZone, "aws_route53_hosted_zone"},
	}
	for _, tc := range resourceTypes {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}

	warningCodes := []struct {
		name string
		got  string
		want string
	}{
		{"WarningKindPermissionDenied", WarningKindPermissionDenied, "permission_denied"},
		{"WarningKindLoaderFailed", WarningKindLoaderFailed, "loader_failed"},
		{"WarningKindServiceSkipped", WarningKindServiceSkipped, "service_skipped"},
		{"ErrorClassAccessDenied", ErrorClassAccessDenied, "access_denied"},
		{"ErrorClassPermissionDenied", ErrorClassPermissionDenied, "permission_denied"},
		{"ErrorClassThrottled", ErrorClassThrottled, "throttled"},
		{"ErrorClassNotFound", ErrorClassNotFound, "not_found"},
		{"ErrorClassNetworkTimeout", ErrorClassNetworkTimeout, "network_timeout"},
		{"ErrorClassLoaderError", ErrorClassLoaderError, "loader_error"},
	}
	for _, tc := range warningCodes {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
