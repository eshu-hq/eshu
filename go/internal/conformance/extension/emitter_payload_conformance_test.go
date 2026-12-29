// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extension_test

import (
	"encoding/json"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	conformance "github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	iamv1 "github.com/eshu-hq/eshu-sdk/factschema/iam/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
)

// emitterConformanceCase names one fact kind and builds a real encoded
// envelope from the public SDK factschema encoder (the live encoder the
// satellite emitters use), so the payload under test is produced by the
// encoder rather than a hand-built map.
type emitterConformanceCase struct {
	name  string
	build func() (facts.Envelope, error)
}

func emitterConformanceCases() []emitterConformanceCase {
	return []emitterConformanceCase{
		{
			name: cloud.AWSSecurityGroupRuleFactKind,
			build: func() (facts.Envelope, error) {
				payload, err := factschema.EncodeAWSSecurityGroupRule(securityGroupRulePayload())
				return facts.Envelope{FactKind: cloud.AWSSecurityGroupRuleFactKind, Payload: payload}, err
			},
		},
		{
			name: cloud.EC2InstancePostureFactKind,
			build: func() (facts.Envelope, error) {
				payload, err := factschema.EncodeEC2InstancePosture(ec2InstancePosturePayload())
				return facts.Envelope{FactKind: cloud.EC2InstancePostureFactKind, Payload: payload}, err
			},
		},
		{
			name: cloud.AWSIAMPermissionFactKind,
			build: func() (facts.Envelope, error) {
				payload, err := factschema.EncodeAWSIAMPermission(iamPermissionPayload())
				return facts.Envelope{FactKind: cloud.AWSIAMPermissionFactKind, Payload: payload}, err
			},
		},
		{
			name: cloud.AWSResourcePolicyPermissionFactKind,
			build: func() (facts.Envelope, error) {
				payload, err := factschema.EncodeAWSResourcePolicyPermission(resourcePolicyPermissionPayload())
				return facts.Envelope{FactKind: cloud.AWSResourcePolicyPermissionFactKind, Payload: payload}, err
			},
		},
		{
			name: cloud.S3BucketPostureFactKind,
			build: func() (facts.Envelope, error) {
				payload, err := factschema.EncodeS3BucketPosture(s3BucketPosturePayload())
				return facts.Envelope{FactKind: cloud.S3BucketPostureFactKind, Payload: payload}, err
			},
		},
		{
			name: factsidentity.AWSIAMPrincipalFactKind,
			build: func() (facts.Envelope, error) {
				payload, err := factschema.EncodeAWSIAMPrincipal(principalPayload())
				return facts.Envelope{FactKind: factsidentity.AWSIAMPrincipalFactKind, Payload: payload}, err
			},
		},
	}
}

// TestEmitterPayloadsConformToCommittedSchemas builds one real encoded payload
// per fact kind and validates it against the committed JSON Schema through the
// same dependency-free conformance validator an out-of-tree collector's own CI
// runs (sdk/go/collector/conformance, via ValidatePayloadSchemas).
func TestEmitterPayloadsConformToCommittedSchemas(t *testing.T) {
	t.Parallel()

	for _, tc := range emitterConformanceCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env, err := tc.build()
			if err != nil {
				t.Fatalf("build real envelope for %q: %v", tc.name, err)
			}
			if env.FactKind != tc.name {
				t.Fatalf("envelope FactKind = %q, want %q", env.FactKind, tc.name)
			}

			schemaBytes, ok := factschema.SchemaBytes(tc.name)
			if !ok {
				t.Fatalf("factschema.SchemaBytes(%q) ok = false; the fact kind must ship a committed schema", tc.name)
			}

			schemas := map[string]json.RawMessage{tc.name: schemaBytes}
			if err := conformance.ValidatePayloadSchemas(schemas, singleFactResult(tc.name, env.Payload)); err != nil {
				t.Fatalf("real emitter payload for %q failed conformance against its own committed schema: %v", tc.name, err)
			}
		})
	}
}

// TestEmitterPayloadMissingRequiredFieldFailsConformance proves the proof
// above has teeth: every checked-in schema in emitterConformanceCases
// requires account_id. Stripping it MUST fail conformance validation.
func TestEmitterPayloadMissingRequiredFieldFailsConformance(t *testing.T) {
	t.Parallel()

	const requiredField = "account_id"

	for _, tc := range emitterConformanceCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env, err := tc.build()
			if err != nil {
				t.Fatalf("build real envelope for %q: %v", tc.name, err)
			}
			if _, present := env.Payload[requiredField]; !present {
				t.Fatalf("test assumption broken: %q payload has no %q field to remove", tc.name, requiredField)
			}

			schemaBytes, ok := factschema.SchemaBytes(tc.name)
			if !ok {
				t.Fatalf("factschema.SchemaBytes(%q) ok = false", tc.name)
			}

			broken := clonePayload(env.Payload)
			delete(broken, requiredField)

			schemas := map[string]json.RawMessage{tc.name: schemaBytes}
			err = conformance.ValidatePayloadSchemas(schemas, singleFactResult(tc.name, broken))
			if err == nil {
				t.Fatalf("payload for %q missing required field %q passed conformance validation, want a failure", tc.name, requiredField)
			}
		})
	}
}

func singleFactResult(kind string, payload map[string]any) sdkcollector.Result {
	return sdkcollector.Result{
		Facts: []sdkcollector.Fact{{
			Kind:    kind,
			Payload: payload,
		}},
	}
}

func clonePayload(payload map[string]any) map[string]any {
	cloned := make(map[string]any, len(payload))
	for key, value := range payload {
		cloned[key] = value
	}
	return cloned
}

func strPtr(v string) *string { return &v }
func boolPtr(v bool) *bool    { return &v }
func intPtr(v int) *int       { return &v }
func int32Ptr(v int32) *int32 { return &v }

func securityGroupRulePayload() awsv1.SecurityGroupRule {
	return awsv1.SecurityGroupRule{
		AccountID:           "123456789012",
		Region:              "us-east-1",
		ServiceKind:         strPtr("ec2"),
		CollectorInstanceID: strPtr("aws-prod"),
		RuleID:              strPtr("sgr-123"),
		GroupID:             "sg-123",
		GroupOwnerID:        strPtr("123456789012"),
		Direction:           "ingress",
		IPProtocol:          "tcp",
		FromPort:            int32Ptr(443),
		ToPort:              int32Ptr(443),
		SourceKind:          "cidr_ipv4",
		SourceValue:         "0.0.0.0/0",
		Description:         strPtr("public https"),
		IsInternet:          boolPtr(true),
		IsAllProtocols:      boolPtr(false),
		IsAllPorts:          boolPtr(false),
		CorrelationAnchors:  []string{"sg-123", "sgr-123"},
	}
}

func ec2InstancePosturePayload() awsv1.EC2InstancePosture {
	return awsv1.EC2InstancePosture{
		AccountID:                 "123456789012",
		Region:                    "us-east-1",
		ServiceKind:               strPtr("ec2"),
		CollectorInstanceID:       strPtr("aws-prod"),
		ResourceType:              strPtr("aws_ec2_instance"),
		ARN:                       strPtr("arn:aws:ec2:us-east-1:123456789012:instance/i-1234567890abcdef0"),
		InstanceID:                strPtr("i-1234567890abcdef0"),
		State:                     strPtr("running"),
		IMDSv2Required:            boolPtr(true),
		IMDSHTTPEndpoint:          strPtr("enabled"),
		IMDSHTTPPutHopLimit:       int32Ptr(1),
		UserDataPresent:           boolPtr(true),
		DetailedMonitoringEnabled: boolPtr(true),
		EBSOptimized:              boolPtr(true),
		PublicIPAssociated:        boolPtr(true),
		PublicIPAddress:           strPtr("203.0.113.10"),
		InstanceProfileARN:        strPtr("arn:aws:iam::123456789012:instance-profile/app"),
		Tenancy:                   strPtr("default"),
		NitroEnclaveEnabled:       boolPtr(true),
		BlockDevices: []awsv1.BlockDevice{{
			DeviceName:          strPtr("/dev/xvda"),
			VolumeID:            strPtr("vol-0abc"),
			DeleteOnTermination: boolPtr(true),
			Status:              strPtr("attached"),
			Encrypted:           boolPtr(true),
		}},
		CorrelationAnchors: []string{
			"arn:aws:ec2:us-east-1:123456789012:instance/i-1234567890abcdef0",
			"i-1234567890abcdef0",
		},
	}
}

func iamPermissionPayload() iamv1.Permission {
	return iamv1.Permission{
		AccountID:              "123456789012",
		Region:                 "us-east-1",
		ServiceKind:            strPtr("iam"),
		CollectorInstanceID:    strPtr("aws-prod"),
		PrincipalARN:           "arn:aws:iam::123456789012:role/eshu-runtime",
		PrincipalType:          strPtr("aws_iam_role"),
		PolicySource:           "inline",
		PolicyName:             strPtr("inline-escalate"),
		StatementSID:           strPtr("AllowPassRole"),
		Effect:                 "Allow",
		Actions:                []string{"iam:passrole"},
		Resources:              []string{"arn:aws:iam::123456789012:role/*"},
		ConditionOperatorCount: intPtr(0),
		HasConditions:          boolPtr(false),
		IsWildcardAction:       boolPtr(false),
		IsWildcardResource:     boolPtr(false),
	}
}

func resourcePolicyPermissionPayload() iamv1.ResourcePolicyPermission {
	return iamv1.ResourcePolicyPermission{
		AccountID:              "123456789012",
		Region:                 "us-east-1",
		ServiceKind:            strPtr("s3"),
		CollectorInstanceID:    strPtr("aws-prod"),
		ResourceARN:            "arn:aws:s3:::eshu-shared-bucket",
		ResourceType:           "aws_s3_bucket",
		PolicySource:           strPtr("resource_policy"),
		Effect:                 "Allow",
		Actions:                []string{"s3:getobject"},
		Resources:              []string{"arn:aws:s3:::eshu-shared-bucket/*"},
		ConditionOperatorCount: intPtr(0),
		PrincipalAccountIDs:    []string{"111122223333"},
		PrincipalARNs:          []string{"arn:aws:iam::111122223333:role/partner"},
		PrincipalTypes:         []string{"aws"},
		HasConditions:          boolPtr(false),
		IsWildcardAction:       boolPtr(false),
		IsWildcardResource:     boolPtr(false),
		IsPublic:               boolPtr(false),
		IsCrossAccount:         boolPtr(true),
	}
}

func s3BucketPosturePayload() awsv1.S3BucketPosture {
	return awsv1.S3BucketPosture{
		AccountID:                "123456789012",
		Region:                   "us-east-1",
		ServiceKind:              strPtr("s3"),
		CollectorInstanceID:      strPtr("aws-prod"),
		BucketARN:                strPtr("arn:aws:s3:::orders-artifacts"),
		BucketName:               strPtr("orders-artifacts"),
		BlockPublicACLs:          boolPtr(true),
		IgnorePublicACLs:         boolPtr(true),
		BlockPublicPolicy:        boolPtr(true),
		RestrictPublicBuckets:    boolPtr(true),
		BlockPublicAccessAll:     boolPtr(true),
		DefaultEncryptionEnabled: boolPtr(true),
		EncryptionAlgorithms:     []string{"aws:kms"},
		SSEKMSKeyARN:             strPtr("arn:aws:kms:us-east-1:123456789012:key/orders"),
		BucketKeyEnabled:         boolPtr(true),
		VersioningStatus:         strPtr("Enabled"),
		VersioningEnabled:        boolPtr(true),
		MFADeleteEnabled:         boolPtr(false),
		ObjectOwnership:          []string{"BucketOwnerEnforced"},
		ACLDisabled:              boolPtr(true),
		LoggingEnabled:           boolPtr(true),
		LoggingTargetBucket:      strPtr("orders-logs"),
		ReplicationEnabled:       boolPtr(true),
		PolicyPresent:            boolPtr(true),
		PolicyGrantsPublic:       boolPtr(false),
		PolicyGrantsCrossAccount: boolPtr(true),
		CorrelationAnchors: []string{
			"arn:aws:s3:::orders-artifacts",
			"orders-artifacts",
			"s3://orders-artifacts",
		},
	}
}

// principalPayload mirrors what the retired in-tree posture emitter
// (now satellite-owned) produced for one AWS IAM role principal:
func principalPayload() iamv1.Principal {
	principalARN := "arn:aws:iam::123456789012:role/eshu-runtime"
	provider := "aws_iam"
	collectorInstanceID := "aws-prod"
	redactionPolicyVersion := "secrets_iam_posture_v1"
	name := "eshu-runtime"
	empty := ""
	urlPresent := false
	zero := 0
	return iamv1.Principal{
		AccountID:              "123456789012",
		Region:                 "aws-global",
		PrincipalARN:           principalARN,
		PrincipalID:            &principalARN,
		PrincipalType:          "aws_iam_role",
		Provider:               &provider,
		CollectorInstanceID:    &collectorInstanceID,
		RedactionPolicyVersion: &redactionPolicyVersion,
		Name:                   &name,
		Path:                   &empty,
		URLFingerprint:         &empty,
		URLPresent:             &urlPresent,
		ClientIDCount:          &zero,
		ThumbprintCount:        &zero,
	}
}
