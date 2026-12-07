// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/eshu-hq/eshu/sdk/go/factschema/internal/jsonnum"
)

// attributeInt64 reads attrs[key] as an optional *int64. An absent or nil
// value decodes as nil with no error; a present value that is not an exact
// integer within int64 range is a decode failure named by field. json.Number
// parsing delegates to factschema/internal/jsonnum for exact RFC 8259 JSON
// number grammar and bounded error messages (never echoing arbitrary-length
// tokens verbatim).
func attributeInt64(attrs map[string]any, field, key string) (*int64, error) {
	value, ok := attrs[key]
	if !ok || value == nil {
		return nil, nil
	}
	switch n := value.(type) {
	case int64:
		v := n
		return &v, nil
	case int:
		v := int64(n)
		return &v, nil
	case int32:
		v := int64(n)
		return &v, nil
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return nil, newAttributeShapeError(field, fmt.Sprintf("want integer, got %v", n))
		}
		// math.MaxInt64 rounds up to 2^63 in float64, so >= rejects 2^63 while
		// math.MinInt64 (-2^63) is exact and accepted.
		if n < math.MinInt64 || n >= math.MaxInt64 {
			return nil, newAttributeShapeError(field, fmt.Sprintf("integer %v out of int64 range", n))
		}
		v := int64(n)
		return &v, nil
	case json.Number:
		v, err := jsonnum.ParseInteger(string(n), 64)
		if err != nil {
			return nil, newAttributeShapeError(field, err.Error())
		}
		return &v, nil
	default:
		return nil, newAttributeShapeError(field, fmt.Sprintf("want integer, got %T", value))
	}
}

// ResourceEC2LaunchTemplateAttributes is the typed shape of the nested
// Attributes["attributes"] metadata fields read off an aws_ec2_launch_template
// aws_resource fact. UserData and other secret-bearing launch fields are
// intentionally omitted.
type ResourceEC2LaunchTemplateAttributes struct {
	DefaultVersionNumber *int64
	LatestVersionNumber  *int64
	IMDSHTTPTokens       string
	IMDSHTTPEndpoint     string
	IMDSHTTPPutHopLimit  *int64
	InstanceProfileARN   string
	SecurityGroupIDs     []string
}

// DecodeResourceEC2LaunchTemplateAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded
// aws_ec2_launch_template aws_resource Resource.
func DecodeResourceEC2LaunchTemplateAttributes(resource Resource) (ResourceEC2LaunchTemplateAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	defaultVer, err := attributeInt64(nested, "attributes.default_version_number", "default_version_number")
	if err != nil {
		return ResourceEC2LaunchTemplateAttributes{}, err
	}
	latestVer, err := attributeInt64(nested, "attributes.latest_version_number", "latest_version_number")
	if err != nil {
		return ResourceEC2LaunchTemplateAttributes{}, err
	}
	imdsTokens, err := attributeString(nested, "attributes.imds_http_tokens", "imds_http_tokens")
	if err != nil {
		return ResourceEC2LaunchTemplateAttributes{}, err
	}
	imdsEndpoint, err := attributeString(nested, "attributes.imds_http_endpoint", "imds_http_endpoint")
	if err != nil {
		return ResourceEC2LaunchTemplateAttributes{}, err
	}
	imdsHopLimit, err := attributeInt64(nested, "attributes.imds_http_put_hop_limit", "imds_http_put_hop_limit")
	if err != nil {
		return ResourceEC2LaunchTemplateAttributes{}, err
	}
	instanceProfileARN, err := attributeString(nested, "attributes.instance_profile_arn", "instance_profile_arn")
	if err != nil {
		return ResourceEC2LaunchTemplateAttributes{}, err
	}
	sgIDs, err := attributeStringSlice(nested, "attributes.security_group_ids", "security_group_ids")
	if err != nil {
		return ResourceEC2LaunchTemplateAttributes{}, err
	}
	return ResourceEC2LaunchTemplateAttributes{
		DefaultVersionNumber: defaultVer,
		LatestVersionNumber:  latestVer,
		IMDSHTTPTokens:       imdsTokens,
		IMDSHTTPEndpoint:     imdsEndpoint,
		IMDSHTTPPutHopLimit:  imdsHopLimit,
		InstanceProfileARN:   instanceProfileARN,
		SecurityGroupIDs:     sgIDs,
	}, nil
}

// ResourceELBv2LoadBalancerAttributes is the typed shape of the nested
// Attributes["attributes"] fields read off an aws_elbv2_load_balancer
// aws_resource fact.
type ResourceELBv2LoadBalancerAttributes struct {
	Scheme              string
	LoadBalancerType    string
	DNSName             string
	VPCID               string
	SecurityGroupIDs    []string
	AccessLogsS3Enabled *bool
	AccessLogsS3Bucket  string
	AccessLogsS3Prefix  string
}

// DecodeResourceELBv2LoadBalancerAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded
// aws_elbv2_load_balancer aws_resource Resource.
func DecodeResourceELBv2LoadBalancerAttributes(resource Resource) (ResourceELBv2LoadBalancerAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	scheme, err := attributeString(nested, "attributes.scheme", "scheme")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	lbType, err := attributeString(nested, "attributes.type", "type")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	dnsName, err := attributeString(nested, "attributes.dns_name", "dns_name")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	vpcID, err := attributeString(nested, "attributes.vpc_id", "vpc_id")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	sgIDs, err := attributeStringSlice(nested, "attributes.security_groups", "security_groups")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	accessLogsEnabled, err := attributeBool(nested, "attributes.access_logs_s3_enabled", "access_logs_s3_enabled")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	accessLogsBucket, err := attributeString(nested, "attributes.access_logs_s3_bucket", "access_logs_s3_bucket")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	accessLogsPrefix, err := attributeString(nested, "attributes.access_logs_s3_prefix", "access_logs_s3_prefix")
	if err != nil {
		return ResourceELBv2LoadBalancerAttributes{}, err
	}
	return ResourceELBv2LoadBalancerAttributes{
		Scheme:              scheme,
		LoadBalancerType:    lbType,
		DNSName:             dnsName,
		VPCID:               vpcID,
		SecurityGroupIDs:    sgIDs,
		AccessLogsS3Enabled: accessLogsEnabled,
		AccessLogsS3Bucket:  accessLogsBucket,
		AccessLogsS3Prefix:  accessLogsPrefix,
	}, nil
}

// RelationshipELBv2TargetGroupTargetsInstanceAttributes is the typed shape of
// the nested Attributes["attributes"] fields read off an ELBv2 target-group to
// instance aws_relationship fact.
type RelationshipELBv2TargetGroupTargetsInstanceAttributes struct {
	TargetPort   *int64
	HealthState  string
	HealthReason string
}

// DecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes decodes the
// nested Attributes["attributes"] fields off an already-decoded ELBv2
// target-group to instance aws_relationship Relationship.
func DecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes(rel Relationship) (RelationshipELBv2TargetGroupTargetsInstanceAttributes, error) {
	nested := nestedAttributes(rel.Attributes)
	targetPort, err := attributeInt64(nested, "attributes.target_port", "target_port")
	if err != nil {
		return RelationshipELBv2TargetGroupTargetsInstanceAttributes{}, err
	}
	healthState, err := attributeString(nested, "attributes.health_state", "health_state")
	if err != nil {
		return RelationshipELBv2TargetGroupTargetsInstanceAttributes{}, err
	}
	healthReason, err := attributeString(nested, "attributes.health_reason", "health_reason")
	if err != nil {
		return RelationshipELBv2TargetGroupTargetsInstanceAttributes{}, err
	}
	return RelationshipELBv2TargetGroupTargetsInstanceAttributes{
		TargetPort:   targetPort,
		HealthState:  healthState,
		HealthReason: healthReason,
	}, nil
}

// ResourceAutoScalingGroupAttributes is the typed shape of the nested
// Attributes["attributes"] fields read off an aws_autoscaling_group
// aws_resource fact.
type ResourceAutoScalingGroupAttributes struct {
	SubnetIDs             []string
	TargetGroupARNs       []string
	LaunchTemplateID      string
	LaunchTemplateVersion string
	DesiredCapacity       *int64
	MinSize               *int64
	MaxSize               *int64
	InstanceIDs           []string
}

// DecodeResourceAutoScalingGroupAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded
// aws_autoscaling_group aws_resource Resource.
func DecodeResourceAutoScalingGroupAttributes(resource Resource) (ResourceAutoScalingGroupAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	subnetIDs, err := attributeStringSlice(nested, "attributes.subnet_ids", "subnet_ids")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	tgARNs, err := attributeStringSlice(nested, "attributes.target_group_arns", "target_group_arns")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	ltID, err := attributeString(nested, "attributes.launch_template_id", "launch_template_id")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	ltVersion, err := attributeString(nested, "attributes.launch_template_version", "launch_template_version")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	desired, err := attributeInt64(nested, "attributes.desired_capacity", "desired_capacity")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	minSize, err := attributeInt64(nested, "attributes.min_size", "min_size")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	maxSize, err := attributeInt64(nested, "attributes.max_size", "max_size")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	instanceIDs, err := attributeStringSlice(nested, "attributes.instance_ids", "instance_ids")
	if err != nil {
		return ResourceAutoScalingGroupAttributes{}, err
	}
	return ResourceAutoScalingGroupAttributes{
		SubnetIDs:             subnetIDs,
		TargetGroupARNs:       tgARNs,
		LaunchTemplateID:      ltID,
		LaunchTemplateVersion: ltVersion,
		DesiredCapacity:       desired,
		MinSize:               minSize,
		MaxSize:               maxSize,
		InstanceIDs:           instanceIDs,
	}, nil
}

// Route53HostedZoneVPCAssociation is one VPC association entry inside an
// aws_route53_hosted_zone fact's nested vpc_associations list.
type Route53HostedZoneVPCAssociation struct {
	VPCID     string
	VPCRegion string
}

// ResourceRoute53HostedZoneAttributes is the typed shape of the nested
// Attributes["attributes"] fields read off an aws_route53_hosted_zone
// aws_resource fact.
type ResourceRoute53HostedZoneAttributes struct {
	PrivateZone     *bool
	VPCAssociations []Route53HostedZoneVPCAssociation
}

// DecodeResourceRoute53HostedZoneAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded
// aws_route53_hosted_zone aws_resource Resource.
func DecodeResourceRoute53HostedZoneAttributes(resource Resource) (ResourceRoute53HostedZoneAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	privateZone, err := attributeBool(nested, "attributes.private_zone", "private_zone")
	if err != nil {
		return ResourceRoute53HostedZoneAttributes{}, err
	}
	associations, err := decodeRoute53VPCAssociations(nested)
	if err != nil {
		return ResourceRoute53HostedZoneAttributes{}, err
	}
	return ResourceRoute53HostedZoneAttributes{
		PrivateZone:     privateZone,
		VPCAssociations: associations,
	}, nil
}

func decodeRoute53VPCAssociations(nested map[string]any) ([]Route53HostedZoneVPCAssociation, error) {
	raw, ok := nested["vpc_associations"]
	if !ok || raw == nil {
		return nil, nil
	}
	entries, ok := anyMapSlice(raw)
	if !ok {
		return nil, newAttributeShapeError("attributes.vpc_associations", fmt.Sprintf("want array, got %T", raw))
	}
	out := make([]Route53HostedZoneVPCAssociation, 0, len(entries))
	for i, entry := range entries {
		m, ok := entry.(map[string]any)
		if !ok {
			return nil, newAttributeShapeError(fmt.Sprintf("attributes.vpc_associations[%d]", i), fmt.Sprintf("want object, got %T", entry))
		}
		vpcID, err := attributeString(m, fmt.Sprintf("attributes.vpc_associations[%d].vpc_id", i), "vpc_id")
		if err != nil {
			return nil, err
		}
		vpcRegion, err := attributeString(m, fmt.Sprintf("attributes.vpc_associations[%d].vpc_region", i), "vpc_region")
		if err != nil {
			return nil, err
		}
		out = append(out, Route53HostedZoneVPCAssociation{VPCID: vpcID, VPCRegion: vpcRegion})
	}
	return out, nil
}
