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
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type stubFactLoader struct {
	envelopes []facts.Envelope
}

func (s stubFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return s.envelopes, nil
}

type stubDNSStore struct {
	accountResources map[string][]clouddns.AccountResourceFact
	siblingScopes    map[string][]clouddns.AccountSiblingScope
	replacedScopeID  string
	replacedGenID    string
	replacedRecords  []clouddns.Record
	replaceCalls     int
	loadAccountCalls int
	listSiblingCalls int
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
	// Enforce the canonical_nodes_committed contract in the two-scope stub too:
	// when siblingScopes are modeled for this account, filter out any sibling
	// scope that has not committed canonical nodes yet.
	siblings := s.siblingScopes[provider+":"+accountID]
	if len(siblings) == 0 {
		return s.accountResources[provider+":"+accountID], nil
	}
	uncommitted := make(map[string]bool, len(siblings))
	for _, sib := range siblings {
		if !sib.GenerationActive || !sib.NodesCommitted {
			uncommitted[sib.ScopeID] = true
		}
	}
	all := s.accountResources[provider+":"+accountID]
	filtered := make([]clouddns.AccountResourceFact, 0, len(all))
	for _, row := range all {
		if uncommitted[row.ScopeID] {
			continue
		}
		filtered = append(filtered, row)
	}
	return filtered, nil
}

func (s *stubDNSStore) ListAccountSiblingScopes(_ context.Context, provider, accountID, excludeScopeID string) ([]clouddns.AccountSiblingScope, error) {
	s.listSiblingCalls++
	var out []clouddns.AccountSiblingScope
	for _, sc := range s.siblingScopes[provider+":"+accountID] {
		if sc.ScopeID == excludeScopeID {
			continue
		}
		out = append(out, sc)
	}
	return out, nil
}

type stubWaitLedger struct {
	rows map[string]crossscope.ReadinessWait
}

func (l *stubWaitLedger) GetReadinessWait(_ context.Context, scopeID string, domain reducercontract.Domain) (crossscope.ReadinessWait, bool, error) {
	row, ok := l.rows[scopeID+"|"+string(domain)]
	return row, ok, nil
}

func (l *stubWaitLedger) UpsertReadinessWait(_ context.Context, row crossscope.ReadinessWait) error {
	key := row.ScopeID + "|" + string(row.Domain)
	existing, exists := l.rows[key]
	if exists && row.AnchorEpoch < existing.AnchorEpoch {
		return nil
	}
	row.RowVersion = existing.RowVersion + 1
	l.rows[key] = row
	return nil
}

func (l *stubWaitLedger) ClearReadinessWait(_ context.Context, row crossscope.ReadinessWait) error {
	key := row.ScopeID + "|" + string(row.Domain)
	existing, exists := l.rows[key]
	if exists && row.RowVersion != existing.RowVersion {
		return nil
	}
	row.RowVersion = existing.RowVersion + 1
	l.rows[key] = row
	return nil
}

type stubGraphWriter struct {
	nodes             []map[string]any
	edges             []map[string]any
	retractScopeEdges int
	retractEdges      int
	retractNodes      int
}

func (s *stubGraphWriter) WriteDNSRecordNodes(_ context.Context, nodes []map[string]any, _, _, _ string) error {
	s.nodes = append(s.nodes, nodes...)
	return nil
}

func (s *stubGraphWriter) WriteDNSRecordEdges(_ context.Context, edges []map[string]any, scopeID, generationID, _ string) error {
	for _, edge := range edges {
		copied := make(map[string]any, len(edge)+2)
		for k, v := range edge {
			copied[k] = v
		}
		copied["scope_id"] = scopeID
		copied["generation_id"] = generationID
		s.edges = append(s.edges, copied)
	}
	return nil
}

func (s *stubGraphWriter) RetractDNSRecordEdges(_ context.Context, scopeIDs []string, _, _ string) error {
	s.retractScopeEdges++
	drop := make(map[string]struct{}, len(scopeIDs))
	for _, id := range scopeIDs {
		drop[id] = struct{}{}
	}
	kept := s.edges[:0]
	for _, edge := range s.edges {
		scopeID, _ := edge["scope_id"].(string)
		if _, ok := drop[scopeID]; ok {
			continue
		}
		kept = append(kept, edge)
	}
	s.edges = kept
	return nil
}

func (s *stubGraphWriter) RetractStaleDNSRecordEdges(_ context.Context, scopeID, generationID, _ string) error {
	s.retractEdges++
	kept := s.edges[:0]
	for _, edge := range s.edges {
		edgeScope, _ := edge["scope_id"].(string)
		edgeGen, _ := edge["generation_id"].(string)
		if edgeScope == scopeID && edgeGen != generationID {
			continue
		}
		kept = append(kept, edge)
	}
	s.edges = kept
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

func TestHandlerS3BareVirtualHostedEndpointPositiveAndNegative(t *testing.T) {
	t.Parallel()

	const (
		scopeID   = "aws:123456789012:us-east-1:route53"
		genID     = "gen-s3-bare"
		accountID = "123456789012"
	)
	now := time.Now().UTC()
	bucketUID := payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_s3_bucket", "static-assets")
	cnBucketUID := payloadcore.CloudResourceUID(accountID, "cn-north-1", "aws_s3_bucket", "cn-assets")
	zoneUID := payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_route53_hosted_zone", "Z222")

	store := &stubDNSStore{
		accountResources: map[string][]clouddns.AccountResourceFact{
			"aws:" + accountID: {
				{
					FactID: "f-s3-global", ScopeID: "aws:123456789012:us-east-1:s3", GenerationID: "gen-s3",
					FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
					Payload: mustJSON(t, map[string]any{
						"account_id": accountID, "region": "us-east-1",
						"resource_id": "static-assets", "name": "static-assets", "resource_type": "aws_s3_bucket",
					}),
				},
				{
					FactID: "f-s3-cn", ScopeID: "aws:123456789012:cn-north-1:s3", GenerationID: "gen-s3-cn",
					FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
					Payload: mustJSON(t, map[string]any{
						"account_id": accountID, "region": "cn-north-1",
						"resource_id": "cn-assets", "name": "cn-assets", "resource_type": "aws_s3_bucket",
					}),
				},
			},
		},
	}

	envelopes := []facts.Envelope{
		{
			FactID: "f-zone", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSResourceFactKind, SchemaVersion: cloud.AWSResourceSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1",
				"resource_id": "Z222", "resource_type": "aws_route53_hosted_zone",
				"name": "example.org.",
			},
		},
		{
			FactID: "dns-bare-com", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z222",
				"record_name": "assets.example.org.", "normalized_record_name": "assets.example.org", "record_type": "CNAME",
				"values": []string{"static-assets.s3.amazonaws.com."},
			},
		},
		{
			FactID: "dns-bare-cn", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z222",
				"record_name": "cn.example.org.", "normalized_record_name": "cn.example.org", "record_type": "CNAME",
				"values": []string{"cn-assets.s3.amazonaws.com.cn"},
			},
		},
		{
			FactID: "dns-apex-neg", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z222",
				"record_name": "apex.example.org.", "normalized_record_name": "apex.example.org", "record_type": "CNAME",
				"values": []string{"s3.amazonaws.com"},
			},
		},
		{
			FactID: "dns-external-neg", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "us-east-1", "hosted_zone_id": "Z222",
				"record_name": "ext.example.org.", "normalized_record_name": "ext.example.org", "record_type": "CNAME",
				"values": []string{"static-assets.s3.example.org"},
			},
		},
	}

	graph := &stubGraphWriter{}
	handler := Handler{
		FactLoader:      stubFactLoader{envelopes: envelopes},
		Store:           store,
		GraphWriter:     graph,
		ReadinessLookup: readyAllCloudResources(scopeID, genID),
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		Domain: reducercontract.DomainDNSRecordMaterialization, ScopeID: scopeID, GenerationID: genID,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	byName := map[string]clouddns.Record{}
	for _, rec := range store.replacedRecords {
		byName[rec.NormalizedRecordName] = rec
	}
	if got := byName["assets.example.org"].TargetCloudResourceUID; got != bucketUID {
		t.Fatalf("assets.example.org target UID = %q, want %q", got, bucketUID)
	}
	if got := byName["assets.example.org"].ZoneCloudResourceUID; got != zoneUID {
		t.Fatalf("assets.example.org zone UID = %q, want %q", got, zoneUID)
	}
	if got := byName["cn.example.org"].TargetCloudResourceUID; got != cnBucketUID {
		t.Fatalf("cn.example.org target UID = %q, want %q", got, cnBucketUID)
	}
	if got := byName["apex.example.org"].TargetCloudResourceUID; got != "" {
		t.Fatalf("apex.example.org target UID = %q, want empty", got)
	}
	if got := byName["ext.example.org"].TargetCloudResourceUID; got != "" {
		t.Fatalf("ext.example.org target UID = %q, want empty", got)
	}
	if name, ok := s3BucketNameFromEndpointHost(".s3.amazonaws.com"); ok || name != "" {
		t.Fatalf("empty bucket prefix (.s3.amazonaws.com) = (%q, %v), want (\"\", false)", name, ok)
	}
}

func TestHandlerCaseNormalizationAzureSubFallbackAndUnfingerprintedTargets(t *testing.T) {
	t.Parallel()

	const (
		azScope  = "azure:sub:mixed"
		awsScope = "aws:123456789012:us-east-1:route53"
		genID    = "gen-case-norm"
	)
	now := time.Now().UTC()
	upperSub := "11111111-2222-3333-4444-555555555555-Mixed"
	lowerSub := strings.ToLower(upperSub)
	azZoneNorm := "/subscriptions/" + lowerSub + "/resourcegroups/rg/providers/microsoft.network/dnszones/case.example.com"

	azStore := &stubDNSStore{
		accountResources: map[string][]clouddns.AccountResourceFact{
			"azure:" + lowerSub: {
				{
					FactID: "f-az-zone-ext", ScopeID: "azure:sub:zones", GenerationID: "gen-zones",
					FactKind: cloud.AzureCloudResourceFactKind, ObservedAt: now,
					Payload: mustJSON(t, map[string]any{
						"arm_resource_id":        "/subscriptions/" + upperSub + "/resourceGroups/RG/providers/Microsoft.Network/dnsZones/case.example.com",
						"normalized_resource_id": azZoneNorm,
						"resource_type":          "Microsoft.Network/dnsZones",
						"subscription_id":        upperSub,
						"location":               "global",
						"resource_name":          "case.example.com",
					}),
				},
			},
		},
	}
	azHandler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{
				FactID: "f-az-rec-norm-only", ScopeID: azScope, GenerationID: genID,
				FactKind: cloud.AzureDNSRecordFactKind, SchemaVersion: cloud.AzureDNSRecordSchemaVersion,
				ObservedAt: now,
				Payload: map[string]any{
					"zone_arm_resource_id":    "",
					"zone_normalized_id":      azZoneNorm,
					"record_type":             "CNAME",
					"record_name_fingerprint": "Fp:Az:MixedName",
					"target_fingerprints":     []string{"Fp:Az:HMACTarget"},
				},
			},
		}},
		Store:           azStore,
		GraphWriter:     &stubGraphWriter{},
		ReadinessLookup: readyAllCloudResources(azScope, genID),
	}
	if _, err := azHandler.Handle(context.Background(), reducercontract.Intent{
		Domain: reducercontract.DomainDNSRecordMaterialization, ScopeID: azScope, GenerationID: genID,
	}); err != nil {
		t.Fatalf("azHandler.Handle() error = %v", err)
	}
	if len(azStore.replacedRecords) != 1 {
		t.Fatalf("az replacedRecords = %d, want 1", len(azStore.replacedRecords))
	}
	azRec := azStore.replacedRecords[0]
	if azRec.AccountID != lowerSub {
		t.Fatalf("az AccountID = %q, want lowercased %q", azRec.AccountID, lowerSub)
	}
	if azRec.ZoneCloudResourceUID == "" {
		t.Fatal("az ZoneCloudResourceUID = empty, want resolved zone via ZoneNormalizedID fallback and lowercased subscription lookup")
	}
	if len(azRec.Targets) != 1 || azRec.Targets[0] != "Fp:Az:HMACTarget" {
		t.Fatalf("fingerprinted Azure Targets modified = %v, want exact [\"Fp:Az:HMACTarget\"]", azRec.Targets)
	}

	awsStore := &stubDNSStore{}
	awsHandler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{
				FactID: "f-aws-cname-mixed", ScopeID: awsScope, GenerationID: genID,
				FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
				ObservedAt: now,
				Payload: map[string]any{
					"account_id":             "123456789012",
					"region":                 "us-east-1",
					"hosted_zone_id":         "Z111",
					"record_name":            "Web.Example.COM.",
					"normalized_record_name": "web.example.com",
					"record_type":            "CNAME",
					"values":                 []string{"DualStack.ALB.us-east-1.elb.amazonaws.com."},
				},
			},
		}},
		Store:           awsStore,
		GraphWriter:     &stubGraphWriter{},
		ReadinessLookup: readyAllCloudResources(awsScope, genID),
	}
	if _, err := awsHandler.Handle(context.Background(), reducercontract.Intent{
		Domain: reducercontract.DomainDNSRecordMaterialization, ScopeID: awsScope, GenerationID: genID,
	}); err != nil {
		t.Fatalf("awsHandler.Handle() error = %v", err)
	}
	if len(awsStore.replacedRecords) != 1 {
		t.Fatalf("aws replacedRecords = %d, want 1", len(awsStore.replacedRecords))
	}
	gotTargets := awsStore.replacedRecords[0].Targets
	if len(gotTargets) != 1 || gotTargets[0] != "dualstack.alb.us-east-1.elb.amazonaws.com" {
		t.Fatalf("aws CNAME Targets = %v, want [\"dualstack.alb.us-east-1.elb.amazonaws.com\"]", gotTargets)
	}
}

func TestHandlerTwoScopeAWSSiblingReadinessPreventsSplitBrainAndConvergesOnCommit(t *testing.T) {
	t.Parallel()

	const (
		route53Scope = "aws:123456789012:aws-global:route53"
		elbv2Scope   = "aws:123456789012:us-east-1:elbv2"
		cfScope      = "aws:123456789012:aws-global:cloudfront"
		genR53       = "gen-r53-1"
		genALB       = "gen-alb-1"
		genCF        = "gen-cf-1"
		accountID    = "123456789012"
	)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	albUID := payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_elbv2_load_balancer", "alb-split")
	cfUID := payloadcore.CloudResourceUID(accountID, "aws-global", "aws_cloudfront_distribution", "CF123")

	envelopes := []facts.Envelope{
		{
			FactID: "f-r53-zone", ScopeID: route53Scope, GenerationID: genR53,
			FactKind: cloud.AWSResourceFactKind, SchemaVersion: cloud.AWSResourceSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "aws-global",
				"resource_id": "ZSPLIT", "resource_type": "aws_route53_hosted_zone",
				"name": "split.example.com.",
			},
		},
		{
			FactID: "dns-alb-alias", ScopeID: route53Scope, GenerationID: genR53,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "aws-global", "hosted_zone_id": "ZSPLIT",
				"record_name": "api.split.example.com.", "normalized_record_name": "api.split.example.com", "record_type": "A",
				"alias_target": map[string]any{"dns_name": "dualstack.alb-split.us-east-1.elb.amazonaws.com.", "hosted_zone_id": "Z35SXDOTRQ7X7K"},
			},
		},
		{
			FactID: "dns-cf-cname", ScopeID: route53Scope, GenerationID: genR53,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id": accountID, "region": "aws-global", "hosted_zone_id": "ZSPLIT",
				"record_name": "cdn.split.example.com.", "normalized_record_name": "cdn.split.example.com", "record_type": "CNAME",
				"values": []string{"d999.cloudfront.net"},
			},
		},
	}

	albFact := clouddns.AccountResourceFact{
		FactID: "f-alb-1", ScopeID: elbv2Scope, GenerationID: genALB,
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "us-east-1",
			"resource_id": "alb-split", "resource_type": "aws_elbv2_load_balancer",
			"attributes": map[string]any{"dns_name": "alb-split.us-east-1.elb.amazonaws.com"},
		}),
	}
	cfFact := clouddns.AccountResourceFact{
		FactID: "f-cf-1", ScopeID: cfScope, GenerationID: genCF,
		FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
		Payload: mustJSON(t, map[string]any{
			"account_id": accountID, "region": "aws-global",
			"resource_id": "CF123", "resource_type": "aws_cloudfront_distribution",
			"attributes": map[string]any{"domain_name": "d999.cloudfront.net"},
		}),
	}

	t.Run("defers with zero writes when ReadinessWaits is nil until sibling commits", func(t *testing.T) {
		t.Parallel()

		store := &stubDNSStore{
			accountResources: map[string][]clouddns.AccountResourceFact{
				"aws:" + accountID: {albFact, cfFact},
			},
			siblingScopes: map[string][]clouddns.AccountSiblingScope{
				"aws:" + accountID: {
					{ScopeID: cfScope, ActiveGenerationID: genCF, GenerationActive: true, NodesCommitted: true},
					{ScopeID: elbv2Scope, ActiveGenerationID: genALB, GenerationActive: true, NodesCommitted: false},
				},
			},
		}
		graph := &stubGraphWriter{}
		handler := Handler{
			FactLoader:      stubFactLoader{envelopes: envelopes},
			Store:           store,
			GraphWriter:     graph,
			ReadinessLookup: readyAllCloudResources(route53Scope, genR53),
		}
		intent := reducercontract.Intent{
			IntentID:     "i-two-scope-nil",
			Domain:       reducercontract.DomainDNSRecordMaterialization,
			ScopeID:      route53Scope,
			GenerationID: genR53,
		}
		_, err := handler.Handle(context.Background(), intent)
		var retryable interface{ Retryable() bool }
		var classed interface{ FailureClass() string }
		if !errors.As(err, &retryable) || !retryable.Retryable() ||
			!errors.As(err, &classed) || classed.FailureClass() != DNSRecordNodesNotReadyFailureClass {
			t.Fatalf("Handle() error = %v, want retryable %s", err, DNSRecordNodesNotReadyFailureClass)
		}
		if store.replaceCalls != 0 || len(graph.nodes) != 0 || len(graph.edges) != 0 {
			t.Fatalf("expected zero split-brain writes during deferral; replaceCalls=%d nodes=%d edges=%d",
				store.replaceCalls, len(graph.nodes), len(graph.edges))
		}

		// Sibling elbv2 commits canonical nodes; re-run converges Postgres + Neo4j.
		store.siblingScopes["aws:"+accountID][1].NodesCommitted = true
		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() after sibling commit error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded || store.replaceCalls != 1 {
			t.Fatalf("expected succeeded converge with replaceCalls=1, got status=%s replaceCalls=%d", res.Status, store.replaceCalls)
		}
		var gotALBUID string
		for _, r := range store.replacedRecords {
			if r.NormalizedRecordName == "api.split.example.com" {
				gotALBUID = r.TargetCloudResourceUID
			}
		}
		if gotALBUID != albUID {
			t.Fatalf("converged api TargetCloudResourceUID = %q, want %q", gotALBUID, albUID)
		}
		var routesToTargets []string
		for _, e := range graph.edges {
			if e["relationship_type"] == string(edgetype.RoutesTo) {
				routesToTargets = append(routesToTargets, e["target_uid"].(string))
			}
		}
		if len(routesToTargets) != 2 {
			t.Fatalf("ROUTES_TO edges = %v, want both %s and %s", routesToTargets, albUID, cfUID)
		}
	})

	t.Run("bounded ReadinessWaits prevents split-brain target write, skips polls, and converges with retract on sibling commit", func(t *testing.T) {
		t.Parallel()

		clock := now
		store := &stubDNSStore{
			accountResources: map[string][]clouddns.AccountResourceFact{
				"aws:" + accountID: {albFact, cfFact},
			},
			siblingScopes: map[string][]clouddns.AccountSiblingScope{
				"aws:" + accountID: {
					{ScopeID: cfScope, ActiveGenerationID: genCF, GenerationActive: true, NodesCommitted: true},
					{ScopeID: elbv2Scope, ActiveGenerationID: genALB, GenerationActive: true, NodesCommitted: false},
				},
			},
		}
		ledger := &stubWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		graph := &stubGraphWriter{}
		priorChecks := 0
		handler := Handler{
			FactLoader:      stubFactLoader{envelopes: envelopes},
			Store:           store,
			GraphWriter:     graph,
			ReadinessLookup: readyAllCloudResources(route53Scope, genR53),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
				priorChecks++
				return false, nil
			},
			ReadinessWaits:   ledger,
			ReadinessMaxWait: 10 * time.Minute,
			Now:              func() time.Time { return clock },
		}
		intent := reducercontract.Intent{
			IntentID:       "i-two-scope-wait",
			Domain:         reducercontract.DomainDNSRecordMaterialization,
			ScopeID:        route53Scope,
			GenerationID:   genR53,
			CycleStartedAt: now,
		}

		// Evaluation 1: defers with dnsRecordNodesNotReadyError; ready cf commits cleanly
		// while uncommitted alb leaves target_cloud_resource_uid = "" and 0 ALB ROUTES_TO (no split-brain).
		_, err := handler.Handle(context.Background(), intent)
		var classed interface{ FailureClass() string }
		if !errors.As(err, &classed) || classed.FailureClass() != DNSRecordNodesNotReadyFailureClass {
			t.Fatalf("eval 1 Handle() error = %v, want %s", err, DNSRecordNodesNotReadyFailureClass)
		}
		if store.replaceCalls != 1 {
			t.Fatalf("eval 1 replaceCalls = %d, want 1", store.replaceCalls)
		}
		for _, r := range store.replacedRecords {
			if r.NormalizedRecordName == "api.split.example.com" && r.TargetCloudResourceUID != "" {
				t.Fatalf("split-brain write! uncommitted ALB resolved TargetCloudResourceUID = %q", r.TargetCloudResourceUID)
			}
			if r.NormalizedRecordName == "cdn.split.example.com" && r.TargetCloudResourceUID != cfUID {
				t.Fatalf("ready CF target UID = %q, want %q", r.TargetCloudResourceUID, cfUID)
			}
		}
		for _, e := range graph.edges {
			if e["relationship_type"] == string(edgetype.RoutesTo) && e["target_uid"] == albUID {
				t.Fatalf("unexpected ROUTES_TO edge to uncommitted ALB %s", albUID)
			}
		}

		// Evaluation 2 (poll within MaxWait): no redundant Postgres or Neo4j writes.
		clock = clock.Add(time.Minute)
		pollGraph := &stubGraphWriter{}
		handler.GraphWriter = pollGraph
		if _, err := handler.Handle(context.Background(), intent); err == nil {
			t.Fatal("eval 2 poll unexpectedly succeeded while sibling uncommitted")
		}
		if store.replaceCalls != 1 || len(pollGraph.nodes) != 0 || len(pollGraph.edges) != 0 {
			t.Fatalf("unchanged poll mutated store/graph: replaceCalls=%d nodes=%d edges=%d",
				store.replaceCalls, len(pollGraph.nodes), len(pollGraph.edges))
		}

		// Evaluation 3 (sibling elbv2 commits canonical nodes): clears wait, forces retract, converges both ALB & CF.
		clock = clock.Add(time.Minute)
		store.siblingScopes["aws:"+accountID][1].NodesCommitted = true
		convergeGraph := &stubGraphWriter{}
		handler.GraphWriter = convergeGraph
		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("eval 3 converge error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded || store.replaceCalls != 2 {
			t.Fatalf("converged status=%s replaceCalls=%d, want succeeded/2", res.Status, store.replaceCalls)
		}
		if convergeGraph.retractScopeEdges != 1 || convergeGraph.retractNodes != 1 {
			t.Fatalf("expected scope-wide edge refresh + stale node retract on recommit, got retractScopeEdges=%d retractNodes=%d",
				convergeGraph.retractScopeEdges, convergeGraph.retractNodes)
		}
		var apiUID string
		for _, r := range store.replacedRecords {
			if r.NormalizedRecordName == "api.split.example.com" {
				apiUID = r.TargetCloudResourceUID
			}
		}
		if apiUID != albUID {
			t.Fatalf("converged api TargetCloudResourceUID = %q, want %q", apiUID, albUID)
		}
		if !ledger.rows[route53Scope+"|"+string(reducercontract.DomainDNSRecordMaterialization)].Cleared() {
			t.Fatal("expected ReadinessWait row cleared after sibling commit convergence")
		}
	})
}

func TestHandlerSameGenerationRecommitAndCompletionWakeRetractStaleRoutesToEdges(t *testing.T) {
	t.Parallel()

	const (
		accountID    = "222233334444"
		route53Scope = "aws:" + accountID + ":aws-global:route53"
		elbv2Scope   = "aws:" + accountID + ":us-east-1:elbv2"
		genR53       = "gen-r53-same"
		zoneID       = "ZSAMEGEN"
		albDNS       = "shared-api-alb.us-east-1.elb.amazonaws.com"
	)
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	albUID1 := payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_elbv2_load_balancer", "alb-1")
	albUID2 := payloadcore.CloudResourceUID(accountID, "us-east-1", "aws_elbv2_load_balancer", "alb-2")

	route53Envelopes := []facts.Envelope{
		{
			FactID: "f-dns-same", ScopeID: route53Scope, GenerationID: genR53,
			FactKind: cloud.AWSDNSRecordFactKind, SchemaVersion: cloud.AWSDNSRecordSchemaVersion,
			ObservedAt: now,
			Payload: map[string]any{
				"account_id":             accountID,
				"region":                 "aws-global",
				"hosted_zone_id":         zoneID,
				"record_name":            "api.same.example.com.",
				"normalized_record_name": "api.same.example.com",
				"record_type":            "A",
				"alias_target": map[string]any{
					"dns_name":       albDNS + ".",
					"hosted_zone_id": "Z35SXDOTRQ7X7K",
				},
			},
		},
	}

	makeALB := func(factID, resourceID, dnsName string) clouddns.AccountResourceFact {
		return clouddns.AccountResourceFact{
			FactID: factID, ScopeID: elbv2Scope, GenerationID: "gen-elb-1",
			FactKind: cloud.AWSResourceFactKind, ObservedAt: now,
			Payload: mustJSON(t, map[string]any{
				"account_id":    accountID,
				"region":        "us-east-1",
				"resource_id":   resourceID,
				"resource_type": "aws_elbv2_load_balancer",
				"attributes":    map[string]any{"dns_name": dnsName},
			}),
		}
	}

	for _, tc := range []struct {
		name          string
		attemptCount  int
		requeueReason string
	}{
		{name: "attempt_retry", attemptCount: 2},
		{name: "completion_wake", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonCompletionWake)},
		{name: "cross_scope_replay", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonCrossScopeReplay)},
		{name: "admin_reopen", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonAdminReopen)},
		{name: "maintenance_reopen", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonMaintenanceReopen)},
		{name: "recovery_redrive", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonRecoveryRedrive)},
	} {
		t.Run(tc.name+"_same_generation_retracts_ambiguous_routes_to_even_when_no_prior_gen", func(t *testing.T) {
			t.Parallel()
			store := &stubDNSStore{
				accountResources: map[string][]clouddns.AccountResourceFact{
					"aws:" + accountID: {makeALB("f-alb-1", "alb-1", albDNS)},
				},
			}
			graph := &stubGraphWriter{}
			handler := Handler{
				FactLoader:           stubFactLoader{envelopes: route53Envelopes},
				Store:                store,
				GraphWriter:          graph,
				ReadinessLookup:      readyAllCloudResources(route53Scope, genR53),
				PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
			}

			// Pass 1: initial run in genR53 commits ROUTES_TO -> albUID1.
			if _, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID: "i-pass-1", Domain: reducercontract.DomainDNSRecordMaterialization,
				ScopeID: route53Scope, GenerationID: genR53, AttemptCount: 1,
			}); err != nil {
				t.Fatalf("pass 1 Handle() error = %v", err)
			}
			if len(graph.edges) != 1 || graph.edges[0]["target_uid"] != albUID1 {
				t.Fatalf("pass 1 edges = %+v, want single ROUTES_TO -> %s", graph.edges, albUID1)
			}

			// Pass 2: same generation retried/reopened/replayed (no prior gen)
			// after a second ALB starts claiming the exact same DNS name (ambiguous -> fail closed, 0 ROUTES_TO).
			store.accountResources["aws:"+accountID] = []clouddns.AccountResourceFact{
				makeALB("f-alb-1", "alb-1", albDNS),
				makeALB("f-alb-2", "alb-2", albDNS),
			}
			if _, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID: "i-pass-2-wake", Domain: reducercontract.DomainDNSRecordMaterialization,
				ScopeID: route53Scope, GenerationID: genR53, AttemptCount: tc.attemptCount,
				RequeueReason: tc.requeueReason,
			}); err != nil {
				t.Fatalf("pass 2 %s Handle() error = %v", tc.name, err)
			}
			if graph.retractScopeEdges != 1 {
				t.Fatalf("%s retractScopeEdges = %d, want 1", tc.name, graph.retractScopeEdges)
			}
			if len(graph.edges) != 0 {
				t.Fatalf("stale same-generation ROUTES_TO edge survived %s: %+v", tc.name, graph.edges)
			}
		})
	}

	t.Run("recommit_same_generation_replaces_stale_routes_to_target", func(t *testing.T) {
		t.Parallel()
		ledger := &stubWaitLedger{
			rows: map[string]crossscope.ReadinessWait{
				route53Scope + "|" + string(reducercontract.DomainDNSRecordMaterialization): {
					ScopeID:               route53Scope,
					Domain:                reducercontract.DomainDNSRecordMaterialization,
					FirstDeferredAt:       now,
					CommittedGenerationID: genR53,
				},
			},
		}
		store := &stubDNSStore{
			accountResources: map[string][]clouddns.AccountResourceFact{
				"aws:" + accountID: {makeALB("f-alb-2", "alb-2", albDNS)},
			},
			siblingScopes: map[string][]clouddns.AccountSiblingScope{
				"aws:" + accountID: {{ScopeID: elbv2Scope, ActiveGenerationID: "gen-elb-1", GenerationActive: true, NodesCommitted: true}},
			},
		}
		graph := &stubGraphWriter{}
		// Seed prior same-generation ROUTES_TO -> albUID1 edge in Neo4j stub.
		_ = graph.WriteDNSRecordEdges(context.Background(), []map[string]any{
			{"source_uid": "dns:prior", "target_uid": albUID1, "relationship_type": string(edgetype.RoutesTo)},
		}, route53Scope, genR53, dnsEvidenceSource)

		handler := Handler{
			FactLoader:           stubFactLoader{envelopes: route53Envelopes},
			Store:                store,
			GraphWriter:          graph,
			ReadinessLookup:      readyAllCloudResources(route53Scope, genR53),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
			ReadinessWaits:       ledger,
			Now:                  func() time.Time { return now.Add(time.Minute) },
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-recommit", Domain: reducercontract.DomainDNSRecordMaterialization,
			ScopeID: route53Scope, GenerationID: genR53, AttemptCount: 2,
		}); err != nil {
			t.Fatalf("recommit Handle() error = %v", err)
		}
		if graph.retractScopeEdges != 1 {
			t.Fatalf("recommit retractScopeEdges = %d, want 1", graph.retractScopeEdges)
		}
		if len(graph.edges) != 1 || graph.edges[0]["target_uid"] != albUID2 {
			t.Fatalf("recommit edges = %+v, want ONLY ROUTES_TO -> %s (stale %s must be retracted)", graph.edges, albUID2, albUID1)
		}
	})
}
