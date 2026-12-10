// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
)

func TestDeriveLambdaExposureCoversAllFiveTriggersNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     LambdaExposureInput
		wantTier  ExposureTier
		wantPorts []int
		wantAmbig bool
	}{
		{
			name: "API Gateway REST API public trigger",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-rest",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerAPIGatewayREST, EndpointType: "REGIONAL", Port: 443},
				},
			},
			wantTier:  ExposureTierPublicViaLBReachable,
			wantPorts: []int{443},
		},
		{
			name: "API Gateway v2 HTTP API public trigger",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-http",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerAPIGatewayHTTP, Port: 443},
				},
			},
			wantTier:  ExposureTierPublicViaLBReachable,
			wantPorts: []int{443},
		},
		{
			name: "Lambda Function URL with AuthType NONE is public reachable",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-url-open",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerFunctionURL, AuthType: "NONE", FunctionURL: "https://abc.lambda-url.us-east-1.on.aws/"},
				},
			},
			wantTier:  ExposureTierPublicViaLBReachable,
			wantPorts: []int{443},
		},
		{
			name: "CloudFront distribution enabled origin",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-cf",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerCloudFront, Enabled: boolPtr(true)},
				},
			},
			wantTier:  ExposureTierPublicViaLBReachable,
			wantPorts: []int{443},
		},
		{
			name: "internet-facing ALB target group with listener ports",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-alb",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerALB, LBScheme: "internet-facing", Port: 8443},
					{Kind: LambdaTriggerALB, LBScheme: "internet-facing", Port: 443},
				},
			},
			wantTier:  ExposureTierPublicViaLBReachable,
			wantPorts: []int{443, 8443},
		},
		{
			name: "internet-facing ALB with partial reachability yields PUBLIC-VIA-LB",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-alb-partial",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerALB, LBScheme: "internet-facing", ReachabilityPartial: true},
				},
			},
			wantTier:  ExposureTierPublicViaLB,
			wantPorts: []int{},
		},
		{
			name: "negative: private VPC Lambda with no public trigger",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-vpc",
				InVPC:       true,
			},
			wantTier:  ExposureTierPrivate,
			wantPorts: []int{},
		},
		{
			name: "negative: IAM-auth-restricted Function URL without public exposure",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-url-iam",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerFunctionURL, AuthType: "AWS_IAM", FunctionURL: "https://iam.lambda-url.us-east-1.on.aws/"},
				},
			},
			wantTier:  ExposureTierPrivate,
			wantPorts: []int{},
		},
		{
			name: "negative: internal-only ALB and PRIVATE REST API",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-internal",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerALB, LBScheme: "internal", Port: 443},
					{Kind: LambdaTriggerAPIGatewayREST, EndpointType: "PRIVATE", Port: 443},
				},
			},
			wantTier:  ExposureTierPrivate,
			wantPorts: []int{},
		},
		{
			name: "ambiguous: Function URL with missing auth_type fails closed",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-url-ambig",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerFunctionURL, FunctionURL: "https://unk.lambda-url.us-east-1.on.aws/"},
				},
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name: "ambiguous: ALB trigger with missing scheme fails closed",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-alb-ambig",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerALB, Port: 443},
				},
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name: "ambiguous: incomplete API GW metadata fails closed",
			input: LambdaExposureInput{
				FunctionUID: "aws:123456789012:us-east-1:aws_lambda_function:fn-apigw-ambig",
				Triggers: []LambdaTrigger{
					{Kind: LambdaTriggerAPIGatewayREST, MetadataIncomplete: true},
				},
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DeriveLambdaExposure(tc.input)
			if got.Tier != tc.wantTier {
				t.Fatalf("Tier = %q, want %q (reason=%q)", got.Tier, tc.wantTier, got.Reason)
			}
			if !reflect.DeepEqual(got.OpenInternetPorts, tc.wantPorts) {
				t.Fatalf("OpenInternetPorts = %v, want %v", got.OpenInternetPorts, tc.wantPorts)
			}
			if got.Ambiguous != tc.wantAmbig {
				t.Fatalf("Ambiguous = %v, want %v", got.Ambiguous, tc.wantAmbig)
			}
		})
	}
}

func TestDeriveECRImageExposureInheritanceUnusedAndGuards(t *testing.T) {
	t.Parallel()

	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const otherDigest = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	tests := []struct {
		name      string
		input     ECRImageExposureInput
		wantTier  ExposureTier
		wantPorts []int
		wantAmbig bool
	}{
		{
			name: "zero active runtime references classified strictly as UNUSED_IN_RUNTIME",
			input: ECRImageExposureInput{
				ImageUID:    "aws:123456789012:us-east-1:aws_ecr_image:" + digest,
				ImageDigest: digest,
			},
			wantTier:  ExposureTierUnusedInRuntime,
			wantPorts: []int{},
		},
		{
			name: "inherits highest exposure tier and merges ports across ECS, Lambda, and K8s",
			input: ECRImageExposureInput{
				ImageUID:    "aws:123456789012:us-east-1:aws_ecr_image:" + digest,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:              ECRRuntimeRefECSTask,
						WorkloadUID:       "aws:123456789012:us-east-1:aws_ecs_task:task-1",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      ExposureTierPrivate,
						OpenInternetPorts: []int{},
					},
					{
						Kind:              ECRRuntimeRefLambda,
						WorkloadUID:       "aws:123456789012:us-east-1:aws_lambda_function:fn-1",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      ExposureTierPublicViaLBReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s:prod:default:WorkloadInstance:api",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{8443, 80},
					},
				},
			},
			wantTier:  ExposureTierPublicDirectReachable,
			wantPorts: []int{80, 443, 8443},
		},
		{
			name: "guards: tag-only, empty digest, inactive, retracted, and mismatched digest refs MUST NOT confer exposure",
			input: ECRImageExposureInput{
				ImageUID:    "aws:123456789012:us-east-1:aws_ecr_image:" + digest,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:              ECRRuntimeRefECSTask,
						WorkloadUID:       "task-tag-only",
						ImageRef:          "123456789012.dkr.ecr.us-east-1.amazonaws.com/app:latest",
						Active:            true,
						ExposureTier:      ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s-empty-digest",
						ImageDigest:       "",
						Active:            true,
						ExposureTier:      ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{80},
					},
					{
						Kind:              ECRRuntimeRefECSTask,
						WorkloadUID:       "task-stopped",
						ImageDigest:       digest,
						Active:            false,
						ExposureTier:      ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefLambda,
						WorkloadUID:       "fn-retracted",
						ImageDigest:       digest,
						Active:            true,
						Retracted:         true,
						ExposureTier:      ExposureTierPublicViaLBReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s-other-digest",
						ImageDigest:       otherDigest,
						Active:            true,
						ExposureTier:      ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{8080},
					},
				},
			},
			wantTier:  ExposureTierUnusedInRuntime,
			wantPorts: []int{},
		},
		{
			name: "ambiguous: ECR image with missing digest fails closed",
			input: ECRImageExposureInput{
				ImageUID:    "aws:123456789012:us-east-1:aws_ecr_image:no-digest",
				ImageDigest: "",
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name: "ambiguous: active matching reference with unknown tier does not fabricate UNUSED_IN_RUNTIME",
			input: ECRImageExposureInput{
				ImageUID:    "aws:123456789012:us-east-1:aws_ecr_image:" + digest,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:        ECRRuntimeRefECSTask,
						WorkloadUID: "task-unknown-tier",
						ImageDigest: digest,
						Active:      true,
					},
				},
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DeriveECRImageExposure(tc.input)
			if got.Tier != tc.wantTier {
				t.Fatalf("Tier = %q, want %q (reason=%q)", got.Tier, tc.wantTier, got.Reason)
			}
			if !reflect.DeepEqual(got.OpenInternetPorts, tc.wantPorts) {
				t.Fatalf("OpenInternetPorts = %v, want %v", got.OpenInternetPorts, tc.wantPorts)
			}
			if got.Ambiguous != tc.wantAmbig {
				t.Fatalf("Ambiguous = %v, want %v", got.Ambiguous, tc.wantAmbig)
			}
		})
	}
}

func TestExtractIndirectExposureRowsDerivesLambdaAndECRImageTiers(t *testing.T) {
	t.Parallel()

	const account = "123456789012"
	const region = "us-east-1"
	const usedDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const unusedDigest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	fnUID := cloudjoin.CloudResourceUID(account, region, "aws_lambda_function", "arn:aws:lambda:us-east-1:123456789012:function:public-fn")
	usedImgUID := cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", usedDigest)
	unusedImgUID := cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", unusedDigest)

	resEnvs := []facts.Envelope{
		{
			FactID:   "f-fn",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_lambda_function",
				"resource_id":   "arn:aws:lambda:us-east-1:123456789012:function:public-fn",
				"arn":           "arn:aws:lambda:us-east-1:123456789012:function:public-fn",
				"attributes": map[string]any{
					"function_url":           "https://pub.lambda-url.us-east-1.on.aws/",
					"function_url_auth_type": "NONE",
					"image_digest":           usedDigest,
				},
			},
		},
		{
			FactID:   "f-img-used",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecr_image",
				"resource_id":   usedDigest,
				"attributes":    map[string]any{"image_digest": usedDigest},
			},
		},
		{
			FactID:   "f-img-unused",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    account,
				"region":        region,
				"resource_type": "aws_ecr_image",
				"resource_id":   unusedDigest,
				"attributes":    map[string]any{"image_digest": unusedDigest},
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
	if row := byUID[fnUID]; row == nil || row["exposure_tier"] != string(ExposureTierPublicViaLBReachable) || !reflect.DeepEqual(row["open_internet_ports"], []int{443}) {
		t.Fatalf("lambda row = %#v, want tier=%s ports=[443]", row, ExposureTierPublicViaLBReachable)
	}
	if row := byUID[usedImgUID]; row == nil || row["exposure_tier"] != string(ExposureTierPublicViaLBReachable) || !reflect.DeepEqual(row["open_internet_ports"], []int{443}) {
		t.Fatalf("used ECR image row = %#v, want inherited tier=%s ports=[443]", row, ExposureTierPublicViaLBReachable)
	}
	if row := byUID[unusedImgUID]; row == nil || row["exposure_tier"] != string(ExposureTierUnusedInRuntime) || !reflect.DeepEqual(row["open_internet_ports"], []int{}) {
		t.Fatalf("unused ECR image row = %#v, want tier=%s ports=[]", row, ExposureTierUnusedInRuntime)
	}
}
