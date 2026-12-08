// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildDNSRecordMaterializationReducerIntent(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "aws:123456789012:us-east-1:route53"
		generationID = "gen-1"
	)

	cases := []struct {
		name         string
		envelopes    []facts.Envelope
		wantOK       bool
		wantFactID   string
		wantSource   string
		wantEntityID string
	}{
		{
			name: "aws dns record triggers",
			envelopes: []facts.Envelope{{
				FactID: "f-aws-dns", ScopeID: scopeID, GenerationID: generationID,
				FactKind: cloud.AWSDNSRecordFactKind, SourceRef: facts.Ref{SourceSystem: "aws"},
			}},
			wantOK: true, wantFactID: "f-aws-dns", wantSource: "aws",
			wantEntityID: "dns_record_materialization:" + scopeID,
		},
		{
			name: "gcp dns record triggers",
			envelopes: []facts.Envelope{{
				FactID: "f-gcp-dns", ScopeID: scopeID, GenerationID: generationID,
				FactKind: cloud.GCPDNSRecordFactKind, SourceRef: facts.Ref{SourceSystem: "gcp"},
			}},
			wantOK: true, wantFactID: "f-gcp-dns", wantSource: "gcp",
			wantEntityID: "dns_record_materialization:" + scopeID,
		},
		{
			name: "azure dns record triggers",
			envelopes: []facts.Envelope{{
				FactID: "f-azure-dns", ScopeID: scopeID, GenerationID: generationID,
				FactKind: cloud.AzureDNSRecordFactKind, SourceRef: facts.Ref{SourceSystem: "azure"},
			}},
			wantOK: true, wantFactID: "f-azure-dns", wantSource: "azure",
			wantEntityID: "dns_record_materialization:" + scopeID,
		},
		{
			name: "cloudflare dns record triggers",
			envelopes: []facts.Envelope{{
				FactID: "f-cf-dns", ScopeID: "cloudflare:acct-1:global", GenerationID: generationID,
				FactKind: cloud.CloudflareDNSRecordFactKind, SourceRef: facts.Ref{SourceSystem: "cloudflare"},
			}},
			wantOK: true, wantFactID: "f-cf-dns", wantSource: "cloudflare",
			wantEntityID: "dns_record_materialization:" + scopeID,
		},
		{
			name: "cloudflare zone fallback triggers for retraction",
			envelopes: []facts.Envelope{{
				FactID: "f-cf-zone", ScopeID: "cloudflare:acct-1:global", GenerationID: generationID,
				FactKind: cloud.CloudflareZoneFactKind, SchemaVersion: cloud.CloudflareZoneSchemaVersion,
				SourceRef: facts.Ref{SourceSystem: "cloudflare"},
				Payload: map[string]any{
					"account_id": "acct-1", "zone_id": "zone-1",
					"zone_name": "example.com", "status": "active",
				},
			}},
			wantOK: true, wantFactID: "f-cf-zone", wantSource: "cloudflare",
			wantEntityID: "dns_record_materialization:" + scopeID,
		},
		{
			name: "route53 hosted zone fallback triggers for retraction",
			envelopes: []facts.Envelope{{
				FactID: "f-aws-zone", ScopeID: scopeID, GenerationID: generationID,
				FactKind: cloud.AWSResourceFactKind, SchemaVersion: cloud.AWSResourceSchemaVersion,
				SourceRef: facts.Ref{SourceSystem: "aws"},
				Payload: map[string]any{
					"account_id": "123456789012", "region": "us-east-1",
					"resource_id": "Z123", "resource_type": "aws_route53_hosted_zone",
				},
			}},
			wantOK: true, wantFactID: "f-aws-zone", wantSource: "aws",
			wantEntityID: "dns_record_materialization:" + scopeID,
		},
		{
			name: "unrelated aws resource does not trigger",
			envelopes: []facts.Envelope{{
				FactID: "f-aws-s3", ScopeID: scopeID, GenerationID: generationID,
				FactKind: cloud.AWSResourceFactKind, SchemaVersion: cloud.AWSResourceSchemaVersion,
				SourceRef: facts.Ref{SourceSystem: "aws"},
				Payload: map[string]any{
					"account_id": "123456789012", "region": "us-east-1",
					"resource_id": "bucket-a", "resource_type": "aws_s3_bucket",
				},
			}},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup(tc.envelopes)
			intent, ok := BuildDNSRecordMaterializationReducerIntent(scopeID, generationID, lookup)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if intent.Domain != reducer.DomainDNSRecordMaterialization {
				t.Fatalf("Domain = %q, want %q", intent.Domain, reducer.DomainDNSRecordMaterialization)
			}
			if intent.FactID != tc.wantFactID {
				t.Fatalf("FactID = %q, want %q", intent.FactID, tc.wantFactID)
			}
			if intent.EntityKey != tc.wantEntityID {
				t.Fatalf("EntityKey = %q, want %q", intent.EntityKey, tc.wantEntityID)
			}
			if intent.SourceSystem != tc.wantSource {
				t.Fatalf("SourceSystem = %q, want %q", intent.SourceSystem, tc.wantSource)
			}
		})
	}
}
