// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"reflect"
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
)

func TestExtractOpenPortsFromSGRuleRejectsICMPAndAllowsTCPUDP(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		proto string
		from  int32
		to    int32
		want  []int
	}{
		{name: "tcp allowed", proto: "tcp", from: 443, to: 443, want: []int{443}},
		{name: "TCP uppercase allowed", proto: "TCP", from: 80, to: 80, want: []int{80}},
		{name: "udp allowed", proto: "udp", from: 53, to: 53, want: []int{53}},
		{name: "protocol 6 tcp allowed", proto: "6", from: 22, to: 22, want: []int{22}},
		{name: "protocol 17 udp allowed", proto: "17", from: 123, to: 123, want: []int{123}},
		{name: "icmp rejected", proto: "icmp", from: 8, to: 8, want: nil},
		{name: "icmpv6 rejected", proto: "icmpv6", from: 128, to: 128, want: nil},
		{name: "protocol 1 icmp rejected", proto: "1", from: 8, to: 8, want: nil},
		{name: "protocol 58 icmpv6 rejected", proto: "58", from: 128, to: 128, want: nil},
		{name: "empty protocol rejected", proto: "", from: 80, to: 80, want: nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := extractOpenPortsFromSGRule(awsv1.SecurityGroupRule{
				IPProtocol: tc.proto,
				FromPort:   i32Ptr(tc.from),
				ToPort:     i32Ptr(tc.to),
			})
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("extractOpenPortsFromSGRule(%s) = %v, want %v", tc.proto, got, tc.want)
			}
		})
	}
}

func TestLambdaTriggerFailClosedAndRealCollectorShapes(t *testing.T) {
	t.Parallel()

	t.Run("unit fail-closed on REST empty/unrecognized, HTTP UNKNOWN, CloudFront nil Enabled", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			trig      LambdaTrigger
			wantTier  ExposureTier
			wantAmbig bool
		}{
			{name: "REST empty endpoint type fails closed", trig: LambdaTrigger{Kind: LambdaTriggerAPIGatewayREST}, wantAmbig: true},
			{name: "REST unrecognized endpoint type fails closed", trig: LambdaTrigger{Kind: LambdaTriggerAPIGatewayREST, EndpointType: "INTERNAL"}, wantAmbig: true},
			{name: "REST EDGE execute disabled is PRIVATE", trig: LambdaTrigger{Kind: LambdaTriggerAPIGatewayREST, EndpointType: "EDGE", DisableExecuteAPIEndpoint: true}, wantTier: ExposureTierPrivate},
			{name: "REST REGIONAL public", trig: LambdaTrigger{Kind: LambdaTriggerAPIGatewayREST, EndpointType: "REGIONAL"}, wantTier: ExposureTierPublicViaLBReachable},
			{name: "HTTP UNKNOWN endpoint type fails closed", trig: LambdaTrigger{Kind: LambdaTriggerAPIGatewayHTTP, EndpointType: "UNKNOWN"}, wantAmbig: true},
			{name: "HTTP unrecognized endpoint type fails closed", trig: LambdaTrigger{Kind: LambdaTriggerAPIGatewayHTTP, EndpointType: "CUSTOM"}, wantAmbig: true},
			{name: "CloudFront nil Enabled fails closed", trig: LambdaTrigger{Kind: LambdaTriggerCloudFront}, wantAmbig: true},
		}
		for _, tc := range cases {
			got := DeriveLambdaExposure(LambdaExposureInput{Triggers: []LambdaTrigger{tc.trig}})
			if got.Tier != tc.wantTier || got.Ambiguous != tc.wantAmbig {
				t.Fatalf("%s: got (%q, ambig=%v), want (%q, ambig=%v)", tc.name, got.Tier, got.Ambiguous, tc.wantTier, tc.wantAmbig)
			}
		}
	})

	t.Run("indirect extraction handles multi-listener ports, public Function URL + internal LB, private non-VPC Lambda, and APIGW attrs", func(t *testing.T) {
		t.Parallel()
		const (
			acct   = "123456789012"
			region = "us-east-1"
			scope  = "aws:123456789012:us-east-1:all"
		)
		albARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/multi/111"
		intALBARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/internal/222"
		lis80ARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/multi/111/l80"
		lis443ARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/multi/111/l443"
		lis8443ARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/multi/111/l8443"
		intLisARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/internal/222/l80"
		tgARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/multi/111"
		intTGARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/internal/222"
		fnMultiARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-multi"
		fnComboARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-url-and-intlb"
		fnNonVPCARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-non-vpc-priv"
		fnRestDisARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-rest-disabled"
		restAPIARN := "arn:aws:apigateway:us-east-1::/restapis/api-disabled"

		resources := []facts.Envelope{
			indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{"scheme": "internet-facing", "type": "application"}),
			indirectResourceEnvelope("f-int-alb", acct, region, "aws_elbv2_load_balancer", intALBARN, intALBARN, map[string]any{"scheme": "internal", "type": "application"}),
			indirectResourceEnvelope("f-l80", acct, region, "aws_elbv2_listener", lis80ARN, lis80ARN, map[string]any{"port": 80, "protocol": "HTTP"}),
			indirectResourceEnvelope("f-l443", acct, region, "aws_elbv2_listener", lis443ARN, lis443ARN, map[string]any{"port": 443, "protocol": "HTTPS"}),
			indirectResourceEnvelope("f-l8443", acct, region, "aws_elbv2_listener", lis8443ARN, lis8443ARN, map[string]any{"port": 8443, "protocol": "HTTPS"}),
			indirectResourceEnvelope("f-int-l", acct, region, "aws_elbv2_listener", intLisARN, intLisARN, map[string]any{"port": 80, "protocol": "HTTP"}),
			indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, map[string]any{"target_type": "instance"}),
			indirectResourceEnvelope("f-int-tg", acct, region, "aws_elbv2_target_group", intTGARN, intTGARN, map[string]any{"target_type": "lambda"}),
			indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-multi", ec2ARN(acct, region, "i-multi"), nil),
			indirectResourceEnvelope("f-fn-multi", acct, region, "aws_lambda_function", fnMultiARN, fnMultiARN, nil),
			indirectResourceEnvelope("f-fn-combo", acct, region, "aws_lambda_function", fnComboARN, fnComboARN, map[string]any{
				"function_url":           "https://combo.lambda-url.us-east-1.on.aws/",
				"function_url_auth_type": "NONE",
			}),
			indirectResourceEnvelope("f-fn-nonvpc", acct, region, "aws_lambda_function", fnNonVPCARN, fnNonVPCARN, nil),
			indirectResourceEnvelope("f-rest-api", acct, region, "aws_apigateway_rest_api", "api-disabled", restAPIARN, map[string]any{
				"endpoint_types":               []string{"REGIONAL"},
				"disable_execute_api_endpoint": true,
			}),
			indirectResourceEnvelope("f-fn-rest-dis", acct, region, "aws_lambda_function", fnRestDisARN, fnRestDisARN, nil),
		}
		for idx := range resources {
			resources[idx].ScopeID = scope
		}
		rels := []facts.Envelope{
			indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lis80ARN, lis80ARN, "aws_elbv2_listener", nil),
			indirectRelEnvelope("r2", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lis443ARN, lis443ARN, "aws_elbv2_listener", nil),
			indirectRelEnvelope("r3", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lis8443ARN, lis8443ARN, "aws_elbv2_listener", nil),
			indirectRelEnvelope("r4", acct, region, "elbv2_listener_routes_to_target_group", lis80ARN, lis80ARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
			indirectRelEnvelope("r5", acct, region, "elbv2_listener_routes_to_target_group", lis443ARN, lis443ARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
			indirectRelEnvelope("r6", acct, region, "elbv2_listener_routes_to_target_group", lis8443ARN, lis8443ARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
			indirectRelEnvelope("r7", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-multi", ec2ARN(acct, region, "i-multi"), "aws_ec2_instance", nil),
			indirectRelEnvelope("r8", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, fnMultiARN, fnMultiARN, "aws_lambda_function", nil),
			indirectRelEnvelope("r9", acct, region, "elbv2_load_balancer_has_listener", intALBARN, intALBARN, intLisARN, intLisARN, "aws_elbv2_listener", nil),
			indirectRelEnvelope("r10", acct, region, "elbv2_listener_routes_to_target_group", intLisARN, intLisARN, intTGARN, intTGARN, "aws_elbv2_target_group", nil),
			indirectRelEnvelope("r11", acct, region, "elbv2_target_group_targets_instance", intTGARN, intTGARN, fnComboARN, fnComboARN, "aws_lambda_function", nil),
			indirectRelEnvelope("r12", acct, region, "apigateway_api_integrates_with_resource", "api-disabled", restAPIARN, fnRestDisARN, fnRestDisARN, "aws_lambda_function", nil),
		}

		got, err := ExtractIndirectExposureRows(IndirectExposureInput{
			ScopeID:               scope,
			GenerationID:          "gen-1",
			ResourceEnvelopes:     resources,
			RelationshipEnvelopes: rels,
		})
		if err != nil {
			t.Fatalf("ExtractIndirectExposureRows() error = %v", err)
		}
		byUID := make(map[string]map[string]any, len(got.NodeRows))
		for _, row := range got.NodeRows {
			byUID[row["uid"].(string)] = row
		}

		// Multi-listener EC2 & Lambda preserve ALL 3 listener ports [80, 443, 8443].
		ec2UID := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", "i-multi")
		if row := byUID[ec2UID]; row == nil || !reflect.DeepEqual(row["open_internet_ports"], []int{80, 443, 8443}) {
			t.Fatalf("multi-listener EC2 row = %#v, want ports [80 443 8443]", row)
		}
		fnMultiUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnMultiARN)
		if row := byUID[fnMultiUID]; row == nil || !reflect.DeepEqual(row["open_internet_ports"], []int{80, 443, 8443}) {
			t.Fatalf("multi-listener Lambda row = %#v, want ports [80 443 8443]", row)
		}

		// Public Function URL + internal LB must emit exposed (never contradictory not_exposed + PUBLIC-VIA-LB+REACHABLE).
		fnComboUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnComboARN)
		if row := byUID[fnComboUID]; row == nil ||
			row["indirectly_exposed"] != true ||
			row["state"] != IndirectExposureStateExposed ||
			row["exposure_tier"] != string(ExposureTierPublicViaLBReachable) {
			t.Fatalf("public Function URL + internal LB row = %#v, want indirectly_exposed=true state=%s tier=%s",
				row, IndirectExposureStateExposed, ExposureTierPublicViaLBReachable)
		}

		// Non-VPC private Lambda with no triggers is included as PRIVATE with waf_posture=unknown.
		fnNonVPCUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnNonVPCARN)
		if row := byUID[fnNonVPCUID]; row == nil ||
			row["exposure_tier"] != string(ExposureTierPrivate) ||
			row["waf_posture"] != WAFPostureUnknown {
			t.Fatalf("non-VPC private Lambda row = %#v, want tier=PRIVATE waf_posture=unknown", row)
		}

		// REST API with disable_execute_api_endpoint=true yields PRIVATE tier.
		fnRestDisUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnRestDisARN)
		if row := byUID[fnRestDisUID]; row == nil || row["exposure_tier"] != string(ExposureTierPrivate) {
			t.Fatalf("disabled execute_api REST Lambda row = %#v, want tier=PRIVATE", row)
		}
	})
}

func TestECRImageExposureRealCollectorShapesAndUnknownFailClosed(t *testing.T) {
	t.Parallel()

	const (
		acct       = "123456789012"
		region     = "us-east-1"
		scope      = "aws:123456789012:us-east-1:ecr"
		digStopped = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		digLambda  = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		digECSImg  = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		digUnused  = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	)

	// Mixed unknown + PRIVATE fails closed, while unknown + PUBLIC-DIRECT+REACHABLE cannot be outranked.
	mixedFailClosed := DeriveECRImageExposure(ECRImageExposureInput{
		ImageUID:    "img-mixed",
		ImageDigest: digECSImg,
		References: []ECRRuntimeReference{
			{Kind: ECRRuntimeRefLambda, WorkloadUID: "fn-1", ImageDigest: digECSImg, Active: true, ExposureTier: ExposureTierPublicViaLBReachable, OpenInternetPorts: []int{443}},
			{Kind: ECRRuntimeRefECSTask, WorkloadUID: "task-unk", ImageDigest: digECSImg, Active: true, ExposureTier: ""},
		},
	})
	if !mixedFailClosed.Ambiguous || mixedFailClosed.Tier != "" || mixedFailClosed.Reason != "runtime_reference_exposure_unknown" {
		t.Fatalf("unknown active ref alongside PUBLIC-VIA-LB+REACHABLE = %+v, want ambiguous/runtime_reference_exposure_unknown", mixedFailClosed)
	}
	maxTierWins := DeriveECRImageExposure(ECRImageExposureInput{
		ImageUID:    "img-max",
		ImageDigest: digECSImg,
		References: []ECRRuntimeReference{
			{Kind: ECRRuntimeRefKubernetes, WorkloadUID: "k8s-pub", ImageDigest: digECSImg, Active: true, ExposureTier: ExposureTierPublicDirectReachable, OpenInternetPorts: []int{80}},
			{Kind: ECRRuntimeRefECSTask, WorkloadUID: "task-unk", ImageDigest: digECSImg, Active: true, ExposureTier: ""},
		},
	})
	if maxTierWins.Ambiguous || maxTierWins.Tier != ExposureTierPublicDirectReachable {
		t.Fatalf("unknown active ref alongside max tier PUBLIC-DIRECT+REACHABLE = %+v, want PUBLIC-DIRECT+REACHABLE", maxTierWins)
	}

	// Real collector shapes:
	// 1) ECS task with top-level State="STOPPED" (ecs/scanner.go:252) must be inactive -> UNUSED_IN_RUNTIME.
	// 2) Lambda with resolved_image_uri (lambda/scanner.go:195) must resolve digest.
	// 3) ECS task with containers[].image="@sha256:..." must resolve digest.
	// 4) Real aws_image_reference facts (cloud.AWSImageReferenceFactKind) via ExtractIndirectExposureFromMixed.
	resources := []facts.Envelope{
		{
			FactID:   "f-ecs-stopped-state",
			ScopeID:  scope,
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    acct,
				"region":        region,
				"resource_type": "aws_ecs_task",
				"resource_id":   "task-stopped-top-state",
				"state":         "STOPPED",
				"attributes": map[string]any{
					"exposure_tier": string(ExposureTierPublicDirectReachable),
					"containers": []any{
						map[string]any{"image": "123456789012.dkr.ecr.us-east-1.amazonaws.com/app@" + digStopped},
					},
				},
			},
		},
		{
			FactID:   "f-lambda-resolved-uri",
			ScopeID:  scope,
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    acct,
				"region":        region,
				"resource_type": "aws_lambda_function",
				"resource_id":   "arn:aws:lambda:us-east-1:123456789012:function:fn-resolved",
				"arn":           "arn:aws:lambda:us-east-1:123456789012:function:fn-resolved",
				"attributes": map[string]any{
					"resolved_image_uri":     "123456789012.dkr.ecr.us-east-1.amazonaws.com/fn@" + digLambda,
					"function_url":           "https://res.lambda-url.us-east-1.on.aws/",
					"function_url_auth_type": "NONE",
				},
			},
		},
		{
			FactID:   "f-ecs-containers-image",
			ScopeID:  scope,
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    acct,
				"region":        region,
				"resource_type": "aws_ecs_task",
				"resource_id":   "task-running-containers-image",
				"state":         "RUNNING",
				"attributes": map[string]any{
					"exposure_tier":       string(ExposureTierPublicViaLBReachable),
					"open_internet_ports": []int{8080},
					"containers": []any{
						map[string]any{"image": "123456789012.dkr.ecr.us-east-1.amazonaws.com/svc@" + digECSImg},
					},
				},
			},
		},
	}

	imageRefEnvs := []facts.Envelope{
		{
			FactID:   "f-imgref-stopped",
			ScopeID:  scope,
			FactKind: cloud.AWSImageReferenceFactKind,
			Payload: map[string]any{
				"account_id":      acct,
				"region":          region,
				"repository_name": "app",
				"image_digest":    digStopped,
				"manifest_digest": digStopped,
			},
		},
		{
			FactID:   "f-imgref-lambda",
			ScopeID:  scope,
			FactKind: cloud.AWSImageReferenceFactKind,
			Payload: map[string]any{
				"account_id":      acct,
				"region":          region,
				"repository_name": "fn",
				"image_digest":    digLambda,
				"manifest_digest": digLambda,
			},
		},
		{
			FactID:   "f-imgref-ecs",
			ScopeID:  scope,
			FactKind: cloud.AWSImageReferenceFactKind,
			Payload: map[string]any{
				"account_id":      acct,
				"region":          region,
				"repository_name": "svc",
				"image_digest":    digECSImg,
				"manifest_digest": digECSImg,
			},
		},
		{
			FactID:   "f-imgref-unused",
			ScopeID:  scope,
			FactKind: cloud.AWSImageReferenceFactKind,
			Payload: map[string]any{
				"account_id":      acct,
				"region":          region,
				"repository_name": "unused",
				"image_digest":    digUnused,
				"manifest_digest": digUnused,
			},
		},
	}

	got, err := ExtractIndirectExposureFromMixed(scope, "gen-1", resources, nil, nil, imageRefEnvs)
	if err != nil {
		t.Fatalf("ExtractIndirectExposureFromMixed() error = %v", err)
	}
	byUID := make(map[string]map[string]any, len(got.NodeRows))
	for _, row := range got.NodeRows {
		byUID[row["uid"].(string)] = row
	}

	assertImg := func(digest string, wantTier ExposureTier, wantPorts []int) {
		t.Helper()
		uid := cloudjoin.CloudResourceUID(acct, region, "aws_ecr_image", digest)
		row := byUID[uid]
		if row == nil || row["exposure_tier"] != string(wantTier) || !reflect.DeepEqual(row["open_internet_ports"], wantPorts) {
			t.Fatalf("aws_image_reference %s row = %#v, want tier=%s ports=%v", digest, row, wantTier, wantPorts)
		}
	}

	assertImg(digStopped, ExposureTierUnusedInRuntime, []int{})
	assertImg(digLambda, ExposureTierPublicViaLBReachable, []int{443})
	assertImg(digECSImg, ExposureTierPublicViaLBReachable, []int{8080})
	assertImg(digUnused, ExposureTierUnusedInRuntime, []int{})

	// Verify status="TERMINATED" marks workload inactive and scope filtering on aws_image_reference.
	if isWorkloadActive(indirectResource{attrs: map[string]any{"status": "TERMINATED"}}) {
		t.Fatal("isWorkloadActive(status=TERMINATED) = true, want false")
	}
	if !isWorkloadActive(indirectResource{attrs: map[string]any{"status": "ACTIVE"}}) {
		t.Fatal("isWorkloadActive(status=ACTIVE) = false, want true")
	}

	const digForeign = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	const digUnscoped = "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	foreignAndUnscoped := []facts.Envelope{
		{
			FactID:   "f-imgref-foreign",
			ScopeID:  "aws:123456789012:us-west-2:ecr",
			FactKind: cloud.AWSImageReferenceFactKind,
			Payload: map[string]any{
				"account_id": acct, "region": region, "repository_name": "foreign",
				"image_digest": digForeign, "manifest_digest": digForeign,
			},
		},
		{
			FactID:   "f-imgref-unscoped",
			ScopeID:  "",
			FactKind: cloud.AWSImageReferenceFactKind,
			Payload: map[string]any{
				"account_id": acct, "region": region, "repository_name": "unscoped",
				"image_digest": digUnscoped, "manifest_digest": digUnscoped,
			},
		},
	}
	scopedRes, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:                 scope,
		GenerationID:            "gen-1",
		ImageReferenceEnvelopes: foreignAndUnscoped,
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows(scoped) error = %v", err)
	}
	if len(scopedRes.NodeRows) != 1 || scopedRes.NodeRows[0]["uid"] != cloudjoin.CloudResourceUID(acct, region, "aws_ecr_image", digUnscoped) {
		t.Fatalf("scoped aws_image_reference rows = %#v, want only unscoped digest (foreign excluded)", scopedRes.NodeRows)
	}
	unscopedRes, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:                 "",
		GenerationID:            "gen-1",
		ImageReferenceEnvelopes: foreignAndUnscoped,
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows(unscoped) error = %v", err)
	}
	if len(unscopedRes.NodeRows) != 2 {
		t.Fatalf("unscoped aws_image_reference rows = %d, want 2", len(unscopedRes.NodeRows))
	}
}
