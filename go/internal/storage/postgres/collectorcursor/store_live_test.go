// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collectorcursor_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason disposable PostgreSQL 18 proof for collector_scope_cursors (migration 556): CHECK constraint bounds (including 4096B compact Go JSON passing 4224B PG jsonb_out headroom and >4224B failing with SQLSTATE 23514), PK Index Scan EXPLAIN (ANALYZE, BUFFERS) on GetCursor/CompareAndAdvance/TouchUnchanged, concurrent expectedVersion==0 insert race, concurrent v->v+1 update race, transaction rollback preservation, and TouchUnchanged preserving cas_version while detecting stale version conflicts
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/collectorcursor"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func collectorCursorLiveDatabase(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the collector_scope_cursors live PG18 proof")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "collector_scope_cursor", func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

func assertSQLState23514(t *testing.T, err error, wantConstraint string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected SQLSTATE 23514 (%s), got nil", wantConstraint)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error %v is not *pgconn.PgError", err)
	}
	if pgErr.Code != "23514" {
		t.Fatalf("SQLSTATE = %q (constraint=%q), want 23514 (%s)", pgErr.Code, pgErr.ConstraintName, wantConstraint)
	}
	if wantConstraint != "" && pgErr.ConstraintName != wantConstraint {
		t.Fatalf("ConstraintName = %q, want %q", pgErr.ConstraintName, wantConstraint)
	}
}

// buildExact4096Metadata builds a 16-entry metadata map whose compact Go JSON
// marshaling is exactly 4096 bytes.
func buildExact4096Metadata(t *testing.T) map[string]string {
	t.Helper()
	// 16 entries: {"k00":"...","k01":"...",...,"k15":"..."}
	// Overhead: 2 braces + 15 commas = 17; per entry: "k00":"" = 8 bytes -> 16*8 = 128; total fixed = 145.
	// Remaining value bytes = 4096 - 145 = 3951 = 15*247 + 1*246.
	meta := make(map[string]string, collectorcursor.MaxMetadataEntries)
	for i := range collectorcursor.MaxMetadataEntries {
		valLen := 247
		if i == collectorcursor.MaxMetadataEntries-1 {
			valLen = 246
		}
		meta[fmt.Sprintf("k%02d", i)] = strings.Repeat("m", valLen)
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal exact 4096 metadata: %v", err)
	}
	if len(raw) != collectorcursor.MaxMetadataJSONBytes {
		t.Fatalf("compact metadata JSON len = %d, want %d", len(raw), collectorcursor.MaxMetadataJSONBytes)
	}
	return meta
}

func TestCollectorScopeCursorCheckBoundsLive(t *testing.T) {
	ctx, database := collectorCursorLiveDatabase(t)
	store := collectorcursor.NewStore(postgres.SQLDB{DB: database})
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. 4096B compact Go JSON (16 entries -> 4127B PG jsonb::text) MUST pass PG's 4224B CHECK.
	key := collectorcursor.Key{
		CollectorInstanceID: "inst-bounds",
		CollectorKind:       "terraform_state",
		ScopeID:             "scope-bounds-4096",
	}
	meta4096 := buildExact4096Metadata(t)
	version, err := store.CompareAndAdvance(ctx, key, 0, collectorcursor.Update{
		CursorValue:  strings.Repeat("c", collectorcursor.MaxCursorValueBytes),
		ETag:         strings.Repeat("e", collectorcursor.MaxETagBytes),
		Serial:       strings.Repeat("s", collectorcursor.MaxSerialBytes),
		WatermarkAt:  &now,
		Metadata:     meta4096,
		GenerationID: strings.Repeat("g", collectorcursor.MaxGenerationIDBytes),
		Outcome:      collectorcursor.OutcomeComplete,
		ObservedAt:   now,
	})
	if err != nil {
		t.Fatalf("4096B compact JSON metadata failed PG 4224B CHECK: %v", err)
	}
	if version != 1 {
		t.Fatalf("version = %d, want 1", version)
	}

	var pgMetadataTextLen int
	if err := database.QueryRowContext(
		ctx,
		`SELECT octet_length(metadata::text) FROM collector_scope_cursors WHERE collector_instance_id = $1 AND collector_kind = $2 AND scope_id = $3`,
		key.CollectorInstanceID, key.CollectorKind, key.ScopeID,
	).Scan(&pgMetadataTextLen); err != nil {
		t.Fatalf("measure PG metadata::text octet_length: %v", err)
	}
	t.Logf("4096B Go compact JSON -> PG18 jsonb_out octet_length = %d (CHECK cap 4224)", pgMetadataTextLen)
	if pgMetadataTextLen <= 4096 || pgMetadataTextLen > 4224 {
		t.Fatalf("PG metadata::text octet_length = %d, want in (4096, 4224]", pgMetadataTextLen)
	}

	got, found, err := store.GetCursor(ctx, key)
	if err != nil || !found {
		t.Fatalf("GetCursor(4096) = (found=%v, err=%v), want found", found, err)
	}
	if len(got.Metadata) != collectorcursor.MaxMetadataEntries || got.Metadata["k00"] != meta4096["k00"] {
		t.Fatalf("round-trip metadata mismatch: len=%d", len(got.Metadata))
	}

	// 2. Direct SQL INSERTs violating every CHECK constraint MUST fail with SQLSTATE 23514.
	over4224Meta := make(map[string]string, 20)
	for i := range 20 {
		over4224Meta[fmt.Sprintf("k%02d", i)] = strings.Repeat("z", 210)
	}
	over4224JSON, err := json.Marshal(over4224Meta)
	if err != nil {
		t.Fatalf("marshal over4224 metadata: %v", err)
	}
	if len(over4224JSON) <= 4224 {
		t.Fatalf("over4224JSON len = %d, want > 4224", len(over4224JSON))
	}

	rawInsert := `
INSERT INTO collector_scope_cursors (
    collector_instance_id, collector_kind, scope_id,
    cursor_value, etag, serial, metadata, cas_version,
    last_generation_id, last_outcome, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $11)
`
	violations := []struct {
		name           string
		constraint     string
		inst, kind, sc string
		cv, etag, ser  string
		meta           string
		cas            int64
		gen, outcome   string
	}{
		{"blank instance", "collector_scope_cursors_instance_nonempty", "   ", "k", "s", "", "", "", "{}", 1, "", "complete"},
		{"blank kind", "collector_scope_cursors_kind_nonempty", "i", "   ", "s", "", "", "", "{}", 1, "", "complete"},
		{"blank scope", "collector_scope_cursors_scope_nonempty", "i", "k", "", "", "", "", "{}", 1, "", "complete"},
		{"cas_version zero", "collector_scope_cursors_cas_version_positive", "i", "k", "s1", "", "", "", "{}", 0, "", "complete"},
		{"cursor_value 4097B", "collector_scope_cursors_cursor_value_bound", "i", "k", "s2", strings.Repeat("c", 4097), "", "", "{}", 1, "", "complete"},
		{"etag 513B", "collector_scope_cursors_etag_bound", "i", "k", "s3", "", strings.Repeat("e", 513), "", "{}", 1, "", "complete"},
		{"serial 257B", "collector_scope_cursors_serial_bound", "i", "k", "s4", "", "", strings.Repeat("s", 257), "{}", 1, "", "complete"},
		{"generation_id 513B", "collector_scope_cursors_generation_bound", "i", "k", "s5", "", "", "", "{}", 1, strings.Repeat("g", 513), "complete"},
		{"metadata non-object", "collector_scope_cursors_metadata_object", "i", "k", "s6", "", "", "", `["not","object"]`, 1, "", "complete"},
		{"metadata > 4224B", "collector_scope_cursors_metadata_object", "i", "k", "s7", "", "", "", string(over4224JSON), 1, "", "complete"},
		{"invalid outcome", "collector_scope_cursors_outcome_valid", "i", "k", "s8", "", "", "", "{}", 1, "", "bogus"},
	}

	for _, tc := range violations {
		t.Run(tc.name, func(t *testing.T) {
			_, execErr := database.ExecContext(
				ctx, rawInsert,
				tc.inst, tc.kind, tc.sc, tc.cv, tc.etag, tc.ser, tc.meta, tc.cas, tc.gen, tc.outcome, now,
			)
			assertSQLState23514(t, execErr, tc.constraint)
		})
	}
}

func explainPlanLines(t *testing.T, ctx context.Context, queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args ...any,
) string {
	t.Helper()
	rows, err := queryer.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN failed: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN lines: %v", err)
	}
	return strings.Join(lines, "\n")
}

func TestCollectorScopeCursorExplainUsesPKIndexScanLive(t *testing.T) {
	ctx, database := collectorCursorLiveDatabase(t)
	store := collectorcursor.NewStore(postgres.SQLDB{DB: database})
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Seed 500 rows + ANALYZE so the planner chooses the PK Index Scan over Seq Scan.
	const seedCount = 500
	for i := range seedCount {
		key := collectorcursor.Key{
			CollectorInstanceID: fmt.Sprintf("inst-%02d", i%10),
			CollectorKind:       "oci_registry",
			ScopeID:             fmt.Sprintf("scope-%04d", i),
		}
		if _, err := store.CompareAndAdvance(ctx, key, 0, collectorcursor.Update{
			CursorValue:  fmt.Sprintf("sha256:%064d", i),
			ETag:         fmt.Sprintf(`W/"etag-%04d"`, i),
			GenerationID: fmt.Sprintf("gen-%04d", i),
			Outcome:      collectorcursor.OutcomeComplete,
			ObservedAt:   now,
		}); err != nil {
			t.Fatalf("seed row %d: %v", i, err)
		}
	}
	if _, err := database.ExecContext(ctx, "ANALYZE collector_scope_cursors"); err != nil {
		t.Fatalf("ANALYZE collector_scope_cursors: %v", err)
	}

	targetInst := "inst-05"
	targetKind := "oci_registry"
	targetScope := "scope-0255"

	assertPKScan := func(name, plan string) {
		t.Helper()
		t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s:\n%s", name, plan)
		if !strings.Contains(plan, "Index Scan") && !strings.Contains(plan, "Index Only Scan") {
			t.Fatalf("%s plan does not use Index Scan:\n%s", name, plan)
		}
		if !strings.Contains(plan, "collector_scope_cursors_pkey") {
			t.Fatalf("%s plan does not use collector_scope_cursors_pkey:\n%s", name, plan)
		}
		if strings.Contains(plan, "Seq Scan") {
			t.Fatalf("%s plan unexpectedly contains Seq Scan:\n%s", name, plan)
		}
	}

	// 1. GetCursorQuery (read-only)
	getPlan := explainPlanLines(t, ctx, database, collectorcursor.GetCursorQuery, targetInst, targetKind, targetScope)
	assertPKScan("GetCursorQuery", getPlan)

	// 2. CompareAndAdvanceCursorQuery (rolled back)
	txAdv, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx for CompareAndAdvance EXPLAIN: %v", err)
	}
	advPlan := explainPlanLines(
		t, ctx, txAdv, collectorcursor.CompareAndAdvanceCursorQuery,
		targetInst, targetKind, targetScope,
		"sha256:next", `W/"etag-next"`, "2", nil, "{}", "gen-next", "complete", now.Add(time.Second), nil, int64(1),
	)
	_ = txAdv.Rollback()
	assertPKScan("CompareAndAdvanceCursorQuery", advPlan)

	// 3. TouchUnchangedCursorQuery (rolled back)
	txTouch, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx for TouchUnchanged EXPLAIN: %v", err)
	}
	touchPlan := explainPlanLines(
		t, ctx, txTouch, collectorcursor.TouchUnchangedCursorQuery,
		targetInst, targetKind, targetScope,
		now.Add(2*time.Second), "gen-unchanged", int64(1),
	)
	_ = txTouch.Rollback()
	assertPKScan("TouchUnchangedCursorQuery", touchPlan)
}

func TestCollectorScopeCursorConcurrentCASRacesAndRollbackLive(t *testing.T) {
	ctx, database := collectorCursorLiveDatabase(t)
	store := collectorcursor.NewStore(postgres.SQLDB{DB: database})
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. Concurrent expectedVersion == 0 insert race: 1 winner (v=1), 1 ErrCASConflict.
	key := collectorcursor.Key{
		CollectorInstanceID: "inst-race",
		CollectorKind:       "grafana",
		ScopeID:             "scope-race-1",
	}

	type attemptResult struct {
		etag    string
		version int64
		err     error
	}
	runRace := func(expected int64, etags [2]string) (winner attemptResult, conflicts int) {
		start := make(chan struct{})
		results := make(chan attemptResult, 2)
		var wg sync.WaitGroup
		for i, etag := range etags {
			wg.Add(1)
			go func(idx int, tag string) {
				defer wg.Done()
				<-start
				v, err := store.CompareAndAdvance(ctx, key, expected, collectorcursor.Update{
					CursorValue:  fmt.Sprintf("cur-%s", tag),
					ETag:         tag,
					GenerationID: fmt.Sprintf("gen-%s-%d", tag, idx),
					Outcome:      collectorcursor.OutcomeComplete,
					ObservedAt:   now.Add(time.Duration(idx+1) * time.Second),
				})
				results <- attemptResult{etag: tag, version: v, err: err}
			}(i, etag)
		}
		close(start)
		wg.Wait()
		close(results)

		winners := 0
		for r := range results {
			switch {
			case r.err == nil:
				winners++
				winner = r
			case errors.Is(r.err, collectorcursor.ErrCASConflict):
				var casErr *collectorcursor.CASConflictError
				if !errors.As(r.err, &casErr) || casErr.TerminalFailure() {
					t.Fatalf("unexpected CAS error shape: %v", r.err)
				}
				conflicts++
			default:
				t.Fatalf("unexpected non-CAS error in race: %v", r.err)
			}
		}
		if winners != 1 || conflicts != 1 {
			t.Fatalf("expectedVersion=%d race: winners=%d conflicts=%d, want 1 and 1", expected, winners, conflicts)
		}
		return winner, conflicts
	}

	insertWinner, _ := runRace(0, [2]string{`W/"insert-A"`, `W/"insert-B"`})
	if insertWinner.version != 1 {
		t.Fatalf("insert winner version = %d, want 1", insertWinner.version)
	}
	stored, found, err := store.GetCursor(ctx, key)
	if err != nil || !found {
		t.Fatalf("GetCursor after insert race = (found=%v, err=%v)", found, err)
	}
	if stored.CASVersion != 1 || stored.ETag != insertWinner.etag {
		t.Fatalf("stored after insert race = (v=%d, etag=%q), want (1, %q)", stored.CASVersion, stored.ETag, insertWinner.etag)
	}

	// 2. Concurrent v=1 -> v=2 update race: 1 winner (v=2), 1 ErrCASConflict, zero regression.
	updateWinner, _ := runRace(1, [2]string{`W/"update-A"`, `W/"update-B"`})
	if updateWinner.version != 2 {
		t.Fatalf("update winner version = %d, want 2", updateWinner.version)
	}
	stored, found, err = store.GetCursor(ctx, key)
	if err != nil || !found {
		t.Fatalf("GetCursor after update race = (found=%v, err=%v)", found, err)
	}
	if stored.CASVersion != 2 || stored.ETag != updateWinner.etag {
		t.Fatalf("stored after update race = (v=%d, etag=%q), want (2, %q)", stored.CASVersion, stored.ETag, updateWinner.etag)
	}

	// 3. Rolled-back transaction leaves cursor completely unchanged.
	txRollback, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	vRolled, err := collectorcursor.CompareAndAdvance(ctx, txRollback, key, 2, collectorcursor.Update{
		CursorValue:  "should-not-persist",
		ETag:         `W/"rolled-back"`,
		GenerationID: "gen-rolled-back",
		Outcome:      collectorcursor.OutcomeComplete,
		ObservedAt:   now.Add(10 * time.Second),
	})
	if err != nil || vRolled != 3 {
		t.Fatalf("CompareAndAdvance in rollback tx = (%d, %v), want (3, nil)", vRolled, err)
	}
	if err := txRollback.Rollback(); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}
	afterRollback, found, err := store.GetCursor(ctx, key)
	if err != nil || !found {
		t.Fatalf("GetCursor after rollback = (found=%v, err=%v)", found, err)
	}
	if afterRollback.CASVersion != 2 || afterRollback.ETag != updateWinner.etag || afterRollback.CursorValue != stored.CursorValue {
		t.Fatalf("cursor changed after rollback: got %+v, want %+v", afterRollback, stored)
	}
}

func TestCollectorScopeCursorTouchUnchangedLive(t *testing.T) {
	ctx, database := collectorCursorLiveDatabase(t)
	store := collectorcursor.NewStore(postgres.SQLDB{DB: database})
	t0 := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
	t1 := t0.Add(5 * time.Minute)
	t2 := t0.Add(10 * time.Minute)

	key := collectorcursor.Key{
		CollectorInstanceID: "inst-touch",
		CollectorKind:       "kubernetes_live",
		ScopeID:             "cluster-prod-1",
	}

	v1, err := store.CompareAndAdvance(ctx, key, 0, collectorcursor.Update{
		CursorValue:  "rv-100",
		ETag:         `W/"rv-100"`,
		Serial:       "100",
		Metadata:     map[string]string{"mode": "watch"},
		GenerationID: "gen-1",
		Outcome:      collectorcursor.OutcomeComplete,
		ObservedAt:   t0,
	})
	if err != nil || v1 != 1 {
		t.Fatalf("initial CompareAndAdvance = (%d, %v), want (1, nil)", v1, err)
	}

	// TouchUnchanged keeps cas_version = 1 and updates last_unchanged_at, last_generation_id, last_outcome.
	vTouch, err := store.TouchUnchanged(ctx, key, 1, "gen-unchanged-1", t1)
	if err != nil || vTouch != 1 {
		t.Fatalf("TouchUnchanged = (%d, %v), want (1, nil)", vTouch, err)
	}
	cur, found, err := store.GetCursor(ctx, key)
	if err != nil || !found {
		t.Fatalf("GetCursor after TouchUnchanged = (found=%v, err=%v)", found, err)
	}
	if cur.CASVersion != 1 {
		t.Fatalf("CASVersion after TouchUnchanged = %d, want 1 (unchanged)", cur.CASVersion)
	}
	if cur.LastOutcome != collectorcursor.OutcomeUnchanged || cur.LastGenerationID != "gen-unchanged-1" {
		t.Fatalf("LastOutcome=%q LastGenerationID=%q, want unchanged / gen-unchanged-1", cur.LastOutcome, cur.LastGenerationID)
	}
	if cur.LastUnchangedAt == nil || !cur.LastUnchangedAt.Equal(t1) {
		t.Fatalf("LastUnchangedAt = %v, want %v", cur.LastUnchangedAt, t1)
	}
	if cur.CursorValue != "rv-100" || cur.ETag != `W/"rv-100"` || cur.Serial != "100" || !cur.UpdatedAt.Equal(t0) {
		t.Fatalf("TouchUnchanged unexpectedly mutated cursor tokens/updated_at: %+v", cur)
	}

	// Concurrent advance 1 -> 2 makes a stale TouchUnchanged(expectedVersion=1) return ErrCASConflict.
	v2, err := store.CompareAndAdvance(ctx, key, 1, collectorcursor.Update{
		CursorValue:  "rv-200",
		ETag:         `W/"rv-200"`,
		Serial:       "200",
		Metadata:     map[string]string{"mode": "watch"},
		GenerationID: "gen-2",
		Outcome:      collectorcursor.OutcomeComplete,
		ObservedAt:   t2,
	})
	if err != nil || v2 != 2 {
		t.Fatalf("CompareAndAdvance 1->2 = (%d, %v), want (2, nil)", v2, err)
	}

	if _, err := store.TouchUnchanged(ctx, key, 1, "gen-stale-unchanged", t2); !errors.Is(err, collectorcursor.ErrCASConflict) {
		t.Fatalf("stale TouchUnchanged error = %v, want ErrCASConflict", err)
	}

	// TouchUnchangedWriter with WithIgnoreCASConflict holds v=2 untouched without error and fires OnCASConflict.
	conflicts := 0
	writer := collectorcursor.TouchUnchangedWriter(
		key,
		1,
		"gen-stale-unchanged-2",
		t2.Add(time.Minute),
		collectorcursor.WithIgnoreCASConflict(),
		collectorcursor.WithOnCASConflict(func() { conflicts++ }),
	)
	if err := writer(ctx, postgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("TouchUnchangedWriter(WithIgnoreCASConflict) error = %v, want nil", err)
	}
	if conflicts != 1 {
		t.Fatalf("conflicts callback = %d, want 1", conflicts)
	}
	afterStale, found, err := store.GetCursor(ctx, key)
	if err != nil || !found {
		t.Fatalf("GetCursor after stale writer = (found=%v, err=%v)", found, err)
	}
	if afterStale.CASVersion != 2 || afterStale.CursorValue != "rv-200" || afterStale.LastGenerationID != "gen-2" {
		t.Fatalf("stale TouchUnchangedWriter altered v=2 row: %+v", afterStale)
	}
}
