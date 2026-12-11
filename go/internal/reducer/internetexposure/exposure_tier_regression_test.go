// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"reflect"
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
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
		fnRestMissingARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-rest-missing-ep"
		restMissingAPIARN := "arn:aws:apigateway:us-east-1::/restapis/api-missing-ep"
		fnIntAmbigURLARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-intlb-ambig-url"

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
			indirectResourceEnvelope("f-rest-api-missing", acct, region, "aws_apigateway_rest_api", "api-missing-ep", restMissingAPIARN, nil),
			indirectResourceEnvelope("f-fn-rest-missing", acct, region, "aws_lambda_function", fnRestMissingARN, fnRestMissingARN, nil),
			indirectResourceEnvelope("f-fn-int-ambig", acct, region, "aws_lambda_function", fnIntAmbigURLARN, fnIntAmbigURLARN, map[string]any{
				"function_url": "https://ambig-int.lambda-url.us-east-1.on.aws/",
			}),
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
			indirectRelEnvelope("r13", acct, region, "apigateway_api_integrates_with_resource", "api-missing-ep", restMissingAPIARN, fnRestMissingARN, fnRestMissingARN, "aws_lambda_function", nil),
			indirectRelEnvelope("r14", acct, region, "elbv2_target_group_targets_instance", intTGARN, intTGARN, fnIntAmbigURLARN, fnIntAmbigURLARN, "aws_lambda_function", nil),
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
		edgesByBackend := make(map[string]int)
		for _, edge := range got.EdgeRows {
			edgesByBackend[edge["backend_uid"].(string)]++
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

		// REST API with disable_execute_api_endpoint=true yields PRIVATE tier, not_exposed, indirectly_exposed=false, and 0 EXPOSED_VIA edges.
		fnRestDisUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnRestDisARN)
		if row := byUID[fnRestDisUID]; row == nil ||
			row["indirectly_exposed"] != false ||
			row["state"] != IndirectExposureStateNotExposed ||
			row["exposure_tier"] != string(ExposureTierPrivate) ||
			edgesByBackend[fnRestDisUID] != 0 {
			t.Fatalf("disabled execute_api REST Lambda row = %#v edges=%d, want indirectly_exposed=false state=%s tier=PRIVATE edges=0",
				row, edgesByBackend[fnRestDisUID], IndirectExposureStateNotExposed)
		}

		// REST API with missing endpoint_types fails closed: state=unknown, indirectly_exposed=nil, exposure_tier=nil, and 0 EXPOSED_VIA edges.
		fnRestMissingUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnRestMissingARN)
		if row := byUID[fnRestMissingUID]; row == nil ||
			row["indirectly_exposed"] != nil ||
			row["state"] != IndirectExposureStateUnknown ||
			row["exposure_tier"] != nil ||
			edgesByBackend[fnRestMissingUID] != 0 {
			t.Fatalf("missing endpoint_types REST Lambda row = %#v edges=%d, want indirectly_exposed=nil state=%s tier=nil edges=0",
				row, edgesByBackend[fnRestMissingUID], IndirectExposureStateUnknown)
		}

		// Internal LB + ambiguous Function URL fails closed: state=unknown, indirectly_exposed=nil, exposure_tier=nil (never not_exposed).
		fnIntAmbigUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnIntAmbigURLARN)
		if row := byUID[fnIntAmbigUID]; row == nil ||
			row["indirectly_exposed"] != nil ||
			row["state"] != IndirectExposureStateUnknown ||
			row["exposure_tier"] != nil ||
			edgesByBackend[fnIntAmbigUID] != 0 {
			t.Fatalf("internal LB + ambiguous Function URL Lambda row = %#v edges=%d, want indirectly_exposed=nil state=%s tier=nil edges=0",
				row, edgesByBackend[fnIntAmbigUID], IndirectExposureStateUnknown)
		}
	})
}

func TestAPIGatewayV2DisabledAndAmbiguousSuppressEdgesAndFailClosed(t *testing.T) {
	t.Parallel()

	const (
		acct   = "123456789012"
		region = "us-east-1"
		scope  = "aws:123456789012:us-east-1:apigatewayv2"
	)
	fnDisARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-http-disabled"
	fnUnkARN := "arn:aws:lambda:us-east-1:123456789012:function:fn-http-unknown-ep"

	resources := []facts.Envelope{
		indirectResourceEnvelope("f-api-dis", acct, region, "aws_apigatewayv2_api", "api-v2-dis", "", map[string]any{
			"disable_execute_api_endpoint": true,
		}),
		indirectResourceEnvelope("f-rt-dis", acct, region, "aws_apigatewayv2_route", "rt-dis", "", nil),
		indirectResourceEnvelope("f-int-dis", acct, region, "aws_apigatewayv2_integration", "int-dis", "", nil),
		indirectResourceEnvelope("f-fn-dis", acct, region, "aws_lambda_function", fnDisARN, fnDisARN, nil),
		indirectResourceEnvelope("f-api-unk", acct, region, "aws_apigatewayv2_api", "api-v2-unk", "", map[string]any{
			"endpoint_types": []string{"UNKNOWN"},
		}),
		indirectResourceEnvelope("f-rt-unk", acct, region, "aws_apigatewayv2_route", "rt-unk", "", nil),
		indirectResourceEnvelope("f-int-unk", acct, region, "aws_apigatewayv2_integration", "int-unk", "", nil),
		indirectResourceEnvelope("f-fn-unk", acct, region, "aws_lambda_function", fnUnkARN, fnUnkARN, nil),
	}
	for idx := range resources {
		resources[idx].ScopeID = scope
	}
	rels := []facts.Envelope{
		indirectRelEnvelope("r1", acct, region, "apigatewayv2_api_has_route", "api-v2-dis", "", "rt-dis", "", "aws_apigatewayv2_route", nil),
		indirectRelEnvelope("r2", acct, region, "apigatewayv2_route_uses_integration", "rt-dis", "", "int-dis", "", "aws_apigatewayv2_integration", nil),
		indirectRelEnvelope("r3", acct, region, "apigatewayv2_integration_targets_lambda", "int-dis", "", fnDisARN, fnDisARN, "aws_lambda_function", nil),
		indirectRelEnvelope("r4", acct, region, "apigatewayv2_api_has_route", "api-v2-unk", "", "rt-unk", "", "aws_apigatewayv2_route", nil),
		indirectRelEnvelope("r5", acct, region, "apigatewayv2_route_uses_integration", "rt-unk", "", "int-unk", "", "aws_apigatewayv2_integration", nil),
		indirectRelEnvelope("r6", acct, region, "apigatewayv2_integration_targets_lambda", "int-unk", "", fnUnkARN, fnUnkARN, "aws_lambda_function", nil),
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
	if len(got.EdgeRows) != 0 {
		t.Fatalf("disabled/ambiguous API Gateway v2 must emit 0 EXPOSED_VIA edges, got %+v", got.EdgeRows)
	}
	byUID := make(map[string]map[string]any, len(got.NodeRows))
	for _, row := range got.NodeRows {
		byUID[row["uid"].(string)] = row
	}
	fnDisUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnDisARN)
	if row := byUID[fnDisUID]; row == nil ||
		row["indirectly_exposed"] != false ||
		row["state"] != IndirectExposureStateNotExposed ||
		row["exposure_tier"] != string(ExposureTierPrivate) {
		t.Fatalf("disabled HTTP v2 Lambda row = %#v, want indirectly_exposed=false state=%s tier=PRIVATE", row, IndirectExposureStateNotExposed)
	}
	fnUnkUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", fnUnkARN)
	if row := byUID[fnUnkUID]; row == nil ||
		row["indirectly_exposed"] != nil ||
		row["state"] != IndirectExposureStateUnknown ||
		row["exposure_tier"] != nil {
		t.Fatalf("ambiguous HTTP v2 Lambda row = %#v, want indirectly_exposed=nil state=%s tier=nil", row, IndirectExposureStateUnknown)
	}
}
