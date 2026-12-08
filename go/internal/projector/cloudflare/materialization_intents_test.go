// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildCloudflareResourceMaterializationReducerIntent(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "cloudflare:cf-acct-1:global:cloudflare"
		generationID = "gen-cf-1"
	)

	allKinds := []string{
		cloud.CloudflareZoneFactKind,
		cloud.CloudflareDNSRecordFactKind,
		cloud.CloudflareWAFRulesetFactKind,
		cloud.CloudflareEdgeRuleFactKind,
		cloud.CloudflareZeroTrustTunnelFactKind,
		cloud.CloudflareAccessAppFactKind,
		cloud.CloudflareLogpushJobFactKind,
		cloud.CloudflareCollectionWarningFactKind,
	}

	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup([]facts.Envelope{{
				FactID:       "fact-" + kind,
				ScopeID:      scopeID,
				GenerationID: generationID,
				FactKind:     kind,
				SourceRef:    facts.Ref{SourceSystem: "cloudflare"},
			}})
			intent, ok := BuildCloudflareResourceMaterializationReducerIntent(scopeID, generationID, lookup)
			if !ok {
				t.Fatalf("expected intent for %q", kind)
			}
			if intent.Domain != reducer.DomainCloudflareResourceMaterialization {
				t.Fatalf("Domain = %q, want %q", intent.Domain, reducer.DomainCloudflareResourceMaterialization)
			}
			wantKey := "cloudflare_resource_materialization:" + scopeID
			if intent.EntityKey != wantKey {
				t.Fatalf("EntityKey = %q, want %q", intent.EntityKey, wantKey)
			}
			if intent.FactID != "fact-"+kind {
				t.Fatalf("FactID = %q, want %q", intent.FactID, "fact-"+kind)
			}
			if intent.SourceSystem != "cloudflare" {
				t.Fatalf("SourceSystem = %q, want cloudflare", intent.SourceSystem)
			}
		})
	}

	t.Run("unrelated fact kind does not trigger", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{{
			FactID:   "aws-1",
			FactKind: cloud.AWSResourceFactKind,
		}})
		if _, ok := BuildCloudflareResourceMaterializationReducerIntent(scopeID, generationID, lookup); ok {
			t.Fatal("unexpected intent for non-Cloudflare fact kind")
		}
	})
}
