// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func TestObservabilityAssetsStoreLiveRoundTripReplayAndFencing(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})

	scopeID := "obs:grafana:prod-1"
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	seedObservabilityScope(ctx, t, db, scopeID, "gen-1", "gen-1", t1)

	write1 := observabilityassets.GenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true,
		FencingToken: 10, HasFencingToken: true, PruneWatermark: t1,
		Assets: []observabilityassets.Asset{
			{
				AssetID: "dashboard:graf-1:dash-checkout", AssetKind: "dashboard",
				Provider: "grafana", SourceClass: "observed", SourceInstanceID: "graf-1",
				ProviderObjectUID: "dash-checkout", Title: "Checkout Latency", Name: "Checkout Latency",
				FolderTitle: "Payments", ServiceName: "checkout", Namespace: "prod",
				Tags: []string{"tier-1", "payments"}, DatasourceUIDs: []string{"prom-main"},
				ReferencedMetrics: []string{"http_request_duration_seconds"},
				Labels:            map[string]string{"service": "checkout", "env": "prod"},
				MetadataSummary:   map[string]any{"panel_count": 12},
				FencingToken:      10, ObservedAt: t1,
			},
			{
				AssetID: "active_alert:graf-1:alert-1", AssetKind: "active_alert",
				Provider: "grafana", SourceClass: "observed", SourceInstanceID: "graf-1",
				ProviderObjectUID: "alert-1", Title: "High Error Rate", Name: "High Error Rate",
				ServiceName: "checkout", Namespace: "prod", State: "firing", Severity: "critical",
				Labels:       map[string]string{"severity": "critical", "service": "checkout"},
				FencingToken: 10, ObservedAt: t1,
			},
		},
	}

	res1, err := store.ReplaceScopeGeneration(ctx, write1)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration(gen-1) error = %v", err)
	}
	if res1.Upserted != 2 || res1.Pruned != 0 {
		t.Fatalf("gen-1 result = %+v, want upserted=2 pruned=0", res1)
	}

	// Replay idempotency: identical write converges with zero duplicate rows.
	replayRes, err := store.ReplaceScopeGeneration(ctx, write1)
	if err != nil {
		t.Fatalf("replay ReplaceScopeGeneration(gen-1) error = %v", err)
	}
	if replayRes.Upserted != 2 || replayRes.Pruned != 0 {
		t.Fatalf("replay result = %+v, want upserted=2 pruned=0", replayRes)
	}

	// Newer complete generation drops alert-1 -> stale row is pruned.
	seedObservabilityScope(ctx, t, db, scopeID, "gen-2", "gen-2", t2)
	write2 := observabilityassets.GenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Assets: []observabilityassets.Asset{
			{
				AssetID: "dashboard:graf-1:dash-checkout", AssetKind: "dashboard",
				Provider: "grafana", SourceClass: "observed", SourceInstanceID: "graf-1",
				ProviderObjectUID: "dash-checkout", Title: "Checkout Latency v2", Name: "Checkout Latency v2",
				ServiceName: "checkout", Namespace: "prod",
				FencingToken: 20, ObservedAt: t2,
			},
		},
	}
	res2, err := store.ReplaceScopeGeneration(ctx, write2)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration(gen-2) error = %v", err)
	}
	if res2.Upserted != 1 || res2.Pruned != 1 || res2.PruneStatus != observabilityassets.PruneStatusApplied {
		t.Fatalf("gen-2 result = %+v, want upserted=1 pruned=1 applied", res2)
	}

	// Late retry of superseded gen-1 must not resurrect alert-1 or regress title.
	staleRes, err := store.ReplaceScopeGeneration(ctx, write1)
	if err != nil {
		t.Fatalf("stale ReplaceScopeGeneration(gen-1) error = %v", err)
	}
	if !staleRes.Superseded {
		t.Fatalf("stale result = %+v, want Superseded=true", staleRes)
	}

	var count int
	var title string
	if err := db.QueryRowContext(ctx, `SELECT count(*), min(title) FROM observability_assets_current WHERE scope_id = $1`, scopeID).Scan(&count, &title); err != nil {
		t.Fatalf("query observability_assets_current: %v", err)
	}
	if count != 1 || title != "Checkout Latency v2" {
		t.Fatalf("got count=%d title=%q, want 1 / Checkout Latency v2", count, title)
	}

	t.Run("generation_aware_fencing", func(t *testing.T) { runObservabilityGenerationFenceLive(ctx, t, db) })
}

func TestObservabilityAssetsStoreLivePartialNeverPrunesAndCascadeDeletes(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})

	scopeID := "obs:mimir:prod-1"
	t1 := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	seedObservabilityScope(ctx, t, db, scopeID, "gen-1", "gen-1", t1)

	if _, err := store.ReplaceScopeGeneration(ctx, observabilityassets.GenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true,
		FencingToken: 1, HasFencingToken: true, PruneWatermark: t1,
		Assets: []observabilityassets.Asset{
			{AssetID: "rule:m1:r1", AssetKind: "alert_rule", Provider: "mimir", Title: "R1", FencingToken: 1, ObservedAt: t1},
			{AssetID: "rule:m1:r2", AssetKind: "alert_rule", Provider: "mimir", Title: "R2", FencingToken: 1, ObservedAt: t1},
		},
	}); err != nil {
		t.Fatalf("seed gen-1: %v", err)
	}

	// Partial generation with only r1 must keep r2 intact.
	seedObservabilityScope(ctx, t, db, scopeID, "gen-2", "gen-2", t2)
	res, err := store.ReplaceScopeGeneration(ctx, observabilityassets.GenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: false,
		FencingToken: 2, HasFencingToken: true, PruneWatermark: t2,
		Assets: []observabilityassets.Asset{
			{AssetID: "rule:m1:r1", AssetKind: "alert_rule", Provider: "mimir", Title: "R1 updated", FencingToken: 2, ObservedAt: t2},
		},
	})
	if err != nil {
		t.Fatalf("partial gen-2: %v", err)
	}
	if res.Pruned != 0 || res.PruneStatus != observabilityassets.PruneStatusNotComplete {
		t.Fatalf("partial result = %+v, want pruned=0 not_complete", res)
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM observability_assets_current WHERE scope_id = $1`, scopeID).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("row count after partial = %d, want 2", count)
	}

	// Scope retirement ON DELETE CASCADE removes all rows.
	mustExecObsSQL(ctx, t, db, "delete scope", `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID)
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM observability_assets_current WHERE scope_id = $1`, scopeID).Scan(&count); err != nil {
		t.Fatalf("count after cascade: %v", err)
	}
	if count != 0 {
		t.Fatalf("row count after scope delete = %d, want 0", count)
	}
}

func TestObservabilityAssetsStoreLiveIndexPlans(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := observabilityassets.NewStore(postgres.SQLDB{DB: db})

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	kinds := []string{"dashboard", "alert_rule", "active_alert", "log_stream", "traced_service", "service_graph_edge", "contact_point"}
	for s := 0; s < 4; s++ {
		scopeID := fmt.Sprintf("obs:scope:%02d", s)
		genID := fmt.Sprintf("gen:%02d", s)
		seedObservabilityScope(ctx, t, db, scopeID, genID, genID, now)
		assets := make([]observabilityassets.Asset, 0, 1000)
		for i := 0; i < 1000; i++ {
			kind := kinds[i%len(kinds)]
			state := ""
			severity := ""
			if kind == "active_alert" && i%20 == 0 {
				state = "firing"
				severity = "critical"
			}
			assets = append(assets, observabilityassets.Asset{
				AssetID:           fmt.Sprintf("%s:inst-%02d:obj-%04d", kind, s, i),
				AssetKind:         kind,
				Provider:          "grafana",
				SourceClass:       "observed",
				SourceInstanceID:  fmt.Sprintf("inst-%02d", s),
				ProviderObjectUID: fmt.Sprintf("obj-%04d", i),
				Title:             fmt.Sprintf("Asset Title %02d-%04d", s, i),
				Name:              fmt.Sprintf("asset-name-%02d-%04d", s, i),
				ServiceName:       fmt.Sprintf("svc-%04d", i%500),
				Namespace:         fmt.Sprintf("ns-%03d", i%200),
				State:             state,
				Severity:          severity,
				Tags:              []string{fmt.Sprintf("tag-%04d", i%500)},
				ReferencedMetrics: []string{fmt.Sprintf("metric_%04d", i%500)},
				Labels:            map[string]string{"service": fmt.Sprintf("svc-%04d", i%500), "tier": "prod"},
				FencingToken:      1,
				ObservedAt:        now,
			})
		}
		if _, err := store.ReplaceScopeGeneration(ctx, observabilityassets.GenerationWrite{
			ScopeID: scopeID, GenerationID: genID, Complete: true,
			FencingToken: 1, HasFencingToken: true, PruneWatermark: now,
			Assets: assets,
		}); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
	}
	mustExecObsSQL(ctx, t, db, "analyze", `ANALYZE observability_assets_current`)

	// 1. Scope + kind cursor browse
	plan := explainObsJSON(ctx, t, db, "scope_kind_browse",
		`SELECT asset_id, title FROM observability_assets_current WHERE scope_id = $1 AND asset_kind = $2 ORDER BY title, asset_id LIMIT 20`,
		"obs:scope:01", "dashboard")
	assertObsUsesIndex(t, "scope_kind_browse", plan, "observability_assets_current_scope_kind_browse_idx")
	assertObsNoSeqScan(t, "scope_kind_browse", plan)

	// 2. Fleet browse by kind/provider/instance
	plan = explainObsJSON(ctx, t, db, "fleet_browse",
		`SELECT asset_id, title FROM observability_assets_current WHERE asset_kind = $1 AND provider = $2 AND source_instance_id = $3 ORDER BY title, asset_id LIMIT 20`,
		"dashboard", "grafana", "inst-02")
	assertObsUsesIndex(t, "fleet_browse", plan, "observability_assets_current_fleet_browse_idx", "observability_assets_current_provider_instance_idx")
	assertObsNoSeqScan(t, "fleet_browse", plan)

	// 3. Service filter
	plan = explainObsJSON(ctx, t, db, "service_filter",
		`SELECT asset_id FROM observability_assets_current WHERE service_name = $1 AND asset_kind = $2 LIMIT 20`,
		"svc-0005", "traced_service")
	assertObsUsesIndex(t, "service_filter", plan, "observability_assets_current_service_name_idx")
	assertObsNoSeqScan(t, "service_filter", plan)

	// 4. Namespace filter
	plan = explainObsJSON(ctx, t, db, "namespace_filter",
		`SELECT asset_id FROM observability_assets_current WHERE namespace = $1 AND asset_kind = $2 LIMIT 20`,
		"ns-003", "log_stream")
	assertObsUsesIndex(t, "namespace_filter", plan, "observability_assets_current_namespace_idx")
	assertObsNoSeqScan(t, "namespace_filter", plan)

	// 5. Active alert state + severity filter
	plan = explainObsJSON(ctx, t, db, "state_severity_filter",
		`SELECT asset_id FROM observability_assets_current WHERE asset_kind = 'active_alert' AND state = 'firing' AND severity = 'critical' LIMIT 20`)
	assertObsUsesIndex(t, "state_severity_filter", plan, "observability_assets_current_state_severity_idx")
	assertObsNoSeqScan(t, "state_severity_filter", plan)

	// 6. Labels GIN containment filter
	plan = explainObsJSON(ctx, t, db, "labels_gin",
		`SELECT asset_id FROM observability_assets_current WHERE labels @> '{"service":"svc-0005"}'::jsonb`)
	assertObsUsesIndex(t, "labels_gin", plan, "observability_assets_current_labels_gin_idx")
	assertObsNoSeqScan(t, "labels_gin", plan)

	// 7. Referenced metrics GIN filter
	plan = explainObsJSON(ctx, t, db, "metrics_gin",
		`SELECT asset_id FROM observability_assets_current WHERE referenced_metrics @> ARRAY['metric_0010']::text[]`)
	assertObsUsesIndex(t, "metrics_gin", plan, "observability_assets_current_metrics_gin_idx")
	assertObsNoSeqScan(t, "metrics_gin", plan)
}

func openObservabilityAssetsProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DISPOSABLE"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if optIn == "" {
		optIn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget observability assets proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecObsSQL(ctx context.Context, t *testing.T, database *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedObservabilityScope(ctx context.Context, t *testing.T, database *sql.DB, scopeID, genID, activeGen string, observedAt time.Time) {
	t.Helper()
	mustExecObsSQL(ctx, t, database, "upsert scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'observability', 'grafana', $1, 'grafana', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, observedAt, activeGen)
	mustExecObsSQL(ctx, t, database, "supersede prior generations "+scopeID,
		`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`,
		scopeID, genID)
	mustExecObsSQL(ctx, t, database, "insert generation "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`,
		genID, scopeID, observedAt)
}

func explainObsJSON(ctx context.Context, t *testing.T, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, label, query string, args ...any,
) map[string]any {
	t.Helper()
	var raw json.RawMessage
	if err := q.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN failed: %v\nSQL: %s", label, err, query)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s decode EXPLAIN JSON: %v", label, err)
	}
	plan, _ := docs[0]["Plan"].(map[string]any)
	if plan == nil {
		t.Fatalf("%s EXPLAIN JSON missing Plan", label)
	}
	execMs, _ := docs[0]["Execution Time"].(float64)
	t.Logf("PG EXPLAIN [%s]: exec_ms=%.3f root_node=%v", label, execMs, plan["Node Type"])
	return plan
}

func walkObsPlan(node map[string]any, visit func(map[string]any)) {
	visit(node)
	plans, _ := node["Plans"].([]any)
	for _, p := range plans {
		if m, ok := p.(map[string]any); ok {
			walkObsPlan(m, visit)
		}
	}
}

func assertObsUsesIndex(t *testing.T, label string, plan map[string]any, candidates ...string) {
	t.Helper()
	var seen []string
	found := false
	walkObsPlan(plan, func(node map[string]any) {
		if idx, _ := node["Index Name"].(string); idx != "" {
			seen = append(seen, idx)
			if slices.Contains(candidates, idx) {
				found = true
			}
		}
	})
	if !found {
		raw, _ := json.Marshal(plan)
		t.Errorf("%s used none of %v; seen=%v\nplan=%s", label, candidates, seen, raw)
	}
}

func assertObsNoSeqScan(t *testing.T, label string, plan map[string]any) {
	t.Helper()
	walkObsPlan(plan, func(node map[string]any) {
		if node["Node Type"] == "Seq Scan" && node["Relation Name"] == "observability_assets_current" {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s Seq Scans observability_assets_current: %s", label, raw)
		}
	})
}
