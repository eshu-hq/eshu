// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

// zeroRefreshPDWrite builds a complete generation with two entities and one
// incident that carries an active triggering alert.
func zeroRefreshPDWrite(scopeID, generationID string, token int64, observedAt time.Time) pagerdutyentities.GenerationWrite {
	created := observedAt.Add(-10 * time.Minute)
	return pagerdutyentities.GenerationWrite{
		ScopeID: scopeID, GenerationID: generationID, Complete: true,
		FencingToken: token, HasFencingToken: true, PruneWatermark: observedAt,
		Entities: []pagerdutyentities.Entity{
			{EntityKind: "service", EntityID: "PSVC1", Provider: "pagerduty", Name: "Checkout API", ServiceID: "PSVC1", FencingToken: token, ObservedAt: observedAt},
			{EntityKind: "escalation_policy", EntityID: "PEP1", Provider: "pagerduty", Name: "Primary", EscalationPolicyID: "PEP1", FencingToken: token, ObservedAt: observedAt},
		},
		Incidents: []pagerdutyentities.Incident{{
			Provider: "pagerduty", IncidentID: "PINC1", IncidentNumber: "1001",
			Title: "Checkout 5xx", Status: "triggered", Severity: "high", Urgency: "high",
			ServiceID: "PSVC1", AlertCount: 1,
			TriggeringAlerts: []pagerdutyentities.TriggeringAlertSummary{{AlertID: "PALERT1", Status: "triggered", Severity: "critical", Summary: "5xx > 5%"}},
			CreatedAt:        &created, IncidentUpdatedAt: &observedAt,
			FencingToken: token, ObservedAt: observedAt,
		}},
	}
}

// emptyCompletePDWrite is the write the incident read-model projector builds
// for a #12436 zero-refresh generation.
func emptyCompletePDWrite(scopeID, generationID string) pagerdutyentities.GenerationWrite {
	return pagerdutyentities.GenerationWrite{ScopeID: scopeID, GenerationID: generationID, Complete: true}
}

func countPDRows(ctx context.Context, t *testing.T, db *sql.DB, scopeID string) (int, int) {
	t.Helper()
	var entities, incidents int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pagerduty_entities_current WHERE scope_id = $1`, scopeID).Scan(&entities); err != nil {
		t.Fatalf("count pagerduty_entities_current: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM incidents_current WHERE scope_id = $1`, scopeID).Scan(&incidents); err != nil {
		t.Fatalf("count incidents_current: %v", err)
	}
	return entities, incidents
}

func seedPDGenerationOne(ctx context.Context, t *testing.T, db *sql.DB, store *pagerdutyentities.Store, scopeID string) time.Time {
	t.Helper()
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	gen1 := scopeID + ":gen-1"
	seedPagerDutyScope(ctx, t, db, scopeID, gen1, gen1, t1)
	res, err := store.ReplaceScopeGeneration(ctx, zeroRefreshPDWrite(scopeID, gen1, 10, t1))
	if err != nil || res.EntitiesUpserted != 2 || res.IncidentsUpserted != 1 {
		t.Fatalf("seed gen-1 = %+v, %v", res, err)
	}
	return t1
}

// TestPagerDutyEntitiesStoreLiveZeroRefreshPrunes is L7's L1/L3/L5: an
// empty complete write on the active successor removes every entity and the
// incident with its active alert, under both fence sources; a replay prunes
// nothing more; ProbeScope flips from rows to none and reports
// the replaced generation as superseded.
func TestPagerDutyEntitiesStoreLiveZeroRefreshPrunes(t *testing.T) {
	ctx, db := openPagerDutyEntitiesProofDB(t)
	store := pagerdutyentities.NewStore(postgres.SQLDB{DB: db})

	for _, tc := range []struct {
		scopeID    string
		fence      bool
		wantSource string
	}{
		{scopeID: "pagerduty:zero:fence", fence: true, wantSource: pagerdutyentities.PruneFenceSourceCommitFence},
		{scopeID: "pagerduty:zero:watermark", fence: false, wantSource: pagerdutyentities.PruneFenceSourceWatermarkOnly},
	} {
		t1 := seedPDGenerationOne(ctx, t, db, store, tc.scopeID)
		gen1 := tc.scopeID + ":gen-1"
		if probe, err := store.ProbeScope(ctx, tc.scopeID, gen1); err != nil || !probe.HasRows || probe.Superseded || probe.ActiveGenerationID != gen1 {
			t.Fatalf("%s: ProbeScope before prune = %+v, %v; want rows, active gen-1, not superseded", tc.scopeID, probe, err)
		}
		t2 := t1.Add(5 * time.Minute)
		gen2 := tc.scopeID + ":gen-2"
		seedPagerDutyScope(ctx, t, db, tc.scopeID, gen2, gen2, t2)
		if tc.fence {
			mustExecPDSQL(ctx, t, db, "commit fence", `
INSERT INTO generation_commit_fences (generation_id, work_item_id, scope_id, claim_id, fencing_token, commit_id, committed_at)
VALUES ($1, 'wi-gen-2', $2, 'claim-1', 20, 'commit-1', $3)`, gen2, tc.scopeID, t2)
		}
		res, err := store.ReplaceScopeGeneration(ctx, emptyCompletePDWrite(tc.scopeID, gen2))
		if err != nil {
			t.Fatalf("%s: empty write error = %v", tc.scopeID, err)
		}
		if res.EntitiesPruned != 2 || res.IncidentsPruned != 1 || res.PruneStatus != pagerdutyentities.PruneStatusApplied || res.PruneFenceSource != tc.wantSource {
			t.Fatalf("%s: result = %+v, want entities=2 incidents=1 applied %s", tc.scopeID, res, tc.wantSource)
		}
		if entities, incidents := countPDRows(ctx, t, db, tc.scopeID); entities != 0 || incidents != 0 {
			t.Fatalf("%s: rows after prune = %d/%d, want 0/0", tc.scopeID, entities, incidents)
		}
		if probe, err := store.ProbeScope(ctx, tc.scopeID, gen2); err != nil || probe.HasRows || probe.Superseded {
			t.Fatalf("%s: ProbeScope after prune = %+v, %v; want no rows, not superseded", tc.scopeID, probe, err)
		}
		if probe, err := store.ProbeScope(ctx, tc.scopeID, gen1); err != nil || !probe.Superseded || probe.ActiveGenerationID != gen2 {
			t.Fatalf("%s: ProbeScope(gen-1) after gen-2 activated = %+v, %v; want superseded by gen-2", tc.scopeID, probe, err)
		}
		replay, err := store.ReplaceScopeGeneration(ctx, emptyCompletePDWrite(tc.scopeID, gen2))
		if err != nil || replay.EntitiesPruned != 0 || replay.IncidentsPruned != 0 {
			t.Fatalf("%s: replay = %+v, %v; want nothing pruned", tc.scopeID, replay, err)
		}
	}
}

// TestPagerDutyEntitiesProbeScopeEitherTable proves the probe is true when
// only incidents_current holds rows for the scope.
func TestPagerDutyEntitiesProbeScopeEitherTable(t *testing.T) {
	ctx, db := openPagerDutyEntitiesProofDB(t)
	store := pagerdutyentities.NewStore(postgres.SQLDB{DB: db})
	scopeID := "pagerduty:zero:incidents-only"
	seedPDGenerationOne(ctx, t, db, store, scopeID)
	mustExecPDSQL(ctx, t, db, "drop entities", `DELETE FROM pagerduty_entities_current WHERE scope_id = $1`, scopeID)
	if probe, err := store.ProbeScope(ctx, scopeID, scopeID+":gen-1"); err != nil || !probe.HasRows {
		t.Fatalf("ProbeScope(incidents only) = %+v, %v; want rows", probe, err)
	}
}

// TestPagerDutyEntitiesStoreLiveZeroRefreshSupersededPartialConcurrent is
// L7's L2/L4/L6: a superseded empty write keeps rows, a Complete=false empty
// write never prunes, and concurrent zero-refresh writes plus a stale replay
// converge on zero rows without deadlock.
func TestPagerDutyEntitiesStoreLiveZeroRefreshSupersededPartialConcurrent(t *testing.T) {
	ctx, db := openPagerDutyEntitiesProofDB(t)
	store := pagerdutyentities.NewStore(postgres.SQLDB{DB: db})
	db.SetMaxOpenConns(8)

	superseded := "pagerduty:zero:superseded"
	t1 := seedPDGenerationOne(ctx, t, db, store, superseded)
	seedPagerDutyScope(ctx, t, db, superseded, superseded+":gen-3", superseded+":gen-3", t1.Add(10*time.Minute))
	res, err := store.ReplaceScopeGeneration(ctx, emptyCompletePDWrite(superseded, superseded+":gen-2"))
	if err != nil || !res.Superseded {
		t.Fatalf("superseded write = %+v, %v; want Superseded", res, err)
	}
	if entities, incidents := countPDRows(ctx, t, db, superseded); entities != 2 || incidents != 1 {
		t.Fatalf("rows after superseded write = %d/%d, want 2/1", entities, incidents)
	}

	partial := "pagerduty:zero:partial"
	t1 = seedPDGenerationOne(ctx, t, db, store, partial)
	seedPagerDutyScope(ctx, t, db, partial, partial+":gen-2", partial+":gen-2", t1.Add(5*time.Minute))
	write := emptyCompletePDWrite(partial, partial+":gen-2")
	write.Complete = false
	if res, err := store.ReplaceScopeGeneration(ctx, write); err != nil || res.EntitiesPruned != 0 || res.IncidentsPruned != 0 {
		t.Fatalf("partial write = %+v, %v; want nothing pruned", res, err)
	}
	if entities, incidents := countPDRows(ctx, t, db, partial); entities != 2 || incidents != 1 {
		t.Fatalf("rows after partial write = %d/%d, want 2/1", entities, incidents)
	}

	concurrent := "pagerduty:zero:concurrent"
	t1 = seedPDGenerationOne(ctx, t, db, store, concurrent)
	gen2 := concurrent + ":gen-2"
	seedPagerDutyScope(ctx, t, db, concurrent, gen2, gen2, t1.Add(5*time.Minute))
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := emptyCompletePDWrite(concurrent, gen2)
			if i%3 == 2 {
				w = zeroRefreshPDWrite(concurrent, concurrent+":gen-1", 10, t1)
			}
			if _, err := store.ReplaceScopeGeneration(runCtx, w); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent write error = %v", err)
	}
	if entities, incidents := countPDRows(ctx, t, db, concurrent); entities != 0 || incidents != 0 {
		t.Fatalf("rows after concurrent zero-refresh = %d/%d, want 0/0", entities, incidents)
	}
}

// TestPagerDutyEntitiesProbeScopePlanLive is L7's plan proof over 200
// scopes: both EXISTS arms probe a scope_id-leading index, never a
// sequential scan, for a populated and an empty scope.
func TestPagerDutyEntitiesProbeScopePlanLive(t *testing.T) {
	ctx, db := openPagerDutyEntitiesProofDB(t)
	store := pagerdutyentities.NewStore(postgres.SQLDB{DB: db})

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for s := range 200 {
		scopeID := fmt.Sprintf("pagerduty:zero-plan:%03d", s)
		genID := fmt.Sprintf("gen-pd-zero-plan-%03d", s)
		seedPagerDutyScope(ctx, t, db, scopeID, genID, genID, now)
		write := pagerdutyentities.GenerationWrite{ScopeID: scopeID, GenerationID: genID, Complete: true, FencingToken: 10, HasFencingToken: true}
		for i := range 25 {
			write.Entities = append(write.Entities, pagerdutyentities.Entity{EntityKind: "service", EntityID: fmt.Sprintf("PSVC%03d", i), Provider: "pagerduty", Name: "svc", ServiceID: fmt.Sprintf("PSVC%03d", i), FencingToken: 10, ObservedAt: now})
			created := now.Add(-time.Duration(i) * time.Minute)
			write.Incidents = append(write.Incidents, pagerdutyentities.Incident{Provider: "pagerduty", IncidentID: fmt.Sprintf("PINC%03d", i), IncidentNumber: fmt.Sprintf("%d", i), Title: "t", Status: "resolved", ServiceID: "PSVC000", CreatedAt: &created, IncidentUpdatedAt: &created, FencingToken: 10, ObservedAt: now})
		}
		if _, err := store.ReplaceScopeGeneration(ctx, write); err != nil {
			t.Fatalf("seed %s: %v", scopeID, err)
		}
	}
	seedPagerDutyScope(ctx, t, db, "pagerduty:zero-plan:empty", "gen-pd-zero-plan-empty", "gen-pd-zero-plan-empty", now)
	mustExecPDSQL(ctx, t, db, "analyze entities", `ANALYZE pagerduty_entities_current`)
	mustExecPDSQL(ctx, t, db, "analyze incidents", `ANALYZE incidents_current`)
	mustExecPDSQL(ctx, t, db, "analyze scopes", `ANALYZE ingestion_scopes`)

	query := pagerdutyentities.ScopeProbeSQLForTest
	for _, scopeID := range []string{"pagerduty:zero-plan:150", "pagerduty:zero-plan:empty"} {
		label := "scope_probe:" + scopeID
		plan := explainPDJSON(ctx, t, db, label, query, scopeID)
		assertPDUsesIndex(t, label, plan, "pagerduty_entities_current_pkey", "pagerduty_entities_current_scope_kind_browse_idx")
		assertPDNoSeqScan(t, label, "pagerduty_entities_current", plan)
		assertPDNoSeqScan(t, label, "incidents_current", plan)
		// The ingestion_scopes arm is a primary-key equality lookup. On this
		// 201-row fixture the planner may pick a few-page Seq Scan, so its
		// node is logged, not asserted.
		walkPDPlan(plan, func(node map[string]any) {
			if node["Relation Name"] == "ingestion_scopes" {
				t.Logf("%s ingestion_scopes node=%v index=%v", label, node["Node Type"], node["Index Name"])
			}
		})
		walkPDPlan(plan, func(node map[string]any) {
			if name, _ := node["Index Name"].(string); name != "" {
				t.Logf("%s node=%v index=%s shared_hit_blocks=%v", label, node["Node Type"], name, node["Shared Hit Blocks"])
			}
		})
	}
	if probe, err := store.ProbeScope(ctx, "pagerduty:zero-plan:150", "gen-pd-zero-plan-150"); err != nil || !probe.HasRows || probe.Superseded {
		t.Fatalf("ProbeScope(populated) = %+v, %v; want rows, not superseded", probe, err)
	}
	if probe, err := store.ProbeScope(ctx, "pagerduty:zero-plan:empty", "gen-pd-zero-plan-empty"); err != nil || probe.HasRows || probe.Superseded {
		t.Fatalf("ProbeScope(empty) = %+v, %v; want no rows, not superseded", probe, err)
	}
}
