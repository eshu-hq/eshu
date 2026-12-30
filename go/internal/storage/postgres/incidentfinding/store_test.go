// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incident/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type activeGenRows struct {
	hasRow  bool
	done    bool
	active  sql.NullString
	scanErr error
	rowsErr error
}

func (r *activeGenRows) Next() bool {
	if !r.hasRow || r.done {
		return false
	}
	r.done = true
	return true
}

func (r *activeGenRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	cell, ok := dest[0].(*sql.NullString)
	if !ok {
		return sql.ErrNoRows
	}
	*cell = r.active
	return nil
}

func (r *activeGenRows) Err() error   { return r.rowsErr }
func (r *activeGenRows) Close() error { return nil }

// fakeRows is a one-row cursor for the lookup scan.
type fakeRows struct {
	done         bool
	createdValid bool
	createdAt    time.Time
	scanErr      error
	rowsErr      error
}

// Next reports the single seeded row once.
func (r *fakeRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

// Scan fills the incident evidence columns in lookup order.
func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	values := []string{
		"incident:pagerduty:P1", "pagerduty:svc", "gen-1", "GuardDuty finding",
		"arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc", "",
	}
	for i, v := range values {
		cell, ok := dest[i].(*string)
		if !ok {
			return sql.ErrNoRows
		}
		*cell = v
	}
	cell, ok := dest[6].(*sql.NullTime)
	if !ok {
		return sql.ErrNoRows
	}
	*cell = sql.NullTime{Time: r.createdAt, Valid: r.createdValid}
	return nil
}

func (r *fakeRows) Err() error   { return r.rowsErr }
func (r *fakeRows) Close() error { return nil }

type recordedExec struct {
	query string
	args  []any
}

// fakeDB records execs and queries without implementing db.Beginner.
type fakeDB struct {
	execs          []recordedExec
	queries        []recordedExec
	execErrAt      map[int]error
	queryErr       error
	activeGen      *activeGenRows
	lookupRows     *fakeRows
	activeQueryErr error
}

func (f *fakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	idx := len(f.execs)
	f.execs = append(f.execs, recordedExec{query: query, args: args})
	if err, ok := f.execErrAt[idx]; ok {
		return nil, err
	}
	return nil, nil
}

func (f *fakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, recordedExec{query: query, args: args})
	if strings.Contains(query, "active_generation_id") {
		if f.activeQueryErr != nil {
			return nil, f.activeQueryErr
		}
		if f.activeGen != nil {
			return f.activeGen, nil
		}
		return &activeGenRows{}, nil
	}
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.lookupRows != nil {
		return f.lookupRows, nil
	}
	return &fakeRows{
		createdValid: true,
		createdAt:    time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC),
	}, nil
}

// fakeTxDB embeds fakeDB and implements db.Beginner.
type fakeTxDB struct {
	*fakeDB
	beginErr   error
	commitErr  error
	began      int
	committed  int
	rolledBack int
	tx         *fakeTx
}

func (f *fakeTxDB) Begin(_ context.Context) (db.Transaction, error) {
	f.began++
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	f.tx = &fakeTx{parent: f}
	return f.tx, nil
}

type fakeTx struct {
	parent *fakeTxDB
}

func (t *fakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.parent.ExecContext(ctx, query, args...)
}

func (t *fakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.parent.QueryContext(ctx, query, args...)
}

func (t *fakeTx) Commit() error {
	t.parent.committed++
	return t.parent.commitErr
}

func (t *fakeTx) Rollback() error {
	t.parent.rolledBack++
	return nil
}

// TestReplaceDeletesByScopeThenInsertsInTransaction verifies that a
// transactional Store acquires the scope advisory lock, checks active
// generation, deletes all prior rows for the scope (not just one generation),
// upserts the fresh rows, and commits.
func TestReplaceDeletesByScopeThenInsertsInTransaction(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC)
	fake := &fakeTxDB{
		fakeDB: &fakeDB{
			activeGen: &activeGenRows{hasRow: true, active: sql.NullString{String: "gen-2", Valid: true}},
		},
	}
	store := NewStore(fake)
	if store.Tx == nil {
		t.Fatal("NewStore did not detect db.Beginner")
	}
	rows := []bridge.KeyRow{
		{FindingKey: "k1", Incident: bridge.IncidentEvidence{
			IncidentUID: "incident:pagerduty:P1", ScopeID: "pagerduty:svc", GenerationID: "gen-2", CreatedAt: now,
		}},
		{FindingKey: "k2", Incident: bridge.IncidentEvidence{
			IncidentUID: "incident:pagerduty:P2", ScopeID: "pagerduty:svc", GenerationID: "gen-2",
		}},
	}
	if err := store.ReplaceIncidentKeys(context.Background(), " pagerduty:svc ", " gen-2 ", rows); err != nil {
		t.Fatal(err)
	}
	if fake.began != 1 || fake.committed != 1 || fake.rolledBack != 1 {
		t.Fatalf("tx lifecycle began=%d committed=%d rolledBack=%d, want 1/1/1", fake.began, fake.committed, fake.rolledBack)
	}
	if len(fake.execs) != 4 {
		t.Fatalf("exec count = %d, want 4 (lock, delete, 2 inserts)", len(fake.execs))
	}
	if !strings.Contains(fake.execs[0].query, "pg_advisory_xact_lock") || fake.execs[0].args[0] != "pagerduty:svc" {
		t.Fatalf("exec[0] = %+v, want scope advisory lock", fake.execs[0])
	}
	if len(fake.queries) != 1 || !strings.Contains(fake.queries[0].query, "active_generation_id") {
		t.Fatalf("queries = %+v, want active_generation_id check", fake.queries)
	}
	if fake.execs[1].query != replaceDeleteSQL || len(fake.execs[1].args) != 1 || fake.execs[1].args[0] != "pagerduty:svc" {
		t.Fatalf("exec[1] = %+v, want scope-wide DELETE with 1 arg", fake.execs[1])
	}
	if !strings.Contains(fake.execs[2].query, "ON CONFLICT") {
		t.Fatalf("exec[2] = %+v, want upsert INSERT", fake.execs[2])
	}
	if nt, ok := fake.execs[2].args[7].(sql.NullTime); !ok || !nt.Valid || !nt.Time.Equal(now) {
		t.Fatalf("row[0] created_at = %#v, want valid time %v", fake.execs[2].args[7], now)
	}
	if nt, ok := fake.execs[3].args[7].(sql.NullTime); !ok || nt.Valid {
		t.Fatalf("row[1] created_at = %#v, want NULL NullTime", fake.execs[3].args[7])
	}
}

// TestReplaceSupersededGenerationSkipsWrite verifies that a stale generation
// fenced by ingestion_scopes.active_generation_id does not delete or overwrite
// the active generation's rows.
func TestReplaceSupersededGenerationSkipsWrite(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{
		fakeDB: &fakeDB{
			activeGen: &activeGenRows{hasRow: true, active: sql.NullString{String: "gen-2", Valid: true}},
		},
	}
	store := NewStore(fake)
	row := bridge.KeyRow{FindingKey: "k1", Incident: bridge.IncidentEvidence{
		IncidentUID: "incident:pagerduty:P1", ScopeID: "pagerduty:svc", GenerationID: "gen-1",
	}}
	if err := store.ReplaceIncidentKeys(context.Background(), "pagerduty:svc", "gen-1", []bridge.KeyRow{row}); err != nil {
		t.Fatal(err)
	}
	if len(fake.execs) != 1 || !strings.Contains(fake.execs[0].query, "pg_advisory_xact_lock") {
		t.Fatalf("superseded replace executed writes: %+v", fake.execs)
	}
	if fake.committed != 0 || fake.rolledBack != 1 {
		t.Fatalf("superseded tx committed=%d rolledBack=%d, want 0/1", fake.committed, fake.rolledBack)
	}
}

// TestReplaceNonTransactionalAndNullActiveGen covers the non-Beginner DB path
// and NULL active_generation_id (first-ever generation before seal).
func TestReplaceNonTransactionalAndNullActiveGen(t *testing.T) {
	t.Parallel()
	fake := &fakeDB{
		activeGen: &activeGenRows{hasRow: true, active: sql.NullString{Valid: false}},
	}
	store := NewStore(fake)
	if store.Tx != nil {
		t.Fatal("non-Beginner DB unexpectedly set Tx")
	}
	row := bridge.KeyRow{FindingKey: "k1", Incident: bridge.IncidentEvidence{
		IncidentUID: "incident:pagerduty:P1", ScopeID: "pagerduty:svc", GenerationID: "gen-1",
	}}
	if err := store.ReplaceIncidentKeys(context.Background(), "pagerduty:svc", "gen-1", []bridge.KeyRow{row}); err != nil {
		t.Fatal(err)
	}
	if len(fake.execs) != 2 || fake.execs[0].query != replaceDeleteSQL || !strings.Contains(fake.execs[1].query, "ON CONFLICT") {
		t.Fatalf("execs = %+v, want DELETE then upsert INSERT", fake.execs)
	}
}

// TestReplaceValidationAndErrorPaths kills every error and guard branch in
// ReplaceIncidentKeys and activeGeneration.
func TestReplaceValidationAndErrorPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	boom := errors.New("boom")
	sampleRows := []bridge.KeyRow{{FindingKey: "k1", Incident: bridge.IncidentEvidence{
		IncidentUID: "incident:pagerduty:P1", ScopeID: "s", GenerationID: "g",
	}}}

	if err := (*Store)(nil).ReplaceIncidentKeys(ctx, "s", "g", nil); err == nil {
		t.Fatal("nil store must fail")
	}
	if err := (&Store{}).ReplaceIncidentKeys(ctx, "s", "g", nil); err == nil {
		t.Fatal("nil DB must fail")
	}
	if err := NewStore(&fakeDB{}).ReplaceIncidentKeys(ctx, "  ", "g", nil); err == nil {
		t.Fatal("blank scopeID must fail")
	}
	if err := NewStore(&fakeDB{}).ReplaceIncidentKeys(ctx, "s", "  ", nil); err == nil {
		t.Fatal("blank generationID must fail")
	}

	cases := []struct {
		name string
		db   db.ExecQueryer
	}{
		{name: "begin error", db: &fakeTxDB{fakeDB: &fakeDB{}, beginErr: boom}},
		{name: "lock error", db: &fakeTxDB{fakeDB: &fakeDB{execErrAt: map[int]error{0: boom}}}},
		{name: "active gen query error", db: &fakeTxDB{fakeDB: &fakeDB{activeQueryErr: boom}}},
		{name: "active gen empty rows err", db: &fakeTxDB{fakeDB: &fakeDB{activeGen: &activeGenRows{hasRow: false, rowsErr: boom}}}},
		{name: "active gen scan err", db: &fakeTxDB{fakeDB: &fakeDB{activeGen: &activeGenRows{hasRow: true, scanErr: boom}}}},
		{name: "active gen post-scan rows err", db: &fakeTxDB{fakeDB: &fakeDB{activeGen: &activeGenRows{hasRow: true, rowsErr: boom}}}},
		{name: "delete error", db: &fakeTxDB{fakeDB: &fakeDB{execErrAt: map[int]error{1: boom}}}},
		{name: "insert error", db: &fakeTxDB{fakeDB: &fakeDB{execErrAt: map[int]error{2: boom}}}},
		{name: "commit error", db: &fakeTxDB{fakeDB: &fakeDB{}, commitErr: boom}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := NewStore(tc.db).ReplaceIncidentKeys(ctx, "s", "g", sampleRows)
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want wrapped %v", err, boom)
			}
		})
	}
}

// TestLookupDecodesEvidenceAndBindsPostgresArray proves lookup binds keys with
// array.Of (a driver.Valuer producing Postgres text[] literal) rather than a
// bare []string, and decodes the incident evidence columns.
func TestLookupDecodesEvidenceAndBindsPostgresArray(t *testing.T) {
	t.Parallel()
	fake := &fakeDB{}
	store := NewStore(fake)
	got, err := store.IncidentsForFindingKeys(context.Background(), []string{"k1", "k2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].IncidentUID != "incident:pagerduty:P1" || got[0].CreatedAt.IsZero() {
		t.Fatalf("lookup = %+v, want the seeded incident with its time", got)
	}
	if len(fake.queries) != 1 || len(fake.queries[0].args) != 1 {
		t.Fatalf("queries = %+v, want 1 query with 1 arg", fake.queries)
	}
	valuer, ok := fake.queries[0].args[0].(driver.Valuer)
	if !ok {
		t.Fatalf("lookup arg type = %T, must implement driver.Valuer via array.Of", fake.queries[0].args[0])
	}
	val, err := valuer.Value()
	if err != nil {
		t.Fatalf("valuer.Value() error: %v", err)
	}
	if val != `{"k1","k2"}` && val != `{k1,k2}` {
		t.Fatalf("valuer.Value() = %#v, want Postgres text[] encoding", val)
	}
}

// TestLookupNullCreatedAtAndErrors covers empty keys, nil guards, NULL
// created_at, and query/scan/rows error branches.
func TestLookupNullCreatedAtAndErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	boom := errors.New("boom")

	if _, err := (*Store)(nil).IncidentsForFindingKeys(ctx, []string{"k1"}); err == nil {
		t.Fatal("nil store must fail")
	}
	if _, err := (&Store{}).IncidentsForFindingKeys(ctx, []string{"k1"}); err == nil {
		t.Fatal("nil DB must fail")
	}

	emptyFake := &fakeDB{}
	got, err := NewStore(emptyFake).IncidentsForFindingKeys(ctx, nil)
	if err != nil || got != nil || len(emptyFake.queries) != 0 {
		t.Fatalf("empty lookup = %v err=%v queries=%d, want nil/nil/0", got, err, len(emptyFake.queries))
	}

	nullTimeFake := &fakeDB{lookupRows: &fakeRows{createdValid: false}}
	got, err = NewStore(nullTimeFake).IncidentsForFindingKeys(ctx, []string{"k1"})
	if err != nil || len(got) != 1 || !got[0].CreatedAt.IsZero() {
		t.Fatalf("null created_at lookup = %+v err=%v, want zero CreatedAt", got, err)
	}

	for _, tc := range []struct {
		name string
		fake *fakeDB
	}{
		{name: "query err", fake: &fakeDB{queryErr: boom}},
		{name: "scan err", fake: &fakeDB{lookupRows: &fakeRows{scanErr: boom}}},
		{name: "rows err", fake: &fakeDB{lookupRows: &fakeRows{rowsErr: boom}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewStore(tc.fake).IncidentsForFindingKeys(ctx, []string{"k1"})
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want wrapped %v", err, boom)
			}
		})
	}
}
