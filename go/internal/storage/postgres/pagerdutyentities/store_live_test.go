// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities_test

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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func TestPagerDutyEntitiesStoreLiveRoundTripReplayAndPrune(t *testing.T) {
	ctx, db := openPagerDutyEntitiesProofDB(t)
	store := pagerdutyentities.NewStore(postgres.SQLDB{DB: db})

	scopeID := "pagerduty:acct:prod-1"
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	seedPagerDutyScope(ctx, t, db, scopeID, "gen-1", "gen-1", t1)

	created := t1.Add(-10 * time.Minute)
	write1 := pagerdutyentities.GenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true,
		FencingToken: 10, HasFencingToken: true, PruneWatermark: t1,
		Entities: []pagerdutyentities.Entity{
			{
				EntityKind: "service", EntityID: "PSVC1", Provider: "pagerduty",
				Name: "Checkout API", ServiceID: "PSVC1", ServiceName: "Checkout API",
				EscalationPolicyID: "PEP1", EscalationPolicyName: "Payments Primary",
				TeamIDs: []string{"PTEAM1"}, TeamNames: []string{"Payments"},
				FencingToken: 10, ObservedAt: t1,
			},
			{
				EntityKind: "integration", EntityID: "PINT1", Provider: "pagerduty",
				Name: "Grafana Alerts", ServiceID: "PSVC1", ServiceName: "Checkout API",
				VendorID: "PVEND1", VendorName: "Grafana",
				FencingToken: 10, ObservedAt: t1,
			},
			{
				EntityKind: "escalation_policy", EntityID: "PEP1", Provider: "pagerduty",
				Name: "Payments Primary", EscalationPolicyID: "PEP1", EscalationPolicyName: "Payments Primary",
				TeamIDs: []string{"PTEAM1"}, TeamNames: []string{"Payments"},
				FencingToken: 10, ObservedAt: t1,
			},
		},
		Incidents: []pagerdutyentities.Incident{
			{
				Provider: "pagerduty", IncidentID: "PINC1", IncidentNumber: "1001",
				Title: "Checkout 5xx spike", Status: "triggered", Severity: "high", Urgency: "high",
				ServiceID: "PSVC1", ServiceName: "Checkout API",
				EscalationPolicyID: "PEP1", EscalationPolicyName: "Payments Primary",
				TeamIDs: []string{"PTEAM1"}, TeamNames: []string{"Payments"},
				AlertCount: 1, TriggeredByRule: "CheckoutHigh5xx",
				TriggeringAlerts: []pagerdutyentities.TriggeringAlertSummary{
					{AlertID: "PALERT1", Status: "triggered", Severity: "critical", Summary: "5xx > 5%", RuleName: "CheckoutHigh5xx"},
				},
				CreatedAt: &created, IncidentUpdatedAt: &t1,
				FencingToken: 10, ObservedAt: t1,
			},
			{
				Provider: "pagerduty", IncidentID: "PINC2", IncidentNumber: "1002",
				Title: "Stale incident", Status: "resolved", Severity: "low",
				ServiceID: "PSVC1", ServiceName: "Checkout API",
				CreatedAt: &created, IncidentUpdatedAt: &t1,
				FencingToken: 10, ObservedAt: t1,
			},
		},
	}

	res1, err := store.ReplaceScopeGeneration(ctx, write1)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration(gen-1) error = %v", err)
	}
	if res1.EntitiesUpserted != 3 || res1.IncidentsUpserted != 2 || res1.EntitiesPruned != 0 || res1.IncidentsPruned != 0 {
		t.Fatalf("gen-1 result = %+v", res1)
	}

	// Replay idempotency.
	replayRes, err := store.ReplaceScopeGeneration(ctx, write1)
	if err != nil {
		t.Fatalf("replay error = %v", err)
	}
	if replayRes.EntitiesUpserted != 3 || replayRes.IncidentsUpserted != 2 {
		t.Fatalf("replay result = %+v", replayRes)
	}

	// Complete gen-2 drops PINT1 and PINC2 -> pruned cleanly.
	seedPagerDutyScope(ctx, t, db, scopeID, "gen-2", "gen-2", t2)
	write2 := pagerdutyentities.GenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Entities: []pagerdutyentities.Entity{
			{EntityKind: "service", EntityID: "PSVC1", Provider: "pagerduty", Name: "Checkout API v2", ServiceID: "PSVC1", FencingToken: 20, ObservedAt: t2},
			{EntityKind: "escalation_policy", EntityID: "PEP1", Provider: "pagerduty", Name: "Payments Primary", EscalationPolicyID: "PEP1", FencingToken: 20, ObservedAt: t2},
		},
		Incidents: []pagerdutyentities.Incident{
			{
				Provider: "pagerduty", IncidentID: "PINC1", IncidentNumber: "1001",
				Title: "Checkout 5xx spike", Status: "acknowledged", Severity: "high",
				ServiceID: "PSVC1", ServiceName: "Checkout API v2",
				CreatedAt: &created, IncidentUpdatedAt: &t2,
				FencingToken: 20, ObservedAt: t2,
			},
		},
	}
	res2, err := store.ReplaceScopeGeneration(ctx, write2)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration(gen-2) error = %v", err)
	}
	if res2.EntitiesPruned != 1 || res2.IncidentsPruned != 1 || res2.PruneStatus != pagerdutyentities.PruneStatusApplied {
		t.Fatalf("gen-2 result = %+v, want entitiesPruned=1 incidentsPruned=1 applied", res2)
	}

	// Late retry of superseded gen-1 skips cleanly.
	staleRes, err := store.ReplaceScopeGeneration(ctx, write1)
	if err != nil {
		t.Fatalf("stale write error = %v", err)
	}
	if !staleRes.Superseded {
		t.Fatalf("stale result = %+v, want Superseded=true", staleRes)
	}

	t.Run("generation_aware_fencing", func(t *testing.T) { runPagerDutyGenerationFenceLive(ctx, t, db) })

	// Scope retirement cascades both tables.
	mustExecPDSQL(ctx, t, db, "delete scope", `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID)
	var entCount, incCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pagerduty_entities_current WHERE scope_id = $1`, scopeID).Scan(&entCount); err != nil {
		t.Fatalf("count entities: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM incidents_current WHERE scope_id = $1`, scopeID).Scan(&incCount); err != nil {
		t.Fatalf("count incidents: %v", err)
	}
	if entCount != 0 || incCount != 0 {
		t.Fatalf("after cascade entCount=%d incCount=%d, want 0/0", entCount, incCount)
	}
}

func TestPagerDutyEntitiesStoreLiveIndexPlans(t *testing.T) {
	ctx, db := openPagerDutyEntitiesProofDB(t)
	store := pagerdutyentities.NewStore(postgres.SQLDB{DB: db})

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	kinds := []string{"service", "business_service", "integration", "escalation_policy", "schedule", "team", "service_dependency"}
	statuses := []string{"triggered", "acknowledged", "resolved"}
	severities := []string{"critical", "high", "low"}

	for s := 0; s < 4; s++ {
		scopeID := fmt.Sprintf("pagerduty:scope:%02d", s)
		genID := fmt.Sprintf("gen:%02d", s)
		seedPagerDutyScope(ctx, t, db, scopeID, genID, genID, now)

		entities := make([]pagerdutyentities.Entity, 0, 1000)
		incidents := make([]pagerdutyentities.Incident, 0, 1000)
		for i := 0; i < 1000; i++ {
			kind := kinds[i%len(kinds)]
			entities = append(entities, pagerdutyentities.Entity{
				EntityKind:         kind,
				EntityID:           fmt.Sprintf("P%02d%04d", s, i),
				Provider:           "pagerduty",
				Name:               fmt.Sprintf("Entity %02d-%04d", s, i),
				ServiceID:          fmt.Sprintf("PSVC-%04d", i%500),
				EscalationPolicyID: fmt.Sprintf("PEP-%04d", i%500),
				TeamIDs:            []string{fmt.Sprintf("PTEAM-%04d", i%500)},
				FencingToken:       1,
				ObservedAt:         now,
			})
			created := now.Add(-time.Duration(i) * time.Minute)
			updated := created.Add(30 * time.Second)
			incidents = append(incidents, pagerdutyentities.Incident{
				Provider:          "pagerduty",
				IncidentID:        fmt.Sprintf("PINC-%02d-%04d", s, i),
				IncidentNumber:    fmt.Sprintf("%d", i+1),
				Title:             fmt.Sprintf("Incident %02d-%04d", s, i),
				Status:            statuses[i%len(statuses)],
				Severity:          severities[i%len(severities)],
				ServiceID:         fmt.Sprintf("PSVC-%04d", i%500),
				ServiceName:       fmt.Sprintf("service-%04d", i%500),
				TeamIDs:           []string{fmt.Sprintf("PTEAM-%04d", i%500)},
				CreatedAt:         &created,
				IncidentUpdatedAt: &updated,
				FencingToken:      1,
				ObservedAt:        now,
			})
		}
		if _, err := store.ReplaceScopeGeneration(ctx, pagerdutyentities.GenerationWrite{
			ScopeID: scopeID, GenerationID: genID, Complete: true,
			FencingToken: 1, HasFencingToken: true, PruneWatermark: now,
			Entities: entities, Incidents: incidents,
		}); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
	}
	mustExecPDSQL(ctx, t, db, "analyze entities", `ANALYZE pagerduty_entities_current`)
	mustExecPDSQL(ctx, t, db, "analyze incidents", `ANALYZE incidents_current`)

	// pagerduty_entities_current index plans
	plan := explainPDJSON(ctx, t, db, "pd_scope_kind_browse",
		`SELECT entity_id, name FROM pagerduty_entities_current WHERE scope_id = $1 AND entity_kind = $2 ORDER BY name, entity_id LIMIT 20`,
		"pagerduty:scope:01", "service")
	assertPDUsesIndex(t, "pd_scope_kind_browse", plan, "pagerduty_entities_current_scope_kind_browse_idx")
	assertPDNoSeqScan(t, "pd_scope_kind_browse", "pagerduty_entities_current", plan)

	plan = explainPDJSON(ctx, t, db, "pd_service_filter",
		`SELECT entity_id FROM pagerduty_entities_current WHERE service_id = $1 AND entity_kind = $2`,
		"PSVC-0005", "integration")
	assertPDUsesIndex(t, "pd_service_filter", plan, "pagerduty_entities_current_service_idx")
	assertPDNoSeqScan(t, "pd_service_filter", "pagerduty_entities_current", plan)

	plan = explainPDJSON(ctx, t, db, "pd_escalation_policy_filter",
		`SELECT entity_id FROM pagerduty_entities_current WHERE escalation_policy_id = $1`,
		"PEP-0005")
	assertPDUsesIndex(t, "pd_escalation_policy_filter", plan, "pagerduty_entities_current_escalation_policy_idx")
	assertPDNoSeqScan(t, "pd_escalation_policy_filter", "pagerduty_entities_current", plan)

	plan = explainPDJSON(ctx, t, db, "pd_team_ids_gin",
		`SELECT entity_id FROM pagerduty_entities_current WHERE team_ids @> ARRAY['PTEAM-0005']::text[]`)
	assertPDUsesIndex(t, "pd_team_ids_gin", plan, "pagerduty_entities_current_team_ids_gin_idx")
	assertPDNoSeqScan(t, "pd_team_ids_gin", "pagerduty_entities_current", plan)

	// incidents_current index plans
	plan = explainPDJSON(ctx, t, db, "inc_scope_browse",
		`SELECT incident_id, title FROM incidents_current WHERE scope_id = $1 ORDER BY created_at DESC NULLS LAST, incident_id, provider LIMIT 20`,
		"pagerduty:scope:01")
	assertPDUsesIndex(t, "inc_scope_browse", plan, "incidents_current_scope_browse_idx")
	assertPDNoSeqScan(t, "inc_scope_browse", "incidents_current", plan)

	plan = explainPDJSON(ctx, t, db, "inc_fleet_status_browse",
		`SELECT incident_id FROM incidents_current WHERE provider = 'pagerduty' AND status = 'triggered' AND severity = 'critical' ORDER BY created_at DESC NULLS LAST, incident_id LIMIT 20`)
	assertPDUsesIndex(t, "inc_fleet_status_browse", plan, "incidents_current_fleet_status_browse_idx")
	assertPDNoSeqScan(t, "inc_fleet_status_browse", "incidents_current", plan)

	plan = explainPDJSON(ctx, t, db, "inc_service_id",
		`SELECT incident_id FROM incidents_current WHERE service_id = $1 AND status = 'triggered' ORDER BY created_at DESC NULLS LAST, incident_id LIMIT 20`,
		"PSVC-0006")
	assertPDUsesIndex(t, "inc_service_id", plan, "incidents_current_service_id_idx")
	assertPDNoSeqScan(t, "inc_service_id", "incidents_current", plan)

	plan = explainPDJSON(ctx, t, db, "inc_service_name",
		`SELECT incident_id FROM incidents_current WHERE service_name = $1 AND status = 'triggered' ORDER BY created_at DESC NULLS LAST, incident_id LIMIT 20`,
		"service-0006")
	assertPDUsesIndex(t, "inc_service_name", plan, "incidents_current_service_name_idx")
	assertPDNoSeqScan(t, "inc_service_name", "incidents_current", plan)

	plan = explainPDJSON(ctx, t, db, "inc_updated_at",
		`SELECT incident_id FROM incidents_current WHERE scope_id = $1 AND incident_updated_at IS NOT NULL ORDER BY incident_updated_at DESC NULLS LAST, incident_id LIMIT 20`,
		"pagerduty:scope:01")
	assertPDUsesIndex(t, "inc_updated_at", plan, "incidents_current_updated_at_idx")
	assertPDNoSeqScan(t, "inc_updated_at", "incidents_current", plan)
}

func openPagerDutyEntitiesProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_PAGERDUTY_ENTITIES_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_PAGERDUTY_ENTITIES_STORE_PROOF_DISPOSABLE"))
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
			t.Fatalf("retarget pagerduty entities proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecPDSQL(ctx context.Context, t *testing.T, database *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedPagerDutyScope(ctx context.Context, t *testing.T, database *sql.DB, scopeID, genID, activeGen string, observedAt time.Time) {
	t.Helper()
	mustExecPDSQL(ctx, t, database, "upsert scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'incident_provider', 'pagerduty', $1, 'pagerduty', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, observedAt, activeGen)
	mustExecPDSQL(ctx, t, database, "supersede prior generations "+scopeID,
		`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`,
		scopeID, genID)
	mustExecPDSQL(ctx, t, database, "insert generation "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`,
		genID, scopeID, observedAt)
}

func explainPDJSON(ctx context.Context, t *testing.T, q interface {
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

func walkPDPlan(node map[string]any, visit func(map[string]any)) {
	visit(node)
	plans, _ := node["Plans"].([]any)
	for _, p := range plans {
		if m, ok := p.(map[string]any); ok {
			walkPDPlan(m, visit)
		}
	}
}

func assertPDUsesIndex(t *testing.T, label string, plan map[string]any, candidates ...string) {
	t.Helper()
	var seen []string
	found := false
	walkPDPlan(plan, func(node map[string]any) {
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

func assertPDNoSeqScan(t *testing.T, label, table string, plan map[string]any) {
	t.Helper()
	walkPDPlan(plan, func(node map[string]any) {
		if node["Node Type"] == "Seq Scan" && node["Relation Name"] == table {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s Seq Scans %s: %s", label, table, raw)
		}
	})
}
