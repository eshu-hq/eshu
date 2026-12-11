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

func TestExtractIndirectExposureRowsDerivesLambdaTierAndNeverFabricatesECRCloudResourceRows(t *testing.T) {
	t.Parallel()

	const account = "123456789012"
	const region = "us-east-1"
	const usedDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	fnUID := cloudjoin.CloudResourceUID(account, region, "aws_lambda_function", "arn:aws:lambda:us-east-1:123456789012:function:public-fn")
	fabricatedECRUID := cloudjoin.CloudResourceUID(account, region, "aws_ecr_image", usedDigest)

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
	}
	imageRefEnvs := []facts.Envelope{
		{
			FactID:   "f-imgref",
			ScopeID:  "scope-1",
			FactKind: cloud.AWSImageReferenceFactKind,
			Payload: map[string]any{
				"account_id":      account,
				"region":          region,
				"repository_name": "app",
				"image_digest":    usedDigest,
				"manifest_digest": usedDigest,
			},
		},
	}

	got, err := ExtractIndirectExposureFromMixed("scope-1", "gen-1", resEnvs, nil, nil, imageRefEnvs)
	if err != nil {
		t.Fatalf("ExtractIndirectExposureFromMixed() error = %v", err)
	}

	byUID := make(map[string]map[string]any, len(got.NodeRows))
	for _, row := range got.NodeRows {
		byUID[row["uid"].(string)] = row
	}
	if row := byUID[fnUID]; row == nil || row["exposure_tier"] != string(ExposureTierPublicViaLBReachable) || !reflect.DeepEqual(row["open_internet_ports"], []int{443}) {
		t.Fatalf("lambda row = %#v, want tier=%s ports=[443]", row, ExposureTierPublicViaLBReachable)
	}
	if row := byUID[fabricatedECRUID]; row != nil {
		t.Fatalf("Phase 2 indirect exposure must not fabricate aws_ecr_image :CloudResource rows; got %#v", row)
	}
}
