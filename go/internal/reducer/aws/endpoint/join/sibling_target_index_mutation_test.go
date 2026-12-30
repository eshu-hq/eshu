// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package join

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestCollectSiblingTargetKeysSkipsEmptyTargetARNAndIncludesNonEmpty(t *testing.T) {
	t.Parallel()

	scopeID := "aws:123456789012:us-east-1:lambda"
	srcARN := "arn:aws:lambda:us-east-1:123456789012:function:orders"
	targetARN := "arn:aws:kms:us-east-1:123456789012:key/k-1"
	localResources := []facts.Envelope{
		{
			FactID:   "f-src",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    "123456789012",
				"region":        "us-east-1",
				"resource_type": "aws_lambda_function",
				"resource_id":   srcARN,
				"arn":           srcARN,
			},
		},
	}
	relationships := []facts.Envelope{
		{
			FactID:   "f-rel-with-arn",
			FactKind: cloud.AWSRelationshipFactKind,
			Payload: map[string]any{
				"account_id":         "123456789012",
				"region":             "us-east-1",
				"relationship_type":  "lambda_uses_kms_key",
				"source_arn":         srcARN,
				"source_resource_id": srcARN,
				"target_arn":         targetARN,
				"target_resource_id": "k-1",
			},
		},
		{
			FactID:   "f-rel-blank-arn",
			FactKind: cloud.AWSRelationshipFactKind,
			Payload: map[string]any{
				"account_id":         "123456789012",
				"region":             "us-east-1",
				"relationship_type":  "lambda_uses_kms_key",
				"source_arn":         srcARN,
				"source_resource_id": srcARN,
				"target_arn":         "   ",
				"target_resource_id": "k-2",
			},
		},
	}
	got := CollectSiblingTargetKeys(localResources, relationships, scopeID)
	want := []string{targetARN, "k-1", "k-2"}
	if !slices.Equal(got, want) {
		t.Fatalf("CollectSiblingTargetKeys = %v, want %v", got, want)
	}
}
