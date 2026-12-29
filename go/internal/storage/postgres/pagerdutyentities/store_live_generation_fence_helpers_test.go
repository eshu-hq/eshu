// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

// Cross-generation fencing live proof (#13556 Finding F1) for BOTH
// pagerduty_entities_current and incidents_current, including both tombstone
// statements (deleteEntityTombstonesSQL and deleteIncidentTombstonesSQL)
// executed live. Invoked only from the already-enrolled
// TestPagerDutyEntitiesStoreLiveRoundTripReplayAndPrune so scheduled CI runs
// it. Active generation stays unset, so the SQL fences are what is exercised.

func gfPDEntity(id string, token int64, observed time.Time, name string) pagerdutyentities.Entity {
	return pagerdutyentities.Entity{
		EntityKind: "service", EntityID: id, Provider: "pagerduty",
		Name: name, ServiceID: id, ServiceName: name,
		FencingToken: token, ObservedAt: observed,
	}
}

func gfPDIncident(id string, token int64, observed time.Time, title string) pagerdutyentities.Incident {
	return pagerdutyentities.Incident{
		Provider: "pagerduty", IncidentID: id, Title: title,
		Status: "triggered", Severity: "high", ServiceID: "PSVC1",
		FencingToken: token, ObservedAt: observed,
	}
}

func gfPDWrite(scope, gen string, token int64, watermark time.Time, complete bool) pagerdutyentities.GenerationWrite {
	return pagerdutyentities.GenerationWrite{
		ScopeID: scope, GenerationID: gen, Complete: complete,
		FencingToken: token, HasFencingToken: true, PruneWatermark: watermark,
	}
}

func gfPDMustReplace(ctx context.Context, t *testing.T, store *pagerdutyentities.Store, write pagerdutyentities.GenerationWrite) pagerdutyentities.WriteResult {
	t.Helper()
	res, err := store.ReplaceScopeGeneration(ctx, write)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration(%s): %v", write.GenerationID, err)
	}
	return res
}

func gfPDReadEntity(ctx context.Context, t *testing.T, db *sql.DB, scope, id string) (gen string, token int64, name string, ok bool) {
	t.Helper()
	err := db.QueryRowContext(ctx,
		`SELECT generation_id, fencing_token, name FROM pagerduty_entities_current WHERE scope_id = $1 AND entity_kind = 'service' AND entity_id = $2`,
		scope, id).Scan(&gen, &token, &name)
	if err == sql.ErrNoRows {
		return "", 0, "", false
	}
	if err != nil {
		t.Fatalf("read entity %s: %v", id, err)
	}
	return gen, token, name, true
}

func gfPDReadIncident(ctx context.Context, t *testing.T, db *sql.DB, scope, id string) (gen string, token int64, title string, ok bool) {
	t.Helper()
	err := db.QueryRowContext(ctx,
		`SELECT generation_id, fencing_token, title FROM incidents_current WHERE scope_id = $1 AND provider = 'pagerduty' AND incident_id = $2`,
		scope, id).Scan(&gen, &token, &title)
	if err == sql.ErrNoRows {
		return "", 0, "", false
	}
	if err != nil {
		t.Fatalf("read incident %s: %v", id, err)
	}
	return gen, token, title, true
}

func runPagerDutyGenerationFenceLive(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	store := pagerdutyentities.NewStore(postgres.SQLDB{DB: db})
	const scope = "pagerduty:acct:gf-1"
	t1 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)
	seedPagerDutyScope(ctx, t, db, scope, "gf-gen-1", "", t1)
	seedPagerDutyScope(ctx, t, db, scope, "gf-gen-2", "", t2)

	w := gfPDWrite(scope, "gf-gen-1", 2, t1, false)
	w.Entities = []pagerdutyentities.Entity{
		gfPDEntity("EKEEP", 2, t1, "ekeep-gen1"), gfPDEntity("EDROP", 2, t1, "edrop-gen1"),
		gfPDEntity("ETOMBOLD", 2, t1, "etomb-old"),
	}
	w.Incidents = []pagerdutyentities.Incident{
		gfPDIncident("IKEEP", 2, t1, "ikeep-gen1"), gfPDIncident("IDROP", 2, t1, "idrop-gen1"),
		gfPDIncident("ITOMBOLD", 2, t1, "itomb-old"),
	}
	if res := gfPDMustReplace(ctx, t, store, w); res.EntitiesUpserted != 3 || res.IncidentsUpserted != 3 {
		t.Fatalf("gf gen-1 seed = %+v, want 3+3 upserted", res)
	}
	w = gfPDWrite(scope, "gf-gen-2", 1, t2, false)
	w.Entities = []pagerdutyentities.Entity{gfPDEntity("ETOMBNEW", 1, t2, "etomb-new")}
	w.Incidents = []pagerdutyentities.Incident{gfPDIncident("ITOMBNEW", 1, t2, "itomb-new")}
	gfPDMustReplace(ctx, t, store, w)

	// gen-2/token1/t2 complete write overwrites keep rows on both tables
	// and prunes the absent gen-1 rows (drop + tomb-old) on both tables.
	w = gfPDWrite(scope, "gf-gen-2", 1, t2, true)
	w.Entities = []pagerdutyentities.Entity{
		gfPDEntity("EKEEP", 1, t2, "ekeep-gen2"), gfPDEntity("ETOMBNEW", 1, t2, "etomb-new"),
	}
	w.Incidents = []pagerdutyentities.Incident{
		gfPDIncident("IKEEP", 1, t2, "ikeep-gen2"), gfPDIncident("ITOMBNEW", 1, t2, "itomb-new"),
	}
	res := gfPDMustReplace(ctx, t, store, w)
	if res.Superseded || res.EntitiesUpserted != 2 || res.IncidentsUpserted != 2 ||
		res.EntitiesPruned != 2 || res.IncidentsPruned != 2 || res.PruneStatus != pagerdutyentities.PruneStatusApplied {
		t.Fatalf("gf gen-2 complete = %+v, want 2+2 upserted, 2+2 pruned, applied", res)
	}
	if gen, tok, name, ok := gfPDReadEntity(ctx, t, db, scope, "EKEEP"); !ok || gen != "gf-gen-2" || tok != 1 || name != "ekeep-gen2" {
		t.Fatalf("gf EKEEP after gen-2 = gen=%q tok=%d name=%q ok=%v", gen, tok, name, ok)
	}
	if gen, tok, title, ok := gfPDReadIncident(ctx, t, db, scope, "IKEEP"); !ok || gen != "gf-gen-2" || tok != 1 || title != "ikeep-gen2" {
		t.Fatalf("gf IKEEP after gen-2 = gen=%q tok=%d title=%q ok=%v", gen, tok, title, ok)
	}
	if _, _, _, ok := gfPDReadEntity(ctx, t, db, scope, "EDROP"); ok {
		t.Fatalf("gf EDROP survived gen-2 prune")
	}
	if _, _, _, ok := gfPDReadIncident(ctx, t, db, scope, "IDROP"); ok {
		t.Fatalf("gf IDROP survived gen-2 prune")
	}

	// Late gen-1/token3/t1 complete retry can neither overwrite nor prune
	// gen-2 rows on either table.
	w = gfPDWrite(scope, "gf-gen-1", 3, t1, true)
	w.Entities = []pagerdutyentities.Entity{gfPDEntity("EKEEP", 3, t1, "ekeep-stale")}
	w.Incidents = []pagerdutyentities.Incident{gfPDIncident("IKEEP", 3, t1, "ikeep-stale")}
	res = gfPDMustReplace(ctx, t, store, w)
	if res.Superseded || res.EntitiesUpserted != 0 || res.IncidentsUpserted != 0 ||
		res.EntitiesStaleSkipped != 1 || res.IncidentsStaleSkipped != 1 ||
		res.EntitiesPruned != 0 || res.IncidentsPruned != 0 {
		t.Fatalf("gf late gen-1 retry = %+v, want stale 1+1 pruned 0+0 not superseded", res)
	}
	if gen, tok, name, ok := gfPDReadEntity(ctx, t, db, scope, "EKEEP"); !ok || gen != "gf-gen-2" || tok != 1 || name != "ekeep-gen2" {
		t.Fatalf("gf EKEEP after late retry = gen=%q tok=%d name=%q ok=%v", gen, tok, name, ok)
	}
	if gen, tok, title, ok := gfPDReadIncident(ctx, t, db, scope, "IKEEP"); !ok || gen != "gf-gen-2" || tok != 1 || title != "ikeep-gen2" {
		t.Fatalf("gf IKEEP after late retry = gen=%q tok=%d title=%q ok=%v", gen, tok, title, ok)
	}
	if _, _, _, ok := gfPDReadEntity(ctx, t, db, scope, "ETOMBNEW"); !ok {
		t.Fatalf("gf late retry pruned ETOMBNEW")
	}
	if _, _, _, ok := gfPDReadIncident(ctx, t, db, scope, "ITOMBNEW"); !ok {
		t.Fatalf("gf late retry pruned ITOMBNEW")
	}

	// Both tombstone statements live: gen-2/token1/t2 deletes re-seeded
	// gen-1 victims; stale gen-1/token3/t1 spares the gen-2 rows.
	w = gfPDWrite(scope, "gf-gen-1", 2, t1, false)
	w.Entities = []pagerdutyentities.Entity{gfPDEntity("ETOMBOLD", 2, t1, "etomb-old")}
	w.Incidents = []pagerdutyentities.Incident{gfPDIncident("ITOMBOLD", 2, t1, "itomb-old")}
	gfPDMustReplace(ctx, t, store, w)
	w = gfPDWrite(scope, "gf-gen-2", 1, t2, false)
	w.EntityDeletions = []pagerdutyentities.EntityDeletion{
		{EntityKind: "service", EntityID: "ETOMBOLD", FencingToken: 1, ObservedAt: t2},
	}
	w.IncidentDeletions = []pagerdutyentities.IncidentDeletion{
		{Provider: "pagerduty", IncidentID: "ITOMBOLD", FencingToken: 1, ObservedAt: t2},
	}
	if res := gfPDMustReplace(ctx, t, store, w); res.EntitiesDeleted != 1 || res.IncidentsDeleted != 1 {
		t.Fatalf("gf gen-2 tombstones = %+v, want 1+1 deleted", res)
	}
	w = gfPDWrite(scope, "gf-gen-1", 3, t1, false)
	w.EntityDeletions = []pagerdutyentities.EntityDeletion{
		{EntityKind: "service", EntityID: "ETOMBNEW", FencingToken: 3, ObservedAt: t1},
	}
	w.IncidentDeletions = []pagerdutyentities.IncidentDeletion{
		{Provider: "pagerduty", IncidentID: "ITOMBNEW", FencingToken: 3, ObservedAt: t1},
	}
	if res := gfPDMustReplace(ctx, t, store, w); res.Superseded || res.EntitiesDeleted != 0 || res.IncidentsDeleted != 0 {
		t.Fatalf("gf stale gen-1 tombstones = %+v, want 0+0 deleted not superseded", res)
	}
	if _, _, _, ok := gfPDReadEntity(ctx, t, db, scope, "ETOMBOLD"); ok {
		t.Fatalf("gf ETOMBOLD survived gen-2 tombstone")
	}
	if _, _, _, ok := gfPDReadIncident(ctx, t, db, scope, "ITOMBOLD"); ok {
		t.Fatalf("gf ITOMBOLD survived gen-2 tombstone")
	}
	if _, _, _, ok := gfPDReadEntity(ctx, t, db, scope, "ETOMBNEW"); !ok {
		t.Fatalf("gf ETOMBNEW deleted by stale tombstone")
	}
	if _, _, _, ok := gfPDReadIncident(ctx, t, db, scope, "ITOMBNEW"); !ok {
		t.Fatalf("gf ITOMBNEW deleted by stale tombstone")
	}

	// Same-generation skew on both tables: gen-2/token2 at t2-1s wins.
	w = gfPDWrite(scope, "gf-gen-2", 2, t2, false)
	w.Entities = []pagerdutyentities.Entity{gfPDEntity("EKEEP", 2, t2.Add(-time.Second), "ekeep-skew")}
	w.Incidents = []pagerdutyentities.Incident{gfPDIncident("IKEEP", 2, t2.Add(-time.Second), "ikeep-skew")}
	if res := gfPDMustReplace(ctx, t, store, w); res.EntitiesUpserted != 1 || res.IncidentsUpserted != 1 {
		t.Fatalf("gf same-gen skew = %+v, want 1+1 upserted", res)
	}
	if gen, tok, name, ok := gfPDReadEntity(ctx, t, db, scope, "EKEEP"); !ok || gen != "gf-gen-2" || tok != 2 || name != "ekeep-skew" {
		t.Fatalf("gf EKEEP after skew = gen=%q tok=%d name=%q ok=%v", gen, tok, name, ok)
	}
	if gen, tok, title, ok := gfPDReadIncident(ctx, t, db, scope, "IKEEP"); !ok || gen != "gf-gen-2" || tok != 2 || title != "ikeep-skew" {
		t.Fatalf("gf IKEEP after skew = gen=%q tok=%d title=%q ok=%v", gen, tok, title, ok)
	}
}
