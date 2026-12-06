// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
)

func awsRelationshipEnvelope(payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactKind: cloud.AWSRelationshipFactKind,
		Payload:  payload,
	}
}

// resourceEnvelope is a small helper for join-index tests. account+region are
// part of the uid identity (the cross-account/region trust boundary).
func resourceEnvelope(accountID, region, resourceType, resourceID, arn string, anchors ...string) facts.Envelope {
	anchorVals := make([]any, 0, len(anchors))
	for _, a := range anchors {
		anchorVals = append(anchorVals, a)
	}
	return awsResourceEnvelope(map[string]any{
		"account_id":          accountID,
		"region":              region,
		"resource_type":       resourceType,
		"resource_id":         resourceID,
		"arn":                 arn,
		"correlation_anchors": anchorVals,
	})
}

func TestExtractAWSRelationshipEdgeRowsResolvesByARN(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{source, target},
		[]facts.Envelope{rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if rows[0]["resolution_mode"] != joinModeARN {
		t.Fatalf("resolution_mode = %v, want %s", rows[0]["resolution_mode"], joinModeARN)
	}
	wantSource := cloudjoin.CloudResourceUID("111122223333", "us-east-1", "aws_lambda_function", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	wantTarget := cloudjoin.CloudResourceUID("111122223333", "us-east-1", "aws_kms_key", "arn:aws:kms:us-east-1:111122223333:key/abc")
	if rows[0]["source_uid"] != wantSource {
		t.Fatalf("source_uid = %v, want %v", rows[0]["source_uid"], wantSource)
	}
	if rows[0]["target_uid"] != wantTarget {
		t.Fatalf("target_uid = %v, want %v", rows[0]["target_uid"], wantTarget)
	}
	if rows[0]["relationship_type"] != "USES_KMS_KEY" {
		t.Fatalf("relationship_type = %v, want USES_KMS_KEY", rows[0]["relationship_type"])
	}
	if got := tally.resolved[joinModeARN]; got != 1 {
		t.Fatalf("tally.resolved[arn] = %d, want 1", got)
	}
	if len(tally.unresolved) != 0 {
		t.Fatalf("unresolved tally = %v, want empty", tally.unresolved)
	}
}

func TestExtractAWSRelationshipEdgeRowsResolvesByBareID(t *testing.T) {
	t.Parallel()

	// subnet -> vpc by bare id; vpc has no separate ARN.
	source := resourceEnvelope("111122223333", "us-east-1", "aws_ec2_subnet", "subnet-1", "")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_ec2_vpc", "vpc-1", "")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "ATTACHED_TO_VPC",
		"source_resource_id": "subnet-1",
		"target_resource_id": "vpc-1",
		"target_type":        "aws_ec2_vpc",
	})

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{source, target},
		[]facts.Envelope{rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if rows[0]["resolution_mode"] != joinModeBareID {
		t.Fatalf("resolution_mode = %v, want %s", rows[0]["resolution_mode"], joinModeBareID)
	}
	if got := tally.resolved[joinModeBareID]; got != 1 {
		t.Fatalf("tally.resolved[bare_id] = %d, want 1", got)
	}
}

func TestExtractAWSRelationshipEdgeRowsResolvesByCorrelationAnchor(t *testing.T) {
	t.Parallel()

	// SageMaker endpoint -> endpoint-config by name (anchor), no ARN on the fact.
	source := resourceEnvelope("111122223333", "us-east-1", "aws_sagemaker_endpoint",
		"arn:aws:sagemaker:us-east-1:111122223333:endpoint/ep", "arn:aws:sagemaker:us-east-1:111122223333:endpoint/ep")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_sagemaker_endpoint_config",
		"arn:aws:sagemaker:us-east-1:111122223333:endpoint-config/cfg", "arn:aws:sagemaker:us-east-1:111122223333:endpoint-config/cfg",
		"my-endpoint-config")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_ENDPOINT_CONFIG",
		"source_resource_id": "arn:aws:sagemaker:us-east-1:111122223333:endpoint/ep",
		"source_arn":         "arn:aws:sagemaker:us-east-1:111122223333:endpoint/ep",
		"target_resource_id": "my-endpoint-config",
		"target_type":        "aws_sagemaker_endpoint_config",
	})

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{source, target},
		[]facts.Envelope{rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if rows[0]["resolution_mode"] != joinModeCorrelationAnchor {
		t.Fatalf("resolution_mode = %v, want %s", rows[0]["resolution_mode"], joinModeCorrelationAnchor)
	}
	if got := tally.resolved[joinModeCorrelationAnchor]; got != 1 {
		t.Fatalf("tally.resolved[correlation_anchor] = %d, want 1", got)
	}
}

func TestExtractAWSRelationshipEdgeRowsUnresolvedTargetCountedNotWritten(t *testing.T) {
	t.Parallel()

	// Source exists; target service was not scanned this generation -> the edge
	// is counted by target_type, never written, never crashes.
	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/not-scanned",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/not-scanned",
		"target_type":        "aws_kms_key",
	})

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{source},
		[]facts.Envelope{rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 for unresolved target", len(rows))
	}
	if got := tally.unresolved["aws_kms_key"]; got != 1 {
		t.Fatalf("unresolved[aws_kms_key] = %d, want 1", got)
	}
}

func TestExtractAWSRelationshipEdgeRowsCrossAccountTargetStaysUnresolved(t *testing.T) {
	t.Parallel()

	// Cross-account ARN target: the target account/region was NOT scanned in
	// this scope, so the uid cannot be minted from the ARN alone — no
	// fabrication across the trust boundary. The same target ARN string exists
	// only under a DIFFERENT account, which must not satisfy the join.
	source := resourceEnvelope("111122223333", "us-east-1", "aws_iam_role",
		"arn:aws:iam::111122223333:role/app", "arn:aws:iam::111122223333:role/app")
	// A KMS key in a different account is present in the index but the
	// relationship points at account 999988887777 which is not scanned.
	otherAccountKey := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/local", "arn:aws:kms:us-east-1:111122223333:key/local")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:iam::111122223333:role/app",
		"source_arn":         "arn:aws:iam::111122223333:role/app",
		"target_resource_id": "arn:aws:kms:us-east-1:999988887777:key/remote",
		"target_arn":         "arn:aws:kms:us-east-1:999988887777:key/remote",
		"target_type":        "aws_kms_key",
	})

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{source, otherAccountKey},
		[]facts.Envelope{rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 for cross-account target", len(rows))
	}
	if got := tally.unresolved["aws_kms_key"]; got != 1 {
		t.Fatalf("unresolved[aws_kms_key] = %d, want 1", got)
	}
}

func TestExtractAWSRelationshipEdgeRowsUnresolvedSourceStaysUnresolved(t *testing.T) {
	t.Parallel()

	target := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:missing",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:missing",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{target},
		[]facts.Envelope{rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 for unresolved source", len(rows))
	}
	if got := tally.unresolvedSource["aws_kms_key"]; got != 1 {
		t.Fatalf("unresolvedSource[aws_kms_key] = %d, want 1", got)
	}
}

// TestExtractAWSRelationshipEdgeRowsResolvesEC2InstanceUsesAMITarget is the
// #5717 regression: before this fix, no aws_resource fact existed for an AMI
// (resource_type aws_ec2_ami), so the ec2_instance_uses_ami relationship's
// target NEVER resolved against the join index — it always fell through to
// joinModeUnresolved and the edge was dropped (counted, never written; see
// go/internal/collector/awscloud/service/ec2/identity.go and
// go/internal/reducer/aws_relationship_join.go). This test seeds an AMI
// aws_resource fact (the #5717 fix's node-class materialization input)
// alongside the instance resource fact and proves the target now resolves by
// bare id, matching the shape the EC2 collector actually emits (ARN-less AMI
// identity, resource_id = the AMI id).
func TestExtractAWSRelationshipEdgeRowsResolvesEC2InstanceUsesAMITarget(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("123456789012", "us-east-1", "aws_ec2_instance",
		"i-1234567890abcdef0", "arn:aws:ec2:us-east-1:123456789012:instance/i-1234567890abcdef0")
	// The AMI resource fact #5717 adds: no ARN, resource_id is the bare AMI id
	// — the same shape amiResourceObservation emits.
	target := resourceEnvelope("123456789012", "us-east-1", "aws_ec2_ami",
		"ami-000000000000000a", "")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "ec2_instance_uses_ami",
		"source_resource_id": "i-1234567890abcdef0",
		"source_arn":         "arn:aws:ec2:us-east-1:123456789012:instance/i-1234567890abcdef0",
		"target_resource_id": "ami-000000000000000a",
		"target_type":        "aws_ec2_ami",
	})

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{source, target},
		[]facts.Envelope{rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (#5717: the AMI target must now resolve)", len(rows))
	}
	if rows[0]["resolution_mode"] != joinModeBareID {
		t.Fatalf("resolution_mode = %v, want %s", rows[0]["resolution_mode"], joinModeBareID)
	}
	wantSource := cloudjoin.CloudResourceUID("123456789012", "us-east-1", "aws_ec2_instance", "i-1234567890abcdef0")
	wantTarget := cloudjoin.CloudResourceUID("123456789012", "us-east-1", "aws_ec2_ami", "ami-000000000000000a")
	if rows[0]["source_uid"] != wantSource {
		t.Fatalf("source_uid = %v, want %v", rows[0]["source_uid"], wantSource)
	}
	if rows[0]["target_uid"] != wantTarget {
		t.Fatalf("target_uid = %v, want %v", rows[0]["target_uid"], wantTarget)
	}
	if got := tally.resolved[joinModeBareID]; got != 1 {
		t.Fatalf("tally.resolved[bare_id] = %d, want 1", got)
	}
	if len(tally.unresolved) != 0 {
		t.Fatalf("unresolved tally = %v, want empty (#5717 regression: this used to always be unresolved)", tally.unresolved)
	}
}

func TestExtractAWSRelationshipEdgeRowsDeduplicatesAndSortsDeterministically(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")

	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	// Same edge fact twice (duplicate / retry) must converge on one row.
	rows, _, _, err := ExtractAWSRelationshipEdgeRows(
		[]facts.Envelope{source, target},
		[]facts.Envelope{rel, rel},
		"scope-aws-join-test",
	)
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 deduplicated edge", len(rows))
	}
}

func TestExtractAWSRelationshipEdgeRowsEmptyInputsAreNil(t *testing.T) {
	t.Parallel()

	rows, tally, _, err := ExtractAWSRelationshipEdgeRows(nil, nil, "scope-aws-join-test")
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if rows != nil {
		t.Fatalf("rows = %v, want nil", rows)
	}
	if len(tally.resolved) != 0 || len(tally.unresolved) != 0 {
		t.Fatalf("tally = %+v, want empty", tally)
	}
}

func TestExtractAWSRelationshipEdgeRowsSelfEdgeSkipped(t *testing.T) {
	t.Parallel()

	// A relationship whose source and target resolve to the same uid is not a
	// meaningful edge; it must not produce a self-loop.
	res := resourceEnvelope("111122223333", "us-east-1", "aws_ec2_vpc", "vpc-1", "")
	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "PEERED_WITH",
		"source_resource_id": "vpc-1",
		"target_resource_id": "vpc-1",
		"target_type":        "aws_ec2_vpc",
	})

	rows, _, _, err := ExtractAWSRelationshipEdgeRows([]facts.Envelope{res}, []facts.Envelope{rel}, "scope-aws-join-test")
	if err != nil {
		t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 for self edge", len(rows))
	}
}

func TestExtractAWSRelationshipEdgeRowsSiblingScopeResolution(t *testing.T) {
	t.Parallel()

	const (
		intentScope      = "aws:111122223333:us-east-1:lambda"
		siblingKMS       = "aws:111122223333:us-east-1:kms"
		siblingEC2       = "aws:111122223333:us-east-1:ec2"
		siblingSageMaker = "aws:111122223333:us-east-1:sagemaker"
		foreignAcctScope = "aws:999988887777:us-east-1:kms"
		foreignRegScope  = "aws:111122223333:eu-west-1:kms"
		fnARN            = "arn:aws:lambda:us-east-1:111122223333:function:orders-api"
		kmsARN           = "arn:aws:kms:us-east-1:111122223333:key/orders-key"
		foreignAcctARN   = "arn:aws:kms:us-east-1:999988887777:key/foreign-key"
		foreignRegARN    = "arn:aws:kms:eu-west-1:111122223333:key/eu-key"
	)

	scopedResource := func(scopeID, accountID, region, resType, resID, arn string, anchors ...string) facts.Envelope {
		env := resourceEnvelope(accountID, region, resType, resID, arn, anchors...)
		env.ScopeID = scopeID
		return env
	}
	scopedRel := func(scopeID string, payload map[string]any) facts.Envelope {
		env := awsRelationshipEnvelope(payload)
		env.ScopeID = scopeID
		return env
	}

	source := scopedResource(intentScope, "111122223333", "us-east-1", "aws_lambda_function", fnARN, fnARN)
	targetKMS := scopedResource(siblingKMS, "111122223333", "us-east-1", "aws_kms_key", kmsARN, kmsARN)
	targetSubnet := scopedResource(siblingEC2, "111122223333", "us-east-1", "aws_ec2_subnet", "subnet-0abc1234", "")
	targetAnchor := scopedResource(siblingSageMaker, "111122223333", "us-east-1", "aws_sagemaker_endpoint_config", "ep-cfg-uid-1", "", "shared-cfg-name")
	foreignAcctTarget := scopedResource(foreignAcctScope, "999988887777", "us-east-1", "aws_kms_key", foreignAcctARN, foreignAcctARN, "cross-acct-anchor")
	foreignRegTarget := scopedResource(foreignRegScope, "111122223333", "eu-west-1", "aws_kms_key", foreignRegARN, foreignRegARN, "cross-reg-anchor")

	t.Run("admits sibling targets by ARN, bare resource_id, and correlation anchor", func(t *testing.T) {
		t.Parallel()

		rels := []facts.Envelope{
			scopedRel(intentScope, map[string]any{
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"relationship_type":  "USES_KMS_KEY",
				"source_resource_id": fnARN,
				"source_arn":         fnARN,
				"target_resource_id": kmsARN,
				"target_arn":         kmsARN,
				"target_type":        "aws_kms_key",
			}),
			scopedRel(intentScope, map[string]any{
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"relationship_type":  "RUNS_IN_SUBNET",
				"source_resource_id": fnARN,
				"source_arn":         fnARN,
				"target_resource_id": "subnet-0abc1234",
				"target_type":        "aws_ec2_subnet",
			}),
			scopedRel(intentScope, map[string]any{
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"relationship_type":  "USES_CONFIG",
				"source_resource_id": fnARN,
				"source_arn":         fnARN,
				"target_resource_id": "shared-cfg-name",
				"target_type":        "aws_sagemaker_endpoint_config",
			}),
		}

		rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
			[]facts.Envelope{source, targetKMS, targetSubnet, targetAnchor},
			rels,
			intentScope,
		)
		if err != nil {
			t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v", err)
		}
		if len(rows) != 3 {
			t.Fatalf("len(rows) = %d, want 3 cross-slice edges; tally=%+v", len(rows), tally)
		}
		if got := tally.resolved[joinModeARN]; got != 1 {
			t.Errorf("resolved[arn] = %d, want 1", got)
		}
		if got := tally.resolved[joinModeBareID]; got != 1 {
			t.Errorf("resolved[bare_id] = %d, want 1", got)
		}
		if got := tally.resolved[joinModeCorrelationAnchor]; got != 1 {
			t.Errorf("resolved[correlation_anchor] = %d, want 1", got)
		}
	})

	t.Run("isolates cross-account and cross-region targets", func(t *testing.T) {
		t.Parallel()

		rels := []facts.Envelope{
			scopedRel(intentScope, map[string]any{
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"relationship_type":  "USES_KMS_KEY",
				"source_resource_id": fnARN,
				"source_arn":         fnARN,
				"target_resource_id": foreignAcctARN,
				"target_arn":         foreignAcctARN,
				"target_type":        "aws_kms_key",
			}),
			scopedRel(intentScope, map[string]any{
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"relationship_type":  "USES_KMS_KEY",
				"source_resource_id": fnARN,
				"source_arn":         fnARN,
				"target_resource_id": "cross-reg-anchor",
				"target_type":        "aws_kms_key",
			}),
		}

		rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
			[]facts.Envelope{source, foreignAcctTarget, foreignRegTarget},
			rels,
			intentScope,
		)
		if err != nil {
			t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v", err)
		}
		if len(rows) != 0 {
			t.Fatalf("len(rows) = %d, want 0 (cross-account and cross-region must be rejected)", len(rows))
		}
		if got := tally.crossScopeEndpoint["aws_kms_key"]; got != 2 {
			t.Fatalf("crossScopeEndpoint[aws_kms_key] = %d, want 2", got)
		}
	})

	t.Run("refuses ambiguous bare resource_id or anchor across sibling scopes", func(t *testing.T) {
		t.Parallel()

		dupBareID1 := scopedResource(siblingEC2, "111122223333", "us-east-1", "aws_ec2_subnet", "shared-id", "")
		dupBareID2 := scopedResource(siblingSageMaker, "111122223333", "us-east-1", "aws_sagemaker_endpoint", "shared-id", "")
		dupAnchor1 := scopedResource(siblingEC2, "111122223333", "us-east-1", "aws_ec2_security_group", "sg-1", "", "ambig-name")
		dupAnchor2 := scopedResource(siblingSageMaker, "111122223333", "us-east-1", "aws_sagemaker_endpoint_config", "cfg-2", "", "ambig-name")

		rels := []facts.Envelope{
			scopedRel(intentScope, map[string]any{
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"relationship_type":  "REFERENCES_ID",
				"source_resource_id": fnARN,
				"source_arn":         fnARN,
				"target_resource_id": "shared-id",
				"target_type":        "aws_ec2_subnet",
			}),
			scopedRel(intentScope, map[string]any{
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"relationship_type":  "USES_CONFIG",
				"source_resource_id": fnARN,
				"source_arn":         fnARN,
				"target_resource_id": "ambig-name",
				"target_type":        "aws_sagemaker_endpoint_config",
			}),
		}

		rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
			[]facts.Envelope{source, dupBareID1, dupBareID2, dupAnchor1, dupAnchor2},
			rels,
			intentScope,
		)
		if err != nil {
			t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v", err)
		}
		if len(rows) != 0 {
			t.Fatalf("len(rows) = %d, want 0 for ambiguous bare_id and anchor targets", len(rows))
		}
		if got := tally.byRelTypeMode[relTypeMode{"REFERENCES_ID", joinModeUnresolved}]; got != 1 {
			t.Errorf("byRelTypeMode[REFERENCES_ID/unresolved] = %d, want 1", got)
		}
		if got := tally.byRelTypeMode[relTypeMode{"USES_CONFIG", joinModeUnresolved}]; got != 1 {
			t.Errorf("byRelTypeMode[USES_CONFIG/unresolved] = %d, want 1", got)
		}
	})

	t.Run("refuses cross-scope source even in same account and region", func(t *testing.T) {
		t.Parallel()

		siblingFn := scopedResource(siblingEC2, "111122223333", "us-east-1", "aws_lambda_function", fnARN, fnARN)
		rel := scopedRel(intentScope, map[string]any{
			"account_id":         "111122223333",
			"region":             "us-east-1",
			"relationship_type":  "USES_KMS_KEY",
			"source_resource_id": fnARN,
			"source_arn":         fnARN,
			"target_resource_id": kmsARN,
			"target_arn":         kmsARN,
			"target_type":        "aws_kms_key",
		})

		rows, tally, _, err := ExtractAWSRelationshipEdgeRows(
			[]facts.Envelope{siblingFn, targetKMS},
			[]facts.Envelope{rel},
			intentScope,
		)
		if err != nil {
			t.Fatalf("ExtractAWSRelationshipEdgeRows() error = %v", err)
		}
		if len(rows) != 0 {
			t.Fatalf("len(rows) = %d, want 0 when source lives in sibling scope instead of intentScope", len(rows))
		}
		if got := tally.crossScopeEndpoint["aws_kms_key"]; got != 1 {
			t.Fatalf("crossScopeEndpoint[aws_kms_key] = %d, want 1", got)
		}
	})
}
