// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	queryobs "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/reducer/obscoverage"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/obscoverage/assets"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

type captureAssetWriter struct {
	assets []pgobs.Asset
}

func (w *captureAssetWriter) ReplaceScopeGeneration(_ context.Context, write pgobs.GenerationWrite) (pgobs.WriteResult, error) {
	w.assets = append(w.assets, write.Assets...)
	return pgobs.WriteResult{Upserted: int64(len(write.Assets))}, nil
}

func (*captureAssetWriter) ProbeScope(_ context.Context, _, _ string) (pgobs.ScopeProbe, error) {
	return pgobs.ScopeProbe{}, nil
}

// TestTopologyAndAssetProjectorIdentityParity feeds identical observed ruler
// rules (with "/" and "%" in file/namespace anchors and no provider_object_uid),
// declared alert rules (with no alert_rule_uid), and declared dashboards
// through BOTH obscoverage.ExtractObservabilityTopologyRows and
// obsassets.Projector, proving FormatAssetID(kind, node.source_instance_id,
// node.provider_uid) equals asset.AssetID verbatim and that token-bearing
// annotations are sanitized before reaching Postgres metadata_summary (#12237).
func TestTopologyAndAssetProjectorIdentityParity(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	envelopes := []facts.Envelope{
		{
			FactID:        "fact-ruler-slash",
			ScopeID:       "mimir:qa",
			GenerationID:  "gen-1",
			FactKind:      facts.ObservabilityObservedRuleFactKind,
			SchemaVersion: "1.0.0",
			ObservedAt:    now,
			Payload: map[string]any{
				"source_instance_id": "mimir-main",
				"provider":           "mimir",
				"namespace":          "tenant-a/prod",
				"file":               "rules/cpu%50.yaml",
				"group_name":         "node",
				"rule_name":          "HighCPU",
				"rule_type":          "alerting",
				"state":              "firing",
				"annotations": map[string]any{
					"runbook_url":    "https://alice:s3cr3t@runbooks.example.com/cpu?token=tok_leak#sec",
					"webhook_secret": "whsec_leak",
					"summary":        "CPU above 90%",
				},
			},
		},
		{
			FactID:        "fact-decl-rule",
			ScopeID:       "git:repo-checkout",
			GenerationID:  "gen-1",
			FactKind:      facts.ObservabilityDeclaredAlertRuleFactKind,
			SchemaVersion: "1.0.0",
			ObservedAt:    now,
			Payload: map[string]any{
				"source_instance_id": "repo-checkout:alerts/checkout.yaml",
				"provider":           "prometheus",
				"rule_group":         "checkout/slo",
				"rule_name":          "Checkout5xx",
			},
		},
		{
			FactID:        "fact-decl-dash",
			ScopeID:       "git:repo-checkout",
			GenerationID:  "gen-1",
			FactKind:      facts.ObservabilityDeclaredDashboardFactKind,
			SchemaVersion: "1.0.0",
			ObservedAt:    now,
			Payload: map[string]any{
				"source_instance_id": "repo-checkout:dashboards/checkout.json",
				"provider":           "grafana",
				"dashboard_uid":      "dash-checkout-01",
				"resource_name":      "Checkout Overview",
			},
		},
		{
			FactID:        "fact-decl-rule-resname",
			ScopeID:       "git:repo-checkout",
			GenerationID:  "gen-1",
			FactKind:      facts.ObservabilityDeclaredAlertRuleFactKind,
			SchemaVersion: "1.0.0",
			ObservedAt:    now,
			Payload: map[string]any{
				"source_instance_id": "repo-checkout:alerts/resname.yaml",
				"provider":           "prometheus",
				"rule_group":         "checkout",
				"resource_name":      "CheckoutResNameOnly",
			},
		},
		{
			FactID:        "fact-tempo-service",
			ScopeID:       "tempo:qa",
			GenerationID:  "gen-1",
			FactKind:      facts.ObservabilityObservedTraceSignalFactKind,
			SchemaVersion: "1.0.0",
			ObservedAt:    now,
			Payload: map[string]any{
				"source_instance_id":  "tempo-1",
				"provider":            "tempo",
				"provider_object_uid": "tag:service.name",
				"service_name":        "checkout",
				"k8s_namespace_name":  "payments",
				"tag_name":            "service.name",
			},
		},
	}

	nodes, _, _, quarantined, err := obscoverage.ExtractObservabilityTopologyRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("unexpected quarantined topology facts: %+v", quarantined)
	}
	writer := &captureAssetWriter{}
	proj := obsassets.NewProjector(writer, nil)
	if _, err := proj.Project(context.Background(), obsassets.Request{
		ScopeID:      "mimir:qa",
		GenerationID: "gen-1",
		Envelopes:    envelopes,
	}); err != nil {
		t.Fatalf("Projector.Project: %v", err)
	}

	assetIDsByFact := map[string]string{}
	for _, a := range writer.assets {
		assetIDsByFact[a.AssetKind+"|"+a.SourceInstanceID+"|"+a.ProviderObjectUID] = a.AssetID
		encoded, merr := json.Marshal(a.MetadataSummary)
		if merr != nil {
			t.Fatalf("marshal metadata_summary: %v", merr)
		}
		text := string(encoded)
		for _, forbidden := range []string{"alice:s3cr3t", "tok_leak", "whsec_leak", "#sec"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("secret canary %q leaked into projected asset %s: %s", forbidden, a.AssetID, text)
			}
		}
		if a.AssetKind == "alert_rule" && a.SourceInstanceID == "mimir-main" {
			if !strings.Contains(text, "https://runbooks.example.com/cpu") {
				t.Fatalf("sanitized runbook_url missing from projected rule metadata_summary: %s", text)
			}
		}
	}

	matched := 0
	for _, node := range nodes {
		label, _ := node["label"].(string)
		sourceInstance, _ := node["source_instance_id"].(string)
		providerUID, _ := node["provider_uid"].(string)
		var kind string
		switch label {
		case "AlertRule":
			kind = queryobs.AssetKindAlertRule
		case "GrafanaDashboard":
			kind = queryobs.AssetKindDashboard
		case "TempoService":
			kind = queryobs.AssetKindTracedService
		default:
			continue
		}
		binderAssetID := queryobs.FormatAssetID(kind, sourceInstance, providerUID)
		wantAssetID, ok := assetIDsByFact[kind+"|"+sourceInstance+"|"+providerUID]
		if !ok {
			t.Fatalf("topology node (%s, source=%q, uid=%q) has no matching Postgres asset; available=%v", label, sourceInstance, providerUID, assetIDsByFact)
		}
		if binderAssetID != wantAssetID {
			t.Fatalf("binder FormatAssetID = %q, Postgres AssetID = %q", binderAssetID, wantAssetID)
		}
		matched++
	}
	if matched != 5 {
		t.Fatalf("matched %d topology nodes against Postgres assets, want 5", matched)
	}
}
