// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"errors"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestHandlerCloudflareDNSRecordsAndZoneJoin(t *testing.T) {
	t.Parallel()

	const (
		scopeID   = "cloudflare:cf-acct-1:global"
		genID     = "gen-cf-1"
		accountID = "cf-acct-1"
		zoneID    = "zone-1"
	)
	zoneUID := cloudinventory.ResolveProviderIdentity(
		cloudinventory.ProviderCloudflare,
		"cloudflare:"+accountID+":global:cloudflare_zone:"+zoneID,
	).CloudResourceUID

	envelopes := []facts.Envelope{
		{
			FactID: "f-cf-zone", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.CloudflareZoneFactKind, SchemaVersion: cloud.CloudflareZoneSchemaVersion,
			Payload: map[string]any{
				"account_id": accountID,
				"zone_id":    zoneID,
				"zone_name":  "example.com",
				"status":     "active",
			},
		},
		{
			FactID: "f-cf-rec-clear", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.CloudflareDNSRecordFactKind, SchemaVersion: cloud.CloudflareDNSRecordSchemaVersion,
			Payload: map[string]any{
				"account_id":             accountID,
				"zone_id":                zoneID,
				"record_id":              "rec-1",
				"record_name":            "App.Example.com.",
				"normalized_record_name": "app.example.com",
				"record_type":            "CNAME",
				"proxied":                true,
				"zone_name":              "example.com",
				"target":                 "ALB-1.us-east-1.elb.amazonaws.com.",
				"normalized_target":      "alb-1.us-east-1.elb.amazonaws.com",
				"ttl_seconds":            int64(300),
			},
		},
		{
			FactID: "f-cf-rec-redacted", ScopeID: scopeID, GenerationID: genID,
			FactKind: cloud.CloudflareDNSRecordFactKind, SchemaVersion: cloud.CloudflareDNSRecordSchemaVersion,
			Payload: map[string]any{
				"account_id":             accountID,
				"zone_id":                zoneID,
				"record_id":              "rec-2",
				"record_name":            "secret.example.com",
				"normalized_record_name": "secret.example.com",
				"record_type":            "A",
				"proxied":                false,
				"target_redacted":        true,
				"target_fingerprint":     "fp:cf:rec2",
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
		IntentID:     "i-cf-dns",
		Domain:       reducercontract.DomainDNSRecordMaterialization,
		ScopeID:      scopeID,
		GenerationID: genID,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if got, want := len(store.replacedRecords), 2; got != want {
		t.Fatalf("replacedRecords = %d, want %d", got, want)
	}
	byName := make(map[string]int, len(store.replacedRecords))
	for i, r := range store.replacedRecords {
		byName[r.NormalizedRecordName] = i
		if r.Provider != "cloudflare" {
			t.Fatalf("record %q provider = %q, want cloudflare", r.NormalizedRecordName, r.Provider)
		}
		if r.ZoneCloudResourceUID != zoneUID {
			t.Fatalf("record %q ZoneCloudResourceUID = %q, want %q", r.NormalizedRecordName, r.ZoneCloudResourceUID, zoneUID)
		}
		if r.HostedZoneID != zoneID || r.HostedZoneName != "example.com" {
			t.Fatalf("record %q zone meta = (%q, %q), want (%q, example.com)", r.NormalizedRecordName, r.HostedZoneID, r.HostedZoneName, zoneID)
		}
	}

	clearRec := store.replacedRecords[byName["app.example.com"]]
	if clearRec.IsFingerprinted {
		t.Fatalf("unredacted cloudflare record unexpectedly marked IsFingerprinted")
	}
	if !slices.Equal(clearRec.Targets, []string{"alb-1.us-east-1.elb.amazonaws.com"}) {
		t.Fatalf("clear Targets = %v, want [alb-1.us-east-1.elb.amazonaws.com]", clearRec.Targets)
	}

	redactedRec := store.replacedRecords[byName["secret.example.com"]]
	if !redactedRec.IsFingerprinted {
		t.Fatalf("redacted cloudflare record must set IsFingerprinted=true")
	}
	if !slices.Equal(redactedRec.Targets, []string{"fp:cf:rec2"}) {
		t.Fatalf("redacted Targets = %v, want [fp:cf:rec2]", redactedRec.Targets)
	}

	if got, want := len(graph.edges), 2; got != want {
		t.Fatalf("edges = %d, want 2 IN_ZONE edges", got)
	}
	for _, e := range graph.edges {
		if e["relationship_type"] != string(edgetype.InZone) || e["target_uid"] != zoneUID {
			t.Fatalf("unexpected edge %+v, want IN_ZONE -> %s", e, zoneUID)
		}
	}
}

func TestHandlerDefersWhenCloudflareResourceNodesNotReady(t *testing.T) {
	t.Parallel()

	store := &stubDNSStore{}
	graph := &stubGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-cf-zone", ScopeID: "cloudflare:acct-1:global", GenerationID: "g1",
			FactKind: cloud.CloudflareZoneFactKind, SchemaVersion: cloud.CloudflareZoneSchemaVersion,
			Payload: map[string]any{"account_id": "acct-1", "zone_id": "z1", "zone_name": "example.com", "status": "active"},
		}}},
		Store:           store,
		GraphWriter:     graph,
		ReadinessLookup: func(readiness.PhaseKey, readiness.Phase) (bool, bool) { return false, false },
	}
	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		Domain:       reducercontract.DomainDNSRecordMaterialization,
		ScopeID:      "cloudflare:acct-1:global",
		GenerationID: "g1",
	})
	var classed interface{ FailureClass() string }
	if !errors.As(err, &classed) || classed.FailureClass() != DNSRecordNodesNotReadyFailureClass {
		t.Fatalf("expected FailureClass=%q, got %v", DNSRecordNodesNotReadyFailureClass, err)
	}
}

func TestHandlerCloudflareDNSEmitsProviderMetrics(t *testing.T) {
	t.Parallel()

	const (
		scopeID   = "cloudflare:cf-metrics-1:global"
		genID     = "gen-cf-metrics-1"
		accountID = "cf-metrics-1"
		zoneID    = "zone-metrics-1"
	)

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{
				FactID: "f-cf-zone-m", ScopeID: scopeID, GenerationID: genID,
				FactKind: cloud.CloudflareZoneFactKind, SchemaVersion: cloud.CloudflareZoneSchemaVersion,
				Payload: map[string]any{"account_id": accountID, "zone_id": zoneID, "zone_name": "example.com", "status": "active"},
			},
			{
				FactID: "f-cf-rec-m", ScopeID: scopeID, GenerationID: genID,
				FactKind: cloud.CloudflareDNSRecordFactKind, SchemaVersion: cloud.CloudflareDNSRecordSchemaVersion,
				Payload: map[string]any{
					"account_id": accountID, "zone_id": zoneID, "record_id": "rec-m1",
					"record_name": "app.example.com", "normalized_record_name": "app.example.com",
					"record_type": "CNAME", "proxied": true, "target": "alb.example.net",
				},
			},
		}},
		Store:           &stubDNSStore{},
		GraphWriter:     &stubGraphWriter{},
		ReadinessLookup: readyAllCloudResources(scopeID, genID),
		Instruments:     inst,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-cf-dns-metrics",
		Domain:       reducercontract.DomainDNSRecordMaterialization,
		ScopeID:      scopeID,
		GenerationID: genID,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	var foundCloudflare bool
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_dns_record_materialization_records_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				prov, hasProv := dp.Attributes.Value("provider")
				outcome, hasOutcome := dp.Attributes.Value("outcome")
				if hasProv && prov.AsString() == "cloudflare" && hasOutcome && outcome.AsString() == "materialized" && dp.Value == 1 {
					foundCloudflare = true
				}
			}
		}
	}
	if !foundCloudflare {
		t.Fatal("expected eshu_dp_dns_record_materialization_records_total{provider=cloudflare,outcome=materialized}=1")
	}
}
