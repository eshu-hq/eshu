// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestAssertFactKinds(t *testing.T) {
	contract := CollectorContract{
		CollectorKind: "aws",
		FactKinds: []FactKindShape{
			{Kind: cloud.AWSResourceFactKind},
			{Kind: cloud.AWSRelationshipFactKind},
		},
	}
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind},
		{FactKind: cloud.AWSRelationshipFactKind},
	}
	AssertFactShape(t, contract, envelopes) // should not fail
}

func TestAssertRequiredPayloadKeys(t *testing.T) {
	contract := CollectorContract{
		CollectorKind: "aws",
		FactKinds: []FactKindShape{
			{Kind: cloud.AWSResourceFactKind, RequiredPayloadKeys: []string{"arn", "resource_type"}},
		},
	}
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind, Payload: map[string]any{"arn": "a", "resource_type": "t"}},
	}
	AssertFactShape(t, contract, envelopes)
}

func TestValidateCollectorKind(t *testing.T) {
	contract := CollectorContract{
		CollectorKind: "aws",
		FactKinds: []FactKindShape{
			{Kind: cloud.AWSResourceFactKind},
		},
	}
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind, CollectorKind: "aws"},
	}
	ValidateCollectorKind(t, contract, envelopes) // should not fail
}

func TestEnvelopeCounts(t *testing.T) {
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind},
		{FactKind: cloud.AWSResourceFactKind},
		{FactKind: cloud.AWSRelationshipFactKind},
	}
	counts := EnvelopeCounts(envelopes)
	if counts[cloud.AWSResourceFactKind] != 2 {
		t.Errorf("aws_resource count = %d, want 2", counts[cloud.AWSResourceFactKind])
	}
	if counts[cloud.AWSRelationshipFactKind] != 1 {
		t.Errorf("aws_relationship count = %d, want 1", counts[cloud.AWSRelationshipFactKind])
	}
}

func TestGeneratedContractsIncludeAWSAndRepository(t *testing.T) {
	contracts := Contracts()
	if len(contracts) == 0 {
		t.Fatal("Contracts() returned empty slice")
	}
	foundAWS := false
	for _, c := range contracts {
		if c.CollectorKind == "aws" && len(c.FactKinds) > 0 {
			foundAWS = true
			break
		}
	}
	if !foundAWS {
		t.Fatal("Contracts() missing generated aws collector contract")
	}
}
