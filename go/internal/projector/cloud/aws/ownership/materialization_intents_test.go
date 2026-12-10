// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestBuildOwnershipCorrelationReducerIntentTriggersOnAWSResource(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{
			FactID:        "fact-other",
			FactKind:      cloud.AWSRelationshipFactKind,
			CollectorKind: "aws",
		},
		{
			FactID:        "fact-aws-res-1",
			FactKind:      cloud.AWSResourceFactKind,
			CollectorKind: "aws",
			SourceRef:     facts.Ref{SourceSystem: "aws_cloud"},
		},
	})

	intent, ok := BuildOwnershipCorrelationReducerIntent("scope-aws-1", "gen-1", lookup)
	if !ok {
		t.Fatal("BuildOwnershipCorrelationReducerIntent() = false, want true")
	}
	if intent.Domain != reducercontract.DomainCloudResourceOwnershipCorrelation {
		t.Fatalf("Domain = %q, want %q", intent.Domain, reducercontract.DomainCloudResourceOwnershipCorrelation)
	}
	if intent.EntityKey != "aws_resource_materialization:scope-aws-1" {
		t.Fatalf("EntityKey = %q, want aws_resource_materialization:scope-aws-1", intent.EntityKey)
	}
	if intent.FactID != "fact-aws-res-1" {
		t.Fatalf("FactID = %q, want fact-aws-res-1", intent.FactID)
	}
	if intent.SourceSystem != "aws_cloud" {
		t.Fatalf("SourceSystem = %q, want aws_cloud", intent.SourceSystem)
	}
}

func TestBuildOwnershipCorrelationReducerIntentSkipsWhenNoAWSResource(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactID: "fact-rel", FactKind: cloud.AWSRelationshipFactKind},
	})
	if _, ok := BuildOwnershipCorrelationReducerIntent("scope-aws-1", "gen-1", lookup); ok {
		t.Fatal("BuildOwnershipCorrelationReducerIntent() = true without aws_resource, want false")
	}
}
