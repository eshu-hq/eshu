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

func i32Ptr(v int32) *int32 { return &v }

func TestExtractOpenPortsFromSGRuleBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rule awsv1.SecurityGroupRule
		want []int
	}{
		{
			name: "all ports flag returns nil",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(80), ToPort: i32Ptr(80), IsAllPorts: boolPtr(true)},
			want: nil,
		},
		{
			name: "all protocols flag returns nil",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(80), ToPort: i32Ptr(80), IsAllProtocols: boolPtr(true)},
			want: nil,
		},
		{
			name: "protocol -1 returns nil",
			rule: awsv1.SecurityGroupRule{IPProtocol: "-1", FromPort: i32Ptr(80), ToPort: i32Ptr(80)},
			want: nil,
		},
		{
			name: "nil port pointers return nil",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp"},
			want: nil,
		},
		{
			name: "port zero below min returns nil",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(0), ToPort: i32Ptr(80)},
			want: nil,
		},
		{
			name: "inverted range returns nil",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(443), ToPort: i32Ptr(80)},
			want: nil,
		},
		{
			name: "port above 65535 returns nil",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(65535), ToPort: i32Ptr(65536)},
			want: nil,
		},
		{
			name: "range of 65 ports exceeds expansion cap",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(1000), ToPort: i32Ptr(1064)},
			want: nil,
		},
		{
			name: "range of 64 ports at cap expands inclusively",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(1000), ToPort: i32Ptr(1063)},
			want: func() []int {
				out := make([]int, 0, 64)
				for p := 1000; p <= 1063; p++ {
					out = append(out, p)
				}
				return out
			}(),
		},
		{
			name: "boundary ports 1 and 65535 accepted",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(1), ToPort: i32Ptr(1)},
			want: []int{1},
		},
		{
			name: "max boundary port 65535 accepted",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(65535), ToPort: i32Ptr(65535)},
			want: []int{65535},
		},
		{
			name: "small range expands sorted",
			rule: awsv1.SecurityGroupRule{IPProtocol: "tcp", FromPort: i32Ptr(8000), ToPort: i32Ptr(8002)},
			want: []int{8000, 8001, 8002},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := extractOpenPortsFromSGRule(tc.rule)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("extractOpenPortsFromSGRule() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFormatNodeRowExposureTiers(t *testing.T) {
	t.Parallel()

	tally := formatNodeRowExposureTiers([]map[string]any{
		{"exposure_tier": string(ExposureTierPublicViaLBReachable)},
		{"exposure_tier": ""},
		{"exposure_tier": string(ExposureTierPublicViaLBReachable)},
		{"exposure_tier": string(ExposureTierUnusedInRuntime)},
	})
	if tally != "PUBLIC-VIA-LB+REACHABLE=2,UNUSED_IN_RUNTIME=1" {
		t.Fatalf("formatNodeRowExposureTiers() = %q, want PUBLIC-VIA-LB+REACHABLE=2,UNUSED_IN_RUNTIME=1", tally)
	}
}

func TestLambdaTriggerEdgeCasesAndPartialReachability(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     LambdaExposureInput
		wantTier  ExposureTier
		wantPorts []int
		wantAmbig bool
	}{
		{
			name: "unknown trigger kind fails closed",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerKind("custom")}},
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name: "APIGW REST UNKNOWN endpoint type fails closed",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerAPIGatewayREST, EndpointType: "UNKNOWN"}},
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name: "APIGW REST default port 0 resolves to 443 and partial yields PUBLIC-VIA-LB",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerAPIGatewayREST, EndpointType: "EDGE", ReachabilityPartial: true}},
			},
			wantTier:  ExposureTierPublicViaLB,
			wantPorts: []int{443},
		},
		{
			name: "APIGW HTTP disabled execute endpoint is PRIVATE",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerAPIGatewayHTTP, DisableExecuteAPIEndpoint: true}},
			},
			wantTier:  ExposureTierPrivate,
			wantPorts: []int{},
		},
		{
			name: "APIGW HTTP partial reachability defaults to port 443",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerAPIGatewayHTTP, ReachabilityPartial: true}},
			},
			wantTier:  ExposureTierPublicViaLB,
			wantPorts: []int{443},
		},
		{
			name: "Function URL NONE with partial reachability yields PUBLIC-VIA-LB",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerFunctionURL, AuthType: "NONE", ReachabilityPartial: true}},
			},
			wantTier:  ExposureTierPublicViaLB,
			wantPorts: []int{443},
		},
		{
			name: "CloudFront disabled is PRIVATE",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerCloudFront, Enabled: boolPtr(false)}},
			},
			wantTier:  ExposureTierPrivate,
			wantPorts: []int{},
		},
		{
			name: "CloudFront partial reachability yields PUBLIC-VIA-LB on 443",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerCloudFront, Enabled: boolPtr(true), ReachabilityPartial: true}},
			},
			wantTier:  ExposureTierPublicViaLB,
			wantPorts: []int{443},
		},
		{
			name: "ALB internet-facing without port falls back to PUBLIC-VIA-LB",
			input: LambdaExposureInput{
				Triggers: []LambdaTrigger{{Kind: LambdaTriggerALB, LBScheme: "internet-facing"}},
			},
			wantTier:  ExposureTierPublicViaLB,
			wantPorts: []int{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DeriveLambdaExposure(tc.input)
			if got.Tier != tc.wantTier || got.Ambiguous != tc.wantAmbig || !reflect.DeepEqual(got.OpenInternetPorts, tc.wantPorts) {
				t.Fatalf("DeriveLambdaExposure() = %+v, want tier=%q ports=%v ambig=%v", got, tc.wantTier, tc.wantPorts, tc.wantAmbig)
			}
		})
	}
}

func TestIndirectLambdaFunctionURLConfigVPCAndAmbiguousNodeRows(t *testing.T) {
	t.Parallel()

	const (
		account = "123456789012"
		region  = "us-east-1"
	)

	resEnvs := []facts.Envelope{
		// Lambda with function_url_config nested map -> PUBLIC-VIA-LB+REACHABLE.
		{
			FactID:   "f-fn-nested",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_lambda_function",
				"resource_id":   "arn:aws:lambda:us-east-1:123456789012:function:fn-nested",
				"arn":           "arn:aws:lambda:us-east-1:123456789012:function:fn-nested",
				"attributes": map[string]any{
					"function_url_config": map[string]any{
						"function_url": "https://nested.lambda-url.us-east-1.on.aws/",
						"auth_type":    "NONE",
					},
				},
			},
		},
		// Lambda in VPC with no public trigger -> PRIVATE.
		{
			FactID:   "f-fn-vpc",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_lambda_function",
				"resource_id":   "arn:aws:lambda:us-east-1:123456789012:function:fn-vpc",
				"attributes": map[string]any{
					"vpc_config": map[string]any{"vpc_id": "vpc-01234567"},
				},
			},
		},
		// Lambda with Function URL missing auth_type -> unknown/ambiguous with nil indirectly_exposed.
		{
			FactID:   "f-fn-ambig",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_lambda_function",
				"resource_id":   "arn:aws:lambda:us-east-1:123456789012:function:fn-ambig",
				"attributes": map[string]any{
					"function_url": "https://ambig.lambda-url.us-east-1.on.aws/",
				},
			},
		},
	}

	got, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:           "scope-1",
		GenerationID:      "gen-1",
		ResourceEnvelopes: resEnvs,
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows() error = %v", err)
	}

	byUID := make(map[string]map[string]any, len(got.NodeRows))
	for _, row := range got.NodeRows {
		byUID[row["uid"].(string)] = row
	}

	assertRow := func(uid, wantState string, wantExposed any, wantTier ExposureTier, wantPorts []int) {
		t.Helper()
		row := byUID[uid]
		if row == nil {
			t.Fatalf("missing node row for %s", uid)
		}
		var wantTierVal any
		if wantTier != "" {
			wantTierVal = string(wantTier)
		}
		if row["state"] != wantState || row["indirectly_exposed"] != wantExposed || row["origin_bypass_risk"] != false || row["exposure_tier"] != wantTierVal || !reflect.DeepEqual(row["open_internet_ports"], wantPorts) {
			t.Fatalf("row[%s] = state=%v exposed=%#v tier=%#v ports=%v, want state=%s exposed=%#v tier=%#v ports=%v",
				uid, row["state"], row["indirectly_exposed"], row["exposure_tier"], row["open_internet_ports"],
				wantState, wantExposed, wantTierVal, wantPorts)
		}
	}

	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_lambda_function", "arn:aws:lambda:us-east-1:123456789012:function:fn-nested"), IndirectExposureStateExposed, true, ExposureTierPublicViaLBReachable, []int{443})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_lambda_function", "arn:aws:lambda:us-east-1:123456789012:function:fn-vpc"), IndirectExposureStateNotExposed, false, ExposureTierPrivate, []int{})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_lambda_function", "arn:aws:lambda:us-east-1:123456789012:function:fn-ambig"), IndirectExposureStateUnknown, nil, "", []int{})
}
