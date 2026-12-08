// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildCloudSecurityFindingMaterializationReducerIntent(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "aws:123456789012:us-east-1:guardduty"
		generationID = "gen-findings-1"
	)

	t.Run("fires anchored to earliest cloud_security_finding fact", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{
				FactID:   "aws-res-1",
				FactKind: cloud.AWSResourceFactKind,
			},
			{
				FactID:        "finding-1",
				FactKind:      cloud.SecurityFindingFactKind,
				CollectorKind: "collector-aws-cloud",
				SourceRef:     facts.Ref{SourceSystem: " guardduty "},
			},
			{
				FactID:   "finding-2",
				FactKind: cloud.SecurityFindingFactKind,
			},
		})

		intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok {
			t.Fatal("BuildCloudSecurityFindingMaterializationReducerIntent() ok = false, want true")
		}
		if intent.Domain != reducer.DomainCloudSecurityFindingMaterialization {
			t.Fatalf("Domain = %q, want %q", intent.Domain, reducer.DomainCloudSecurityFindingMaterialization)
		}
		if intent.ScopeID != scopeID || intent.GenerationID != generationID {
			t.Fatalf("Scope/Gen = %q/%q, want %q/%q", intent.ScopeID, intent.GenerationID, scopeID, generationID)
		}
		if intent.EntityKey != "cloud_security_finding_materialization:"+scopeID {
			t.Fatalf("EntityKey = %q, want %q", intent.EntityKey, "cloud_security_finding_materialization:"+scopeID)
		}
		if intent.FactID != "finding-1" {
			t.Fatalf("FactID = %q, want earliest finding fact %q", intent.FactID, "finding-1")
		}
		if intent.SourceSystem != "guardduty" {
			t.Fatalf("SourceSystem = %q, want %q", intent.SourceSystem, "guardduty")
		}
	})

	t.Run("skips when no cloud_security_finding fact present", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{FactID: "aws-res-1", FactKind: cloud.AWSResourceFactKind},
		})

		if _, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup); ok {
			t.Fatal("expected ok = false when no cloud_security_finding facts exist")
		}
	})
}
