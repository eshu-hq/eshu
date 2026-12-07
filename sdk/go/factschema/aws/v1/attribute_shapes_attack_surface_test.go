// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func assertShapeError(t *testing.T, err error, wantField string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected *AttributeShapeError for %q, got nil", wantField)
	}
	var shapeErr *AttributeShapeError
	if !errors.As(err, &shapeErr) {
		t.Fatalf("expected *AttributeShapeError, got %T (%v)", err, err)
	}
	if shapeErr.Field != wantField || shapeErr.AttributeShapeField() != wantField {
		t.Fatalf("AttributeShapeError.Field = %q, want %q", shapeErr.Field, wantField)
	}
}

func TestDecodeResourceEC2LaunchTemplateAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode with trimming", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"default_version_number":  float64(1),
					"latest_version_number":   float64(3),
					"imds_http_tokens":        "  required ",
					"imds_http_endpoint":      " enabled ",
					"imds_http_put_hop_limit": float64(2),
					"instance_profile_arn":    " arn:aws:iam::123456789012:instance-profile/app ",
					"security_group_ids":      []any{" sg-1 ", "", "sg-2"},
				},
			},
		}
		got, err := DecodeResourceEC2LaunchTemplateAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.DefaultVersionNumber == nil || *got.DefaultVersionNumber != 1 {
			t.Fatalf("DefaultVersionNumber = %v, want 1", got.DefaultVersionNumber)
		}
		if got.LatestVersionNumber == nil || *got.LatestVersionNumber != 3 {
			t.Fatalf("LatestVersionNumber = %v, want 3", got.LatestVersionNumber)
		}
		if got.IMDSHTTPTokens != "required" || got.IMDSHTTPEndpoint != "enabled" {
			t.Fatalf("IMDS = (%q, %q)", got.IMDSHTTPTokens, got.IMDSHTTPEndpoint)
		}
		if got.IMDSHTTPPutHopLimit == nil || *got.IMDSHTTPPutHopLimit != 2 {
			t.Fatalf("IMDSHTTPPutHopLimit = %v, want 2", got.IMDSHTTPPutHopLimit)
		}
		if got.InstanceProfileARN != "arn:aws:iam::123456789012:instance-profile/app" {
			t.Fatalf("InstanceProfileARN = %q", got.InstanceProfileARN)
		}
		if !reflect.DeepEqual(got.SecurityGroupIDs, []string{"sg-1", "sg-2"}) {
			t.Fatalf("SecurityGroupIDs = %v", got.SecurityGroupIDs)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceEC2LaunchTemplateAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceEC2LaunchTemplateAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"default_version_number", "1", "attributes.default_version_number"},
			{"latest_version_number", float64(2.5), "attributes.latest_version_number"},
			{"imds_http_tokens", true, "attributes.imds_http_tokens"},
			{"imds_http_endpoint", 7, "attributes.imds_http_endpoint"},
			{"imds_http_put_hop_limit", "2", "attributes.imds_http_put_hop_limit"},
			{"instance_profile_arn", []any{"arn"}, "attributes.instance_profile_arn"},
			{"security_group_ids", "sg-1", "attributes.security_group_ids"},
			{"security_group_ids", []any{"sg-1", 42}, "attributes.security_group_ids[1]"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceEC2LaunchTemplateAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestDecodeResourceELBv2LoadBalancerAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"scheme":                 " internet-facing ",
					"type":                   "application",
					"dns_name":               "app.us-east-1.elb.amazonaws.com",
					"vpc_id":                 "vpc-123",
					"security_groups":        []string{"sg-a", " sg-b "},
					"access_logs_s3_enabled": true,
					"access_logs_s3_bucket":  "my-alb-logs",
					"access_logs_s3_prefix":  "prod/alb",
				},
			},
		}
		got, err := DecodeResourceELBv2LoadBalancerAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Scheme != "internet-facing" || got.LoadBalancerType != "application" ||
			got.DNSName != "app.us-east-1.elb.amazonaws.com" || got.VPCID != "vpc-123" {
			t.Fatalf("got = %+v", got)
		}
		if !reflect.DeepEqual(got.SecurityGroupIDs, []string{"sg-a", "sg-b"}) {
			t.Fatalf("SecurityGroupIDs = %v", got.SecurityGroupIDs)
		}
		if got.AccessLogsS3Enabled == nil || !*got.AccessLogsS3Enabled {
			t.Fatalf("AccessLogsS3Enabled = %v, want true", got.AccessLogsS3Enabled)
		}
		if got.AccessLogsS3Bucket != "my-alb-logs" || got.AccessLogsS3Prefix != "prod/alb" {
			t.Fatalf("AccessLogs = (%q, %q)", got.AccessLogsS3Bucket, got.AccessLogsS3Prefix)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceELBv2LoadBalancerAttributes(Resource{Attributes: map[string]any{"attributes": map[string]any{}}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceELBv2LoadBalancerAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"scheme", 1, "attributes.scheme"},
			{"type", true, "attributes.type"},
			{"dns_name", 2, "attributes.dns_name"},
			{"vpc_id", false, "attributes.vpc_id"},
			{"security_groups", "sg-1", "attributes.security_groups"},
			{"access_logs_s3_enabled", "true", "attributes.access_logs_s3_enabled"},
			{"access_logs_s3_bucket", 9, "attributes.access_logs_s3_bucket"},
			{"access_logs_s3_prefix", 9, "attributes.access_logs_s3_prefix"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceELBv2LoadBalancerAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestDecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		rel := Relationship{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"target_port":   float64(8080),
					"health_state":  " healthy ",
					"health_reason": "Target.ResponseCodeMismatch",
				},
			},
		}
		got, err := DecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes(rel)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.TargetPort == nil || *got.TargetPort != 8080 {
			t.Fatalf("TargetPort = %v, want 8080", got.TargetPort)
		}
		if got.HealthState != "healthy" || got.HealthReason != "Target.ResponseCodeMismatch" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes(Relationship{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, RelationshipELBv2TargetGroupTargetsInstanceAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"target_port", "8080", "attributes.target_port"},
			{"health_state", 1, "attributes.health_state"},
			{"health_reason", true, "attributes.health_reason"},
		}
		for _, tc := range cases {
			_, err := DecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes(Relationship{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestDecodeResourceAutoScalingGroupAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"subnet_ids":              []any{"subnet-1", " subnet-2 "},
					"target_group_arns":       []any{"arn:aws:elasticloadbalancing:us-east-1:1:targetgroup/app/1"},
					"launch_template_id":      " lt-123 ",
					"launch_template_version": "$Latest",
					"desired_capacity":        float64(2),
					"min_size":                float64(1),
					"max_size":                float64(4),
					"instance_ids":            []any{"i-1", "i-2"},
				},
			},
		}
		got, err := DecodeResourceAutoScalingGroupAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got.SubnetIDs, []string{"subnet-1", "subnet-2"}) {
			t.Fatalf("SubnetIDs = %v", got.SubnetIDs)
		}
		if !reflect.DeepEqual(got.TargetGroupARNs, []string{"arn:aws:elasticloadbalancing:us-east-1:1:targetgroup/app/1"}) {
			t.Fatalf("TargetGroupARNs = %v", got.TargetGroupARNs)
		}
		if got.LaunchTemplateID != "lt-123" || got.LaunchTemplateVersion != "$Latest" {
			t.Fatalf("LaunchTemplate = (%q, %q)", got.LaunchTemplateID, got.LaunchTemplateVersion)
		}
		if got.DesiredCapacity == nil || *got.DesiredCapacity != 2 ||
			got.MinSize == nil || *got.MinSize != 1 ||
			got.MaxSize == nil || *got.MaxSize != 4 {
			t.Fatalf("capacities = (%v, %v, %v)", got.DesiredCapacity, got.MinSize, got.MaxSize)
		}
		if !reflect.DeepEqual(got.InstanceIDs, []string{"i-1", "i-2"}) {
			t.Fatalf("InstanceIDs = %v", got.InstanceIDs)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceAutoScalingGroupAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceAutoScalingGroupAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			key   string
			value any
			field string
		}{
			{"subnet_ids", "subnet-1", "attributes.subnet_ids"},
			{"target_group_arns", 1, "attributes.target_group_arns"},
			{"launch_template_id", 1, "attributes.launch_template_id"},
			{"launch_template_version", 1, "attributes.launch_template_version"},
			{"desired_capacity", "2", "attributes.desired_capacity"},
			{"min_size", "1", "attributes.min_size"},
			{"max_size", true, "attributes.max_size"},
			{"instance_ids", []any{"i-1", 2}, "attributes.instance_ids[1]"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceAutoScalingGroupAttributes(Resource{
				Attributes: map[string]any{"attributes": map[string]any{tc.key: tc.value}},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestDecodeResourceRoute53HostedZoneAttributes(t *testing.T) {
	t.Parallel()

	t.Run("valid attributes decode JSON and in-Go map slices", func(t *testing.T) {
		resource := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"private_zone": true,
					"vpc_associations": []any{
						map[string]any{"vpc_id": " vpc-1 ", "vpc_region": " us-east-1 "},
						map[string]any{"vpc_id": "vpc-2", "vpc_region": "us-west-2"},
					},
				},
			},
		}
		got, err := DecodeResourceRoute53HostedZoneAttributes(resource)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.PrivateZone == nil || !*got.PrivateZone {
			t.Fatalf("PrivateZone = %v, want true", got.PrivateZone)
		}
		want := []Route53HostedZoneVPCAssociation{
			{VPCID: "vpc-1", VPCRegion: "us-east-1"},
			{VPCID: "vpc-2", VPCRegion: "us-west-2"},
		}
		if !reflect.DeepEqual(got.VPCAssociations, want) {
			t.Fatalf("VPCAssociations = %+v, want %+v", got.VPCAssociations, want)
		}

		inGo := Resource{
			Attributes: map[string]any{
				"attributes": map[string]any{
					"vpc_associations": []map[string]string{
						{"vpc_id": "vpc-3", "vpc_region": "eu-west-1"},
					},
				},
			},
		}
		gotInGo, err := DecodeResourceRoute53HostedZoneAttributes(inGo)
		if err != nil {
			t.Fatalf("unexpected in-Go error: %v", err)
		}
		if !reflect.DeepEqual(gotInGo.VPCAssociations, []Route53HostedZoneVPCAssociation{{VPCID: "vpc-3", VPCRegion: "eu-west-1"}}) {
			t.Fatalf("in-Go VPCAssociations = %+v", gotInGo.VPCAssociations)
		}
	})

	t.Run("absent attributes decode as zero", func(t *testing.T) {
		got, err := DecodeResourceRoute53HostedZoneAttributes(Resource{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, ResourceRoute53HostedZoneAttributes{}) {
			t.Fatalf("got = %+v, want zero", got)
		}
	})

	t.Run("malformed field types return AttributeShapeError", func(t *testing.T) {
		cases := []struct {
			attrs map[string]any
			field string
		}{
			{map[string]any{"private_zone": "true"}, "attributes.private_zone"},
			{map[string]any{"vpc_associations": "vpc-1"}, "attributes.vpc_associations"},
			{map[string]any{"vpc_associations": []any{"vpc-1"}}, "attributes.vpc_associations[0]"},
			{map[string]any{"vpc_associations": []any{map[string]any{"vpc_id": 7}}}, "attributes.vpc_associations[0].vpc_id"},
			{map[string]any{"vpc_associations": []any{map[string]any{"vpc_id": "vpc-1", "vpc_region": true}}}, "attributes.vpc_associations[0].vpc_region"},
		}
		for _, tc := range cases {
			_, err := DecodeResourceRoute53HostedZoneAttributes(Resource{
				Attributes: map[string]any{"attributes": tc.attrs},
			})
			assertShapeError(t, err, tc.field)
		}
	})
}

func TestAttackSurfaceResourceJSONUnmarshalRoundTrip(t *testing.T) {
	t.Parallel()

	rawJSON := `{
		"account_id": "123456789012",
		"resource_id": "lt-0123456789abcdef0",
		"region": "us-east-1",
		"resource_type": "aws_ec2_launch_template",
		"attributes": {
			"default_version_number": 1,
			"latest_version_number": 4,
			"imds_http_tokens": "required",
			"imds_http_endpoint": "enabled",
			"imds_http_put_hop_limit": 2,
			"instance_profile_arn": "arn:aws:iam::123456789012:instance-profile/web",
			"security_group_ids": ["sg-1", "sg-2"]
		}
	}`

	assertDecoded := func(t *testing.T, got ResourceEC2LaunchTemplateAttributes) {
		t.Helper()
		if got.DefaultVersionNumber == nil || *got.DefaultVersionNumber != 1 ||
			got.LatestVersionNumber == nil || *got.LatestVersionNumber != 4 ||
			got.IMDSHTTPPutHopLimit == nil || *got.IMDSHTTPPutHopLimit != 2 {
			t.Fatalf("versions/hop = (%v, %v, %v), want (1, 4, 2)", got.DefaultVersionNumber, got.LatestVersionNumber, got.IMDSHTTPPutHopLimit)
		}
		if got.IMDSHTTPTokens != "required" || got.IMDSHTTPEndpoint != "enabled" ||
			got.InstanceProfileARN != "arn:aws:iam::123456789012:instance-profile/web" ||
			!reflect.DeepEqual(got.SecurityGroupIDs, []string{"sg-1", "sg-2"}) {
			t.Fatalf("unexpected decoded attributes: %+v", got)
		}
	}

	t.Run("default json.Unmarshal float64 path via Resource.UnmarshalJSON", func(t *testing.T) {
		var res Resource
		if err := json.Unmarshal([]byte(rawJSON), &res); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		got, err := DecodeResourceEC2LaunchTemplateAttributes(res)
		if err != nil {
			t.Fatalf("DecodeResourceEC2LaunchTemplateAttributes: %v", err)
		}
		assertDecoded(t, got)
	})

	t.Run("json.Decoder UseNumber path via Resource.UnmarshalJSON and number-preserving map", func(t *testing.T) {
		var res Resource
		dec := json.NewDecoder(strings.NewReader(rawJSON))
		dec.UseNumber()
		if err := dec.Decode(&res); err != nil {
			t.Fatalf("dec.Decode(&res): %v", err)
		}
		got, err := DecodeResourceEC2LaunchTemplateAttributes(res)
		if err != nil {
			t.Fatalf("DecodeResourceEC2LaunchTemplateAttributes(res): %v", err)
		}
		assertDecoded(t, got)

		var rawMap map[string]any
		mapDec := json.NewDecoder(strings.NewReader(rawJSON))
		mapDec.UseNumber()
		if err := mapDec.Decode(&rawMap); err != nil {
			t.Fatalf("mapDec.Decode: %v", err)
		}
		gotNum, err := DecodeResourceEC2LaunchTemplateAttributes(Resource{Attributes: rawMap})
		if err != nil {
			t.Fatalf("DecodeResourceEC2LaunchTemplateAttributes(json.Number map): %v", err)
		}
		assertDecoded(t, gotNum)
	})
}
