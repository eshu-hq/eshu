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

func TestNormalizeSHA256DigestBoundariesAndFormatNodeRowExposureTiers(t *testing.T) {
	t.Parallel()

	const validHex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	valid := []struct {
		raw  string
		want string
	}{
		{"sha256:" + validHex64, "sha256:" + validHex64},
		{"  SHA256:ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789  ", "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"},
	}
	for _, tc := range valid {
		got, ok := NormalizeSHA256Digest(tc.raw)
		if !ok || got != tc.want {
			t.Fatalf("NormalizeSHA256Digest(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
	}
	invalid := []string{
		"",
		"sha256:",
		"sha256:09af",
		"sha256:" + validHex64[:63],
		"sha256:" + validHex64 + "0",
		"md5:" + validHex64,
		"sha256:/" + validHex64[1:],
		"sha256::" + validHex64[1:],
		"sha256:`" + validHex64[1:],
		"sha256:g" + validHex64[1:],
		"repo:latest",
	}
	for _, raw := range invalid {
		if got, ok := NormalizeSHA256Digest(raw); ok || got != "" {
			t.Fatalf("NormalizeSHA256Digest(%q) = (%q, %v), want (\"\", false)", raw, got, ok)
		}
	}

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

func TestExtractIndirectExposureECSTaskKubernetesLambdaAndECRIntegration(t *testing.T) {
	t.Parallel()

	const (
		account      = "123456789012"
		region       = "us-east-1"
		ecsDigest    = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		k8sDigest    = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
		stoppedDig   = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
		lambdaURIDig = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
	)

	resEnvs := []facts.Envelope{
		// Active ECS task referencing ecsDigest via containers[].image_digest.
		{
			FactID:   "f-ecs-active",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecs_task",
				"resource_id":   "task-active",
				"attributes": map[string]any{
					"last_status": "RUNNING",
					"containers": []any{
						map[string]any{"image_digest": ecsDigest},
					},
				},
			},
		},
		// Stopped ECS task referencing stoppedDig -> MUST NOT confer exposure.
		{
			FactID:   "f-ecs-stopped",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecs_task",
				"resource_id":   "task-stopped",
				"attributes": map[string]any{
					"last_status":         "STOPPED",
					"exposure_tier":       string(ExposureTierPublicDirectReachable),
					"open_internet_ports": []int{443},
					"containers": []any{
						map[string]any{"image_digest": stoppedDig},
					},
				},
			},
		},
		// Active K8s WorkloadInstance referencing k8sDigest via image @sha256: with []any ports.
		{
			FactID:   "f-k8s-active",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "WorkloadInstance",
				"resource_id":   "k8s-api",
				"attributes": map[string]any{
					"active":              true,
					"image":               "123456789012.dkr.ecr.us-east-1.amazonaws.com/api@" + k8sDigest,
					"exposure_tier":       string(ExposureTierPublicDirectReachable),
					"open_internet_ports": []any{float64(8443), int64(80), int(443)},
				},
			},
		},
		// Inactive K8s WorkloadInstance referencing stoppedDig via active=false.
		{
			FactID:   "f-k8s-inactive",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "WorkloadInstance",
				"resource_id":   "k8s-dead",
				"attributes": map[string]any{
					"active":        false,
					"image_digest":  stoppedDig,
					"exposure_tier": string(ExposureTierPublicDirectReachable),
				},
			},
		},
		// Lambda with function_url_config nested map and image_uri @sha256: digest.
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
					"image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/fn@" + lambdaURIDig,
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
		// Lambda with Function URL missing auth_type -> unknown/ambiguous.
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
		// ECR images: ecsDigest (PRIVATE via ECS), k8sDigest (PUBLIC-DIRECT+REACHABLE via K8s),
		// stoppedDig (UNUSED_IN_RUNTIME), lambdaURIDig (resource_id fallback, PUBLIC-VIA-LB+REACHABLE),
		// and malformed digest image (unknown).
		{
			FactID:   "f-ecr-ecs",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecr_image",
				"resource_id":   ecsDigest,
				"attributes":    map[string]any{"image_digest": ecsDigest},
			},
		},
		{
			FactID:   "f-ecr-k8s",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecr_image",
				"resource_id":   k8sDigest,
				"attributes":    map[string]any{"image_digest": k8sDigest},
			},
		},
		{
			FactID:   "f-ecr-stopped",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecr_image",
				"resource_id":   stoppedDig,
				"attributes":    map[string]any{"image_digest": stoppedDig},
			},
		},
		{
			FactID:   "f-ecr-lambda-fallback",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecr_image",
				"resource_id":   lambdaURIDig,
			},
		},
		{
			FactID:   "f-ecr-invalid",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecr_image",
				"resource_id":   "not-a-digest",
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

	assertRow := func(uid, wantState string, wantExposed bool, wantTier ExposureTier, wantPorts []int) {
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
			t.Fatalf("row[%s] = state=%v exposed=%v tier=%#v ports=%v, want state=%s exposed=%v tier=%#v ports=%v",
				uid, row["state"], row["indirectly_exposed"], row["exposure_tier"], row["open_internet_ports"],
				wantState, wantExposed, wantTierVal, wantPorts)
		}
	}

	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", ecsDigest), IndirectExposureStateUnknown, false, "", []int{})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", k8sDigest), IndirectExposureStateExposed, true, ExposureTierPublicDirectReachable, []int{80, 443, 8443})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", stoppedDig), IndirectExposureStateNotExposed, false, ExposureTierUnusedInRuntime, []int{})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", lambdaURIDig), IndirectExposureStateExposed, true, ExposureTierPublicViaLBReachable, []int{443})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", "not-a-digest"), IndirectExposureStateUnknown, false, "", []int{})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_lambda_function", "arn:aws:lambda:us-east-1:123456789012:function:fn-vpc"), IndirectExposureStateNotExposed, false, ExposureTierPrivate, []int{})
	assertRow(cloudjoin.CloudResourceUID(account, region, "aws_lambda_function", "arn:aws:lambda:us-east-1:123456789012:function:fn-ambig"), IndirectExposureStateUnknown, false, "", []int{})
}
