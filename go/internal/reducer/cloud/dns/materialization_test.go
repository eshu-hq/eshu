// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

type stubFactLoader struct {
	envelopes []facts.Envelope
}

func (s stubFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return s.envelopes, nil
}

type stubDNSStore struct {
	accountResources map[string][]clouddns.AccountResourceFact
	replacedScopeID  string
	replacedGenID    string
	replacedRecords  []clouddns.Record
	replaceCalls     int
	loadAccountCalls int
}

func (s *stubDNSStore) ReplaceGenerationRecords(_ context.Context, scopeID, generationID string, records []clouddns.Record) error {
	s.replaceCalls++
	s.replacedScopeID = scopeID
	s.replacedGenID = generationID
	s.replacedRecords = append([]clouddns.Record(nil), records...)
	return nil
}

func (s *stubDNSStore) LoadActiveAccountResources(_ context.Context, provider, accountID string) ([]clouddns.AccountResourceFact, error) {
	s.loadAccountCalls++
	return s.accountResources[provider+":"+accountID], nil
}

type stubGraphWriter struct {
	nodes        []map[string]any
	edges        []map[string]any
	retractEdges int
	retractNodes int
}

func (s *stubGraphWriter) WriteDNSRecordNodes(_ context.Context, nodes []map[string]any, _, _, _ string) error {
	s.nodes = append(s.nodes, nodes...)
	return nil
}

func (s *stubGraphWriter) WriteDNSRecordEdges(_ context.Context, edges []map[string]any, _, _, _ string) error {
	s.edges = append(s.edges, edges...)
	return nil
}

func (s *stubGraphWriter) RetractStaleDNSRecordEdges(context.Context, string, string, string) error {
	s.retractEdges++
	return nil
}

func (s *stubGraphWriter) RetractStaleDNSRecordNodes(context.Context, string, string, string) error {
	s.retractNodes++
	return nil
}

func readyAllCloudResources(scopeID, generationID string) gpphase.ReadinessLookup {
	return func(k gpphase.PhaseKey, p gpphase.Phase) (bool, bool) {
		if p != gpphase.PhaseCanonicalNodesCommitted {
			return false, false
		}
		return k.ScopeID == scopeID && k.GenerationID == generationID, true
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func TestHandlerAWSExactResolutionAmbiguityAndSameScopeStaleExclusion(t *testing.T) {
	t.Parallel()

	const (
		scopeID   = "aws:123456789012:us-east-1:route53"
		genID     = "gen-new"
		accountID = "123456789012"
	)

	now := time.Now().UTC()
	zoneFact := facts.Envelope{
		FactID: "f-zone", ScopeID: scopeID, GenerationID: genID,
		FactKind: cloud.AWSResourceFactKind, SchemaVersion: cloud.AWSResourceSchemaVersion,
		ObservedAt: now,
		Payload: map[string]any{
			"account_id": accountID, "region": "us-east-1",
			"resource_id": "Z111", "resource_type": "aws_route53_hosted_zone",
			"name":       "example.com.",
			"attributes": map[string]any{"route53_hosted_zone_id": "Z111"},
		},
	}

	albFact := clouddns.AccountResourceFact{
		FactID: "f-alb", ScopeID: "aws:123456789012:us-east-1:elbv2", GenerationID: "gen-alb",
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "us-east-1",
			"resource_id": "alb-1", "resource_type": "aws_elbv2_load_balancer",
			"tags":       map[string]string{"eshu:repo_id": "repo:web"},
			"attributes": map[string]any{"dns_name": "app-123.us-east-1.elb.amazonaws.com"},
		}),
	}
	cfFact := clouddns.AccountResourceFact{
		FactID: "f-cf", ScopeID: "aws:123456789012:us-east-1:cloudfront", GenerationID: "gen-cf",
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "us-east-1",
			"resource_id": "EDFDVBD632BHDS5", "resource_type": "aws_cloudfront_distribution",
			"attributes": map[string]any{"domain_name": "d111111abcdef8.cloudfront.net", "aliases": []string{"cdn.example.com"}},
		}),
	}
	apigwFact := clouddns.AccountResourceFact{
		FactID: "f-apigw", ScopeID: "aws:123456789012:us-east-1:apigw", GenerationID: "gen-apigw",
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "us-east-1",
			"resource_id": "api.example.com", "resource_type": "aws_apigateway_domain_name",
			"attributes": map[string]any{"regional_domain_name": "d-abc.execute-api.us-east-1.amazonaws.com"},
		}),
	}
	s3Fact := clouddns.AccountResourceFact{
		FactID: "f-s3", ScopeID: "aws:123456789012:us-east-1:s3", GenerationID: "gen-s3",
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "us-east-1",
			"resource_id": "static-assets", "name": "static-assets", "resource_type": "aws_s3_bucket",
			"attributes": map[string]any{"website_redirect_host_name": "redir.example.com"},
		}),
	}
	ambig1 := clouddns.AccountResourceFact{
		FactID: "f-amb1", ScopeID: "aws:123456789012:us-west-2:elbv2", GenerationID: "gen-a1",
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "us-west-2",
			"resource_id": "alb-amb1", "resource_type": "aws_elbv2_load_balancer",
			"attributes": map[string]any{"dns_name": "shared.example.elb.amazonaws.com"},
		}),
	}
	ambig2 := clouddns.AccountResourceFact{
		FactID: "f-amb2", ScopeID: "aws:123456789012:eu-west-1:elbv2", GenerationID: "gen-a2",
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "eu-west-1",
			"resource_id": "alb-amb2", "resource_type": "aws_elbv2_load_balancer",
			"attributes": map[string]any{"dns_name": "shared.example.elb.amazonaws.com"},
		}),
	}
	staleSameScope := clouddns.AccountResourceFact{
		FactID: "f-stale-zone", ScopeID: scopeID, GenerationID: "gen-old",
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now.Add(-time.Hour),
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "us-east-1",
			"resource_id": "Z111-stale", "resource_type": "aws_route53_hosted_zone",
			"attributes": map[string]any{"route53_hosted_zone_id": "Z111"},
		}),
	}

	dnsEnvelopes := []facts.Envelope{
		zoneFact,
		{
			FactID: "dns-alb", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z111",
				"record_name": "app.example.com.", "normalized_record_name": "app.example.com", "record_type": "A",
				"alias_target": map[string]any{"dns_name": "dualstack.app-123.us-east-1.elb.amazonaws.com.", "normalized_dns_name": "dualstack.app-123.us-east-1.elb.amazonaws.com", "hosted_zone_id": "Z35SXDOTRQ7X7K"},
			},
		},
		{
			FactID: "dns-cf", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z111",
				"record_name": "cdn.example.com", "normalized_record_name": "cdn.example.com", "record_type": "CNAME",
				"values": []string{"cdn.example.com."},
			},
		},
		{
			FactID: "dns-apigw", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z111",
				"record_name": "api.example.com", "normalized_record_name": "api.example.com", "record_type": "CNAME",
				"values": []string{"d-abc.execute-api.us-east-1.amazonaws.com"},
			},
		},
		{
			FactID: "dns-s3", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z111",
				"record_name": "static.example.com", "normalized_record_name": "static.example.com", "record_type": "CNAME",
				"values": []string{"static-assets.s3-website-us-east-1.amazonaws.com"},
			},
		},
		{
			FactID: "dns-ambig", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z111",
				"record_name": "shared.example.com", "normalized_record_name": "shared.example.com", "record_type": "CNAME",
				"values": []string{"shared.example.elb.amazonaws.com"},
			},
		},
		{
			FactID: "dns-bad", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload:    map[string]any{"account_id": accountID},
		},
	}

	store := &stubDNSStore{
		accountResources: map[string][]clouddns.AccountResourceFact{
			"aws:" + accountID: {albFact, cfFact, apigwFact, s3Fact, ambig1, ambig2, staleSameScope},
		},
	}
	graph := &stubGraphWriter{}
	handler := Handler{
		FactLoader:           stubFactLoader{envelopes: dnsEnvelopes},
		Store:                store,
		GraphWriter:          graph,
		ReadinessLookup:      readyAllCloudResources(scopeID, genID),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-1",
		Domain:       reducercontract.DomainDNSRecordMaterialization,
		ScopeID:      scopeID,
		GenerationID: genID,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(store.replacedRecords) != 5 {
		t.Fatalf("replacedRecords = %d, want 5 valid records", len(store.replacedRecords))
	}
	if len(res.SubSignals) == 0 {
		t.Fatal("expected quarantined input_invalid subsignal for malformed dns-bad fact")
	}
	if graph.retractEdges != 1 || graph.retractNodes != 1 {
		t.Fatalf("retractEdges=%d retractNodes=%d, want 1/1", graph.retractEdges, graph.retractNodes)
	}

	byName := map[string]clouddns.Record{}
	for _, r := range store.replacedRecords {
		byName[r.NormalizedRecordName] = r
	}
	wantZoneUID := payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_route53_hosted_zone", "Z111")
	if got := byName["app.example.com"].ZoneCloudResourceUID; got != wantZoneUID {
		t.Fatalf("app zone UID = %q, want %q (same-scope stale zone excluded)", got, wantZoneUID)
	}
	if got := byName["app.example.com"].TargetCloudResourceUID; got != payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_elbv2_load_balancer", "alb-1") {
		t.Fatalf("app target UID = %q, want dualstack ALB match", got)
	}
	if got := byName["app.example.com"].OwningRepoID; got != "repo:web" {
		t.Fatalf("app owning_repo_id = %q, want repo:web", got)
	}
	if got := byName["cdn.example.com"].TargetCloudResourceUID; got != payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_cloudfront_distribution", "EDFDVBD632BHDS5") {
		t.Fatalf("cdn target UID = %q", got)
	}
	if got := byName["api.example.com"].TargetCloudResourceUID; got != payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_apigateway_domain_name", "api.example.com") {
		t.Fatalf("api target UID = %q", got)
	}
	if got := byName["static.example.com"].TargetCloudResourceUID; got != payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_s3_bucket", "static-assets") {
		t.Fatalf("s3 target UID = %q", got)
	}
	if got := byName["shared.example.com"].TargetCloudResourceUID; got != "" {
		t.Fatalf("ambiguous target UID = %q, want empty fail-closed", got)
	}

	var inZoneCount, routesToCount int
	for _, e := range graph.edges {
		switch e["relationship_type"] {
		case string(edgetype.InZone):
			inZoneCount++
		case string(edgetype.RoutesTo):
			routesToCount++
			if src, _ := e["source_uid"].(string); strings.Contains(src, "shared") {
				t.Fatal("ambiguous record emitted ROUTES_TO")
			}
		}
	}
	if inZoneCount != 5 || routesToCount != 4 {
		t.Fatalf("inZoneCount=%d routesToCount=%d, want 5/4", inZoneCount, routesToCount)
	}
}

func TestHandlerGCPAndAzureFingerprintedMaterializeInZoneWithoutRoutesTo(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "gcp:demo-proj:global:dns"
		genID   = "gen-1"
	)

	gcpZoneFull := "//dns.googleapis.com/projects/demo-proj/managedZones/demo-zone"
	azureZoneARM := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Network/dnsZones/azure.example.com"

	envelopes := []facts.Envelope{
		{
			FactID: "f-gcp-zone", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.GCPCloudResourceFactKind, SchemaVersion: cloud.GCPCloudResourceSchemaVersion,
			Payload: map[string]any{
				"full_resource_name": gcpZoneFull,
				"asset_type":         "dns.googleapis.com/ManagedZone",
				"project_id":         "demo-proj",
				"location":           "global",
				"display_name":       "example.com.",
			},
		},
		{
			FactID: "f-gcp-rec", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.GCPDNSRecordFactKind, SchemaVersion: cloud.GCPDNSRecordSchemaVersion,
			Payload: map[string]any{
				"managed_zone_full_resource_name": gcpZoneFull,
				"managed_zone_project_id":         "demo-proj",
				"record_type":                     "A",
				"record_name_fingerprint":         "fp:rec:1",
				"target_fingerprints":             []string{"fp:tgt:1"},
			},
		},
		{
			FactID: "f-az-zone", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AzureCloudResourceFactKind, SchemaVersion: cloud.AzureCloudResourceSchemaVersion,
			Payload: map[string]any{
				"arm_resource_id":        azureZoneARM,
				"normalized_resource_id": strings.ToLower(azureZoneARM),
				"resource_type":          "microsoft.network/dnszones",
				"subscription_id":        "sub-1",
				"location":               "global",
				"resource_name":          "azure.example.com",
			},
		},
		{
			FactID: "f-az-rec", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AzureDNSRecordFactKind, SchemaVersion: cloud.AzureDNSRecordSchemaVersion,
			Payload: map[string]any{
				"zone_arm_resource_id":    azureZoneARM,
				"record_type":             "CNAME",
				"record_name_fingerprint": "fp:az:1",
				"target_fingerprints":     []string{"fp:az:tgt"},
			},
		},
	}

	store := &stubDNSStore{}
	graph := &stubGraphWriter{}
	handler := Handler{
		FactLoader:      stubFactLoader{envelopes: envelopes},
		Store:           store,
		GraphWriter:     graph,
		ReadinessLookup: readyAllCloudResources(scopeID, genID),
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-fp",
		Domain:       reducercontract.DomainDNSRecordMaterialization,
		ScopeID:      scopeID,
		GenerationID: genID,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(store.replacedRecords) != 2 {
		t.Fatalf("records = %d, want 2", len(store.replacedRecords))
	}
	for _, r := range store.replacedRecords {
		if !r.IsFingerprinted {
			t.Fatalf("expected IsFingerprinted=true for %s", r.Provider)
		}
		if r.ZoneCloudResourceUID == "" {
			t.Fatalf("expected ZoneCloudResourceUID resolved for %s", r.Provider)
		}
		if r.TargetCloudResourceUID != "" {
			t.Fatalf("fingerprinted %s record unexpectedly resolved TargetCloudResourceUID=%q", r.Provider, r.TargetCloudResourceUID)
		}
	}
	if len(graph.edges) != 2 {
		t.Fatalf("edges = %d, want 2 IN_ZONE edges", len(graph.edges))
	}
	for _, e := range graph.edges {
		if e["relationship_type"] != string(edgetype.InZone) {
			t.Fatalf("unexpected edge type %q for fingerprinted record", e["relationship_type"])
		}
	}
}

func TestHandlerDefersWhenCloudResourceNodesNotReady(t *testing.T) {
	t.Parallel()

	store := &stubDNSStore{}
	graph := &stubGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-aws-res", ScopeID: "s1", GenerationID: "g1",
			FactKind: cloud.AWSResourceFactKind, SchemaVersion: cloud.AWSResourceSchemaVersion,
			Payload: map[string]any{"account_id": "123", "region": "us-east-1", "resource_id": "Z1", "resource_type": "aws_route53_hosted_zone"},
		}}},
		Store:           store,
		GraphWriter:     graph,
		ReadinessLookup: func(gpphase.PhaseKey, gpphase.Phase) (bool, bool) { return false, false },
	}
	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		Domain:       reducercontract.DomainDNSRecordMaterialization,
		ScopeID:      "s1",
		GenerationID: "g1",
	})
	var retryable interface{ Retryable() bool }
	var classed interface{ FailureClass() string }
	if !errors.As(err, &retryable) || !retryable.Retryable() {
		t.Fatalf("expected retryable error, got %v", err)
	}
	if !errors.As(err, &classed) || classed.FailureClass() != DNSRecordNodesNotReadyFailureClass {
		t.Fatalf("expected FailureClass=%q, got %v", DNSRecordNodesNotReadyFailureClass, err)
	}
	if store.replaceCalls != 0 || len(graph.nodes) != 0 {
		t.Fatal("deferred handler must not touch Postgres or Neo4j")
	}
}
