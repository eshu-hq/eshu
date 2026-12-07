// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestParseAWSScopeID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		scopeID     string
		wantAccount string
		wantRegion  string
		wantSlice   string
		wantOK      bool
	}{
		{name: "3-part regional", scopeID: "aws:123456789012:us-east-1", wantAccount: "123456789012", wantRegion: "us-east-1", wantOK: true},
		{name: "4-part slice", scopeID: "aws:123456789012:us-east-1:lambda", wantAccount: "123456789012", wantRegion: "us-east-1", wantSlice: "lambda", wantOK: true},
		{name: "5-part legacy", scopeID: "aws:account:123456789012:region:us-east-1", wantOK: false},
		{name: "2-part", scopeID: "aws:123456789012", wantOK: false},
		{name: "empty slice", scopeID: "aws:123456789012:us-east-1:", wantOK: false},
		{name: "non-aws", scopeID: "gcp:proj:us-central1:compute", wantOK: false},
		{name: "blank", scopeID: "", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			acct, reg, slice, ok := ParseAWSScopeID(tc.scopeID)
			if acct != tc.wantAccount || reg != tc.wantRegion || slice != tc.wantSlice || ok != tc.wantOK {
				t.Fatalf("ParseAWSScopeID(%q) = (%q, %q, %q, %v), want (%q, %q, %q, %v)",
					tc.scopeID, acct, reg, slice, ok, tc.wantAccount, tc.wantRegion, tc.wantSlice, tc.wantOK)
			}
		})
	}
}

func TestSameAWSAccountRegionScope(t *testing.T) {
	t.Parallel()

	if !SameAWSAccountRegionScope("aws:111122223333:us-east-1:lambda", "aws:111122223333:us-east-1:kms") {
		t.Fatal("same account+region slices must match")
	}
	if !SameAWSAccountRegionScope("aws:111122223333:us-east-1", "aws:111122223333:us-east-1:ecs") {
		t.Fatal("3-part and 4-part same account+region must match")
	}
	if SameAWSAccountRegionScope("aws:111122223333:us-east-1:lambda", "aws:999988887777:us-east-1:kms") {
		t.Fatal("different accounts must not match")
	}
	if SameAWSAccountRegionScope("aws:111122223333:us-east-1:lambda", "aws:111122223333:eu-west-1:kms") {
		t.Fatal("different regions must not match")
	}
	if SameAWSAccountRegionScope("aws:account:111122223333:region:us-east-1", "aws:account:111122223333:region:us-east-1") {
		t.Fatal("5-part non-canonical scopes must fail closed")
	}
}

func TestIndexTargetEnvelopesSkipsTombstonesUnconditionally(t *testing.T) {
	t.Parallel()

	tombARN := "arn:aws:kms:us-east-1:123456789012:key/deleted"
	env := facts.Envelope{
		FactID:      "fact-tomb-1",
		ScopeID:     "aws:123456789012:us-east-1:kms",
		FactKind:    cloud.AWSResourceFactKind,
		IsTombstone: true,
		Payload: map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_kms_key",
			"resource_id":   "key-deleted",
			"arn":           tombARN,
		},
	}

	admissible := NewRelationshipTargetIndex()
	foreign := NewRelationshipTargetIndex()
	inIntent := map[string]bool{}
	if _, err := IndexTargetEnvelopes([]facts.Envelope{env}, "aws:123456789012:us-east-1:lambda", "123456789012", admissible, foreign, inIntent, false); err != nil {
		t.Fatalf("IndexTargetEnvelopes(collectSource=false) error = %v", err)
	}
	uid, mode, status := admissible.ResolveTarget(tombARN, "key-deleted")
	if status != TargetStatusUnresolved {
		t.Fatalf("tombstoned sibling fact should remain unresolved, got uid=%q mode=%q status=%v", uid, mode, status)
	}
}

func TestCollectSiblingTargetKeysIncludesASGInstanceIDs(t *testing.T) {
	t.Parallel()

	const (
		acct   = "123456789012"
		region = "us-east-1"
		scope  = "aws:123456789012:us-east-1:autoscaling"
		asgARN = "arn:aws:autoscaling:us-east-1:123456789012:autoScalingGroup:1:autoScalingGroupName/web"
	)
	asgEnv := facts.Envelope{
		FactID: "f-asg", ScopeID: scope, GenerationID: "gen-1",
		FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":    acct,
			"region":        region,
			"resource_type": "aws_autoscaling_group",
			"resource_id":   asgARN,
			"arn":           asgARN,
			"attributes": map[string]any{
				"instance_ids": []any{"i-asgkey1", "i-asgkey2"},
			},
		},
	}
	got := CollectSiblingTargetKeys([]facts.Envelope{asgEnv}, nil, scope)
	if !slices.Equal(got, []string{"i-asgkey1", "i-asgkey2"}) {
		t.Fatalf("CollectSiblingTargetKeys() = %v, want [i-asgkey1 i-asgkey2]", got)
	}
}
