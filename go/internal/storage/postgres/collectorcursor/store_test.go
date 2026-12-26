// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collectorcursor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeResult struct {
	affected int64
	err      error
}

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.affected, r.err }

type fakeRows struct {
	rows    [][]any
	idx     int
	scanErr error
	iterErr error
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan dest len %d != row len %d", len(dest), len(row))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *int64:
			*d = row[i].(int64)
		case *[]byte:
			*d = row[i].([]byte)
		case *time.Time:
			*d = row[i].(time.Time)
		case *sql.NullTime:
			*d = row[i].(sql.NullTime)
		default:
			return fmt.Errorf("unsupported scan dest %T", dest[i])
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.iterErr }
func (r *fakeRows) Close() error { return nil }

type execRecord struct {
	query string
	args  []any
}

type fakeDB struct {
	execs     []execRecord
	execRes   sql.Result
	execErr   error
	queryRows db.Rows
	queryErr  error
}

func (f *fakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, execRecord{query: query, args: args})
	if f.execErr != nil {
		return nil, f.execErr
	}
	if f.execRes != nil {
		return f.execRes, nil
	}
	return fakeResult{affected: 1}, nil
}

func (f *fakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.queryRows != nil {
		return f.queryRows, nil
	}
	return &fakeRows{}, nil
}

func TestValidateKey(t *testing.T) {
	t.Parallel()

	valid := Key{
		CollectorInstanceID: "inst-1",
		CollectorKind:       "terraform_state",
		ScopeID:             "scope-1",
	}
	if err := ValidateKey(valid); err != nil {
		t.Fatalf("ValidateKey(valid) = %v, want nil", err)
	}

	cases := []struct {
		name string
		key  Key
	}{
		{"blank instance", Key{"  ", "terraform_state", "scope-1"}},
		{"blank kind", Key{"inst-1", "", "scope-1"}},
		{"blank scope", Key{"inst-1", "terraform_state", "\t"}},
		{"nul in instance", Key{"inst\x001", "terraform_state", "scope-1"}},
		{"nul in kind", Key{"inst-1", "kind\x00", "scope-1"}},
		{"nul in scope", Key{"inst-1", "terraform_state", "scope\x001"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := ValidateKey(tc.key); err == nil {
				t.Fatalf("ValidateKey(%+v) = nil, want error", tc.key)
			}
		})
	}
}

func TestValidateUpdateBounds(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
	valid := Update{
		CursorValue:  strings.Repeat("a", MaxCursorValueBytes),
		ETag:         strings.Repeat("e", MaxETagBytes),
		Serial:       strings.Repeat("s", MaxSerialBytes),
		WatermarkAt:  &now,
		Metadata:     map[string]string{"mode": "etag"},
		GenerationID: strings.Repeat("g", MaxGenerationIDBytes),
		Outcome:      OutcomeComplete,
		ObservedAt:   now,
	}
	if err := ValidateUpdate(valid); err != nil {
		t.Fatalf("ValidateUpdate(valid) = %v, want nil", err)
	}

	tooManyMeta := make(map[string]string, MaxMetadataEntries+1)
	for i := range MaxMetadataEntries + 1 {
		tooManyMeta[fmt.Sprintf("k%02d", i)] = "v"
	}

	overJSONMeta := make(map[string]string, MaxMetadataEntries)
	for i := range MaxMetadataEntries {
		overJSONMeta[fmt.Sprintf("key_%02d", i)] = strings.Repeat("x", MaxMetadataValueBytes)
	}
	raw, _ := json.Marshal(overJSONMeta)
	if len(raw) <= MaxMetadataJSONBytes {
		t.Fatalf("test fixture metadata JSON len = %d, want > %d", len(raw), MaxMetadataJSONBytes)
	}

	cases := []struct {
		name   string
		mutate func(*Update)
	}{
		{"cursor_value over bound", func(u *Update) { u.CursorValue = strings.Repeat("a", MaxCursorValueBytes+1) }},
		{"cursor_value nul", func(u *Update) { u.CursorValue = "tok\x00en" }},
		{"etag over bound", func(u *Update) { u.ETag = strings.Repeat("e", MaxETagBytes+1) }},
		{"etag nul", func(u *Update) { u.ETag = "W/\x001" }},
		{"etag cr", func(u *Update) { u.ETag = "W/\"1\"\r" }},
		{"etag lf", func(u *Update) { u.ETag = "W/\"1\"\n" }},
		{"serial over bound", func(u *Update) { u.Serial = strings.Repeat("s", MaxSerialBytes+1) }},
		{"serial nul", func(u *Update) { u.Serial = "4\x002" }},
		{"serial cr", func(u *Update) { u.Serial = "42\r" }},
		{"serial lf", func(u *Update) { u.Serial = "42\n" }},
		{"generation_id over bound", func(u *Update) { u.GenerationID = strings.Repeat("g", MaxGenerationIDBytes+1) }},
		{"generation_id nul", func(u *Update) { u.GenerationID = "gen\x001" }},
		{"invalid outcome", func(u *Update) { u.Outcome = Outcome("unknown") }},
		{"empty outcome", func(u *Update) { u.Outcome = "" }},
		{"metadata too many entries", func(u *Update) { u.Metadata = tooManyMeta }},
		{"metadata empty key", func(u *Update) { u.Metadata = map[string]string{"": "v"} }},
		{"metadata key over bound", func(u *Update) { u.Metadata = map[string]string{strings.Repeat("k", MaxMetadataKeyBytes+1): "v"} }},
		{"metadata key nul", func(u *Update) { u.Metadata = map[string]string{"k\x001": "v"} }},
		{"metadata value over bound", func(u *Update) { u.Metadata = map[string]string{"k": strings.Repeat("v", MaxMetadataValueBytes+1)} }},
		{"metadata value nul", func(u *Update) { u.Metadata = map[string]string{"k": "v\x001"} }},
		{"metadata json over 4096", func(u *Update) { u.Metadata = overJSONMeta }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := valid
			tc.mutate(&u)
			if err := ValidateUpdate(u); err == nil {
				t.Fatalf("ValidateUpdate(%s) = nil, want error", tc.name)
			}
		})
	}
}

func TestCASConflictErrorContract(t *testing.T) {
	t.Parallel()

	err := error(&CASConflictError{
		Key: Key{
			CollectorInstanceID: "inst-1",
			CollectorKind:       "grafana",
			ScopeID:             "scope-1",
		},
		ExpectedVersion: 3,
		Operation:       "compare_and_advance",
	})

	if !errors.Is(err, ErrCASConflict) {
		t.Fatalf("errors.Is(err, ErrCASConflict) = false, want true")
	}
	var casErr *CASConflictError
	if !errors.As(err, &casErr) {
		t.Fatalf("errors.As(err, *CASConflictError) = false, want true")
	}
	if casErr.TerminalFailure() {
		t.Fatalf("TerminalFailure() = true, want false")
	}
	type failureClasser interface {
		FailureClass() string
	}
	var fc failureClasser
	if errors.As(err, &fc) {
		t.Fatalf("CASConflictError must not implement FailureClass(), got %q", fc.FailureClass())
	}
}

func TestStoreGetCursorMissingFoundAndError(t *testing.T) {
	t.Parallel()

	key := Key{CollectorInstanceID: "inst-1", CollectorKind: "jira", ScopeID: "scope-1"}
	now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)

	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		store := NewStore(&fakeDB{queryRows: &fakeRows{}})
		cursor, found, err := store.GetCursor(context.Background(), key)
		if err != nil || found {
			t.Fatalf("GetCursor(missing) = (%+v, %v, %v), want (zero, false, nil)", cursor, found, err)
		}
	})

	t.Run("found", func(t *testing.T) {
		t.Parallel()
		wm := now.Add(-time.Minute)
		unch := now.Add(time.Minute)
		store := NewStore(&fakeDB{
			queryRows: &fakeRows{
				rows: [][]any{{
					"inst-1",
					"jira",
					"scope-1",
					"tok-1",
					`W/"etag-1"`,
					"42",
					sql.NullTime{Time: wm, Valid: true},
					[]byte(`{"mode":"jql"}`),
					int64(5),
					"gen-5",
					"complete",
					now,
					sql.NullTime{Time: unch, Valid: true},
				}},
			},
		})
		cursor, found, err := store.GetCursor(context.Background(), key)
		if err != nil || !found {
			t.Fatalf("GetCursor(found) = (%+v, %v, %v), want found", cursor, found, err)
		}
		if cursor.CASVersion != 5 || cursor.ETag != `W/"etag-1"` || cursor.Serial != "42" || cursor.CursorValue != "tok-1" {
			t.Fatalf("unexpected cursor: %+v", cursor)
		}
		if cursor.WatermarkAt == nil || !cursor.WatermarkAt.Equal(wm) {
			t.Fatalf("WatermarkAt = %v, want %v", cursor.WatermarkAt, wm)
		}
		if cursor.LastUnchangedAt == nil || !cursor.LastUnchangedAt.Equal(unch) {
			t.Fatalf("LastUnchangedAt = %v, want %v", cursor.LastUnchangedAt, unch)
		}
		if cursor.Metadata["mode"] != "jql" {
			t.Fatalf("Metadata = %v, want mode=jql", cursor.Metadata)
		}
	})

	t.Run("query error fails closed", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("connection reset")
		store := NewStore(&fakeDB{queryErr: boom})
		_, found, err := store.GetCursor(context.Background(), key)
		if !errors.Is(err, boom) || found {
			t.Fatalf("GetCursor(err) = (found=%v, err=%v), want wrapped boom", found, err)
		}
	})

	t.Run("nil database fails closed", func(t *testing.T) {
		t.Parallel()
		_, found, err := Store{}.GetCursor(context.Background(), key)
		if err == nil || found {
			t.Fatalf("Store{}.GetCursor() = (found=%v, err=%v), want (false, err)", found, err)
		}
	})

	t.Run("invalid key fails closed", func(t *testing.T) {
		t.Parallel()
		store := NewStore(&fakeDB{})
		_, found, err := store.GetCursor(context.Background(), Key{})
		if err == nil || found {
			t.Fatalf("GetCursor(invalid key) = (found=%v, err=%v), want (false, err)", found, err)
		}
	})

	t.Run("empty rows iterator error wraps cause", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("stream aborted")
		store := NewStore(&fakeDB{queryRows: &fakeRows{iterErr: boom}})
		_, found, err := store.GetCursor(context.Background(), key)
		if !errors.Is(err, boom) || found {
			t.Fatalf("GetCursor(empty rows err) = (found=%v, err=%v), want (false, wrapped boom)", found, err)
		}
	})

	t.Run("scan error wraps cause", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("scan mismatch")
		store := NewStore(&fakeDB{
			queryRows: &fakeRows{
				rows:    [][]any{{}},
				scanErr: boom,
			},
		})
		_, found, err := store.GetCursor(context.Background(), key)
		if !errors.Is(err, boom) || found {
			t.Fatalf("GetCursor(scan err) = (found=%v, err=%v), want (false, wrapped boom)", found, err)
		}
	})

	t.Run("post-scan rows error wraps cause", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("post-scan err")
		store := NewStore(&fakeDB{
			queryRows: &fakeRows{
				rows: [][]any{{
					"inst-1", "jira", "scope-1", "tok-1", "", "",
					sql.NullTime{},
					[]byte(`{}`), int64(1), "gen-1", "complete", now,
					sql.NullTime{},
				}},
				iterErr: boom,
			},
		})
		_, found, err := store.GetCursor(context.Background(), key)
		if !errors.Is(err, boom) || found {
			t.Fatalf("GetCursor(post-scan err) = (found=%v, err=%v), want (false, wrapped boom)", found, err)
		}
	})

	t.Run("corrupt metadata json wraps json error", func(t *testing.T) {
		t.Parallel()
		store := NewStore(&fakeDB{
			queryRows: &fakeRows{
				rows: [][]any{{
					"inst-1", "jira", "scope-1", "tok-1", "", "",
					sql.NullTime{},
					[]byte(`{not-json`), int64(1), "gen-1", "complete", now,
					sql.NullTime{},
				}},
			},
		})
		_, found, err := store.GetCursor(context.Background(), key)
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) || found {
			t.Fatalf("GetCursor(corrupt metadata) = (found=%v, err=%v), want (false, *json.SyntaxError)", found, err)
		}
	})
}

func TestStoreEnsureSchemaAndNilDatabaseGuards(t *testing.T) {
	t.Parallel()

	key := Key{CollectorInstanceID: "inst-1", CollectorKind: "grafana", ScopeID: "scope-1"}
	now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
	update := Update{ETag: `W/"v1"`, GenerationID: "gen-1", Outcome: OutcomeComplete, ObservedAt: now}

	if err := (Store{}).EnsureSchema(context.Background()); err == nil {
		t.Fatal("Store{}.EnsureSchema() = nil, want error")
	}

	okDB := &fakeDB{}
	if err := NewStore(okDB).EnsureSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSchema() error = %v, want nil", err)
	}
	if len(okDB.execs) != 1 || okDB.execs[0].query != SchemaSQL() {
		t.Fatalf("EnsureSchema execs = %+v, want SchemaSQL", okDB.execs)
	}

	boom := errors.New("ddl permission denied")
	if err := NewStore(&fakeDB{execErr: boom}).EnsureSchema(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("EnsureSchema(err) = %v, want wrapped boom", err)
	}

	if _, err := (Store{}).CompareAndAdvance(context.Background(), key, 0, update); err == nil {
		t.Fatal("Store{}.CompareAndAdvance() = nil, want error")
	}
	if v, err := NewStore(&fakeDB{execRes: fakeResult{affected: 1}}).CompareAndAdvance(context.Background(), key, 0, update); err != nil || v != 1 {
		t.Fatalf("Store.CompareAndAdvance() = (%d, %v), want (1, nil)", v, err)
	}

	if _, err := (Store{}).TouchUnchanged(context.Background(), key, 1, "gen-1", now); err == nil {
		t.Fatal("Store{}.TouchUnchanged() = nil, want error")
	}
	if v, err := NewStore(&fakeDB{execRes: fakeResult{affected: 1}}).TouchUnchanged(context.Background(), key, 2, "gen-1", now); err != nil || v != 2 {
		t.Fatalf("Store.TouchUnchanged() = (%d, %v), want (2, nil)", v, err)
	}
}

func TestCompareAndAdvanceErrorWrappingAndUnchangedArg(t *testing.T) {
	t.Parallel()

	key := Key{CollectorInstanceID: "inst-1", CollectorKind: "grafana", ScopeID: "scope-1"}
	now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)

	t.Run("outcome complete passes nil last_unchanged_at while outcome unchanged stamps observed_at", func(t *testing.T) {
		t.Parallel()
		completeDB := &fakeDB{execRes: fakeResult{affected: 1}}
		if _, err := CompareAndAdvance(context.Background(), completeDB, key, 0, Update{
			ETag: `W/"v1"`, GenerationID: "gen-1", Outcome: OutcomeComplete, ObservedAt: now,
		}); err != nil {
			t.Fatalf("CompareAndAdvance(complete) error = %v", err)
		}
		if got := completeDB.execs[0].args[11]; got != nil {
			t.Fatalf("complete last_unchanged_at arg = %#v, want nil", got)
		}

		unchangedDB := &fakeDB{execRes: fakeResult{affected: 1}}
		if _, err := CompareAndAdvance(context.Background(), unchangedDB, key, 1, Update{
			ETag: `W/"v2"`, GenerationID: "gen-2", Outcome: OutcomeUnchanged, ObservedAt: now,
		}); err != nil {
			t.Fatalf("CompareAndAdvance(unchanged) error = %v", err)
		}
		gotTS, ok := unchangedDB.execs[0].args[11].(time.Time)
		if !ok || !gotTS.Equal(now) {
			t.Fatalf("unchanged last_unchanged_at arg = %#v, want %v", unchangedDB.execs[0].args[11], now)
		}
	})

	t.Run("exec and rows-affected errors wrap cause", func(t *testing.T) {
		t.Parallel()
		execBoom := errors.New("tx aborted")
		_, err := CompareAndAdvance(context.Background(), &fakeDB{execErr: execBoom}, key, 1, Update{
			ETag: `W/"v2"`, GenerationID: "gen-2", Outcome: OutcomeComplete, ObservedAt: now,
		})
		if !errors.Is(err, execBoom) {
			t.Fatalf("CompareAndAdvance(execErr) = %v, want wrapped execBoom", err)
		}

		rowsBoom := errors.New("rows affected unsupported")
		_, err = CompareAndAdvance(context.Background(), &fakeDB{execRes: fakeResult{err: rowsBoom}}, key, 1, Update{
			ETag: `W/"v2"`, GenerationID: "gen-2", Outcome: OutcomeComplete, ObservedAt: now,
		})
		if !errors.Is(err, rowsBoom) {
			t.Fatalf("CompareAndAdvance(rowsErr) = %v, want wrapped rowsBoom", err)
		}

		_, err = TouchUnchanged(context.Background(), &fakeDB{execRes: fakeResult{err: rowsBoom}}, key, 1, "gen-2", now)
		if !errors.Is(err, rowsBoom) {
			t.Fatalf("TouchUnchanged(rowsErr) = %v, want wrapped rowsBoom", err)
		}
	})
}

func TestCompareAndAdvanceAndTouchUnchangedWriters(t *testing.T) {
	t.Parallel()

	key := Key{CollectorInstanceID: "inst-1", CollectorKind: "grafana", ScopeID: "scope-1"}
	now := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
	update := Update{
		ETag:         `W/"v1"`,
		GenerationID: "gen-1",
		Outcome:      OutcomeComplete,
		ObservedAt:   now,
	}

	t.Run("initial insert uses InsertInitialCursorQuery", func(t *testing.T) {
		t.Parallel()
		database := &fakeDB{execRes: fakeResult{affected: 1}}
		var gotVersion int64
		writer := CompareAndAdvanceWriter(key, 0, update, WithOnSuccess(func(v int64) { gotVersion = v }))
		if err := writer(context.Background(), database); err != nil {
			t.Fatalf("writer error = %v", err)
		}
		if gotVersion != 1 {
			t.Fatalf("version = %d, want 1", gotVersion)
		}
		if len(database.execs) != 1 || database.execs[0].query != InsertInitialCursorQuery {
			t.Fatalf("exec query mismatch: %+v", database.execs)
		}
	})

	t.Run("advance conflict returns CASConflictError and calls OnCASConflict", func(t *testing.T) {
		t.Parallel()
		database := &fakeDB{execRes: fakeResult{affected: 0}}
		conflicts := 0
		writer := CompareAndAdvanceWriter(key, 2, update, WithOnCASConflict(func() { conflicts++ }))
		err := writer(context.Background(), database)
		if !errors.Is(err, ErrCASConflict) {
			t.Fatalf("writer error = %v, want ErrCASConflict", err)
		}
		if conflicts != 1 {
			t.Fatalf("conflicts = %d, want 1", conflicts)
		}
		if len(database.execs) != 1 || database.execs[0].query != CompareAndAdvanceCursorQuery {
			t.Fatalf("exec query mismatch: %+v", database.execs)
		}
	})

	t.Run("touch unchanged conflict ignored when WithIgnoreCASConflict set", func(t *testing.T) {
		t.Parallel()
		database := &fakeDB{execRes: fakeResult{affected: 0}}
		conflicts := 0
		writer := TouchUnchangedWriter(
			key,
			2,
			"gen-unchanged",
			now,
			WithIgnoreCASConflict(),
			WithOnCASConflict(func() { conflicts++ }),
		)
		if err := writer(context.Background(), database); err != nil {
			t.Fatalf("writer error = %v, want nil when IgnoreCASConflict is set", err)
		}
		if conflicts != 1 {
			t.Fatalf("conflicts = %d, want 1", conflicts)
		}
		if len(database.execs) != 1 || database.execs[0].query != TouchUnchangedCursorQuery {
			t.Fatalf("exec query mismatch: %+v", database.execs)
		}
	})

	t.Run("non-CAS DB error still fails even with WithIgnoreCASConflict", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("deadlock detected")
		database := &fakeDB{execErr: boom}
		conflicts := 0
		writer := TouchUnchangedWriter(
			key,
			2,
			"gen-unchanged",
			now,
			WithIgnoreCASConflict(),
			WithOnCASConflict(func() { conflicts++ }),
		)
		err := writer(context.Background(), database)
		if !errors.Is(err, boom) {
			t.Fatalf("writer error = %v, want wrapped boom", err)
		}
		if conflicts != 0 {
			t.Fatalf("conflicts = %d, want 0 for non-CAS error", conflicts)
		}
	})

	t.Run("touch unchanged rejects expectedVersion < 1", func(t *testing.T) {
		t.Parallel()
		database := &fakeDB{execRes: fakeResult{affected: 1}}
		if _, err := TouchUnchanged(context.Background(), database, key, 0, "gen-1", now); err == nil {
			t.Fatal("TouchUnchanged(expectedVersion=0) = nil, want error")
		}
		if len(database.execs) != 0 {
			t.Fatalf("execs = %d, want 0", len(database.execs))
		}
	})
}
