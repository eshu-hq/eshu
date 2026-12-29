// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

var errSentinel = errors.New("sentinel cause")

// fakeRow is one scripted fact_records row for ReadCarrySource.
type fakeRow struct {
	generationID  string
	ordinal       sql.NullInt64
	kind          string
	stableKey     string
	schemaVersion string
	observedAt    time.Time
	tombstone     bool
	payload       string
}

// fakeRows scripts a db.Rows cursor.
type fakeRows struct {
	rows    []fakeRow
	pos     int
	scanErr error
	iterErr error
}

func (r *fakeRows) Next() bool {
	if r.pos >= len(r.rows) {
		return false
	}
	r.pos++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.pos-1]
	*dest[0].(*string) = row.generationID
	*dest[1].(*sql.NullInt64) = row.ordinal
	*dest[2].(*sql.NullString) = sql.NullString{String: row.kind, Valid: true}
	*dest[3].(*sql.NullString) = sql.NullString{String: row.stableKey, Valid: true}
	*dest[4].(*sql.NullString) = sql.NullString{String: row.schemaVersion, Valid: true}
	*dest[10].(*sql.NullTime) = sql.NullTime{Time: row.observedAt, Valid: true}
	*dest[11].(*sql.NullBool) = sql.NullBool{Bool: row.tombstone, Valid: true}
	*dest[12].(*sql.NullString) = sql.NullString{String: row.payload, Valid: true}
	return nil
}

func (r *fakeRows) Err() error   { return r.iterErr }
func (r *fakeRows) Close() error { return nil }

type fakeQueryer struct {
	rows     *fakeRows
	queryErr error
}

func (q *fakeQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	return q.rows, nil
}

func fullQuery() awscarry.SourceQuery {
	return awscarry.SourceQuery{
		ScopeID: "scope", GenerationID: "gen-new", Selectors: awscarry.Selectors(),
		Slices:       []awscarry.Slice{{ServiceKind: "guardduty", Region: "us-east-1"}},
		GlobalRegion: awscarry.GlobalRegion,
	}
}

func readWith(t *testing.T, q *fakeQueryer) (awscarry.Source, error) {
	t.Helper()
	store, err := NewStore(q)
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	return store.ReadCarrySource(context.Background(), fullQuery())
}

func TestReadCarrySourceWrapsQueryError(t *testing.T) {
	t.Parallel()
	_, err := readWith(t, &fakeQueryer{queryErr: errSentinel})
	if !errors.Is(err, errSentinel) {
		t.Fatalf("error = %v, want it to wrap the query cause", err)
	}
}

func TestReadCarrySourceWrapsScanError(t *testing.T) {
	t.Parallel()
	rows := &fakeRows{rows: []fakeRow{{generationID: "gen-old"}}, scanErr: errSentinel}
	_, err := readWith(t, &fakeQueryer{rows: rows})
	if !errors.Is(err, errSentinel) {
		t.Fatalf("error = %v, want it to wrap the scan cause", err)
	}
}

func TestReadCarrySourceWrapsDecodeErrorWithFactIdentity(t *testing.T) {
	t.Parallel()
	rows := &fakeRows{rows: []fakeRow{{
		generationID: "gen-old", ordinal: sql.NullInt64{Int64: 1, Valid: true},
		kind: "aws_resource", stableKey: "arn:one", payload: "{not json",
	}}}
	_, err := readWith(t, &fakeQueryer{rows: rows})
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("error = %v, want it to wrap the JSON syntax cause", err)
	}
	if !strings.Contains(err.Error(), "aws_resource/arn:one") {
		t.Fatalf("error = %q, want the fact kind and stable key", err)
	}
}

func TestReadCarrySourceWrapsIterationError(t *testing.T) {
	t.Parallel()
	_, err := readWith(t, &fakeQueryer{rows: &fakeRows{iterErr: errSentinel}})
	if !errors.Is(err, errSentinel) {
		t.Fatalf("error = %v, want it to wrap the rows.Err cause", err)
	}
}

func TestReadCarrySourceMapsOrdinalToZeroBasedSliceIndex(t *testing.T) {
	t.Parallel()
	observed := time.Date(2026, 11, 30, 8, 0, 0, 0, time.FixedZone("x", 3600))
	rows := &fakeRows{rows: []fakeRow{
		{
			generationID: "gen-old", ordinal: sql.NullInt64{Int64: 3, Valid: true},
			kind: "aws_resource", stableKey: "arn:one", schemaVersion: "1.0.0",
			observedAt: observed, tombstone: true, payload: `{"size":12345678901234567}`,
		},
		{generationID: "gen-old", kind: "aws_resource", stableKey: "arn:unmatched", payload: "{}"},
	}}
	source, err := readWith(t, &fakeQueryer{rows: rows})
	if err != nil {
		t.Fatalf("ReadCarrySource() error = %v", err)
	}
	if source.GenerationID != "gen-old" || len(source.Facts) != 1 {
		t.Fatalf("source = %+v, want generation gen-old with the one matched fact", source)
	}
	fact := source.Facts[0]
	if fact.SliceIndex != 2 {
		t.Fatalf("SliceIndex = %d, want ordinal 3 mapped to index 2", fact.SliceIndex)
	}
	if fact.StableFactKey != "arn:one" || fact.SchemaVersion != "1.0.0" || !fact.IsTombstone {
		t.Fatalf("fact = %+v", fact)
	}
	if !fact.ObservedAt.Equal(observed) || fact.ObservedAt.Location() != time.UTC {
		t.Fatalf("ObservedAt = %v, want %v in UTC", fact.ObservedAt, observed)
	}
	if fact.Payload["size"] != json.Number("12345678901234567") {
		t.Fatalf("payload size = %#v, want the stored digits", fact.Payload["size"])
	}
}

type failingExec struct{ err error }

func (e failingExec) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, e.err
}

type failingResult struct{ err error }

func (failingResult) LastInsertId() (int64, error)   { return 0, nil }
func (r failingResult) RowsAffected() (int64, error) { return 0, r.err }

type resultExec struct{ result sql.Result }

func (e resultExec) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return e.result, nil
}

func TestVerifySourceWriterWrapsExecError(t *testing.T) {
	t.Parallel()
	store, _ := NewStore(&noQueryer{})
	err := store.VerifySourceWriter(verification())(context.Background(), failingExec{err: errSentinel})
	if !errors.Is(err, errSentinel) {
		t.Fatalf("error = %v, want it to wrap the exec cause", err)
	}
	if errors.Is(err, awscarry.ErrSourceChanged) {
		t.Fatalf("error = %v, an exec failure is not a source change", err)
	}
}

// TestRecordSourceChangedSkipsWhenCounterUnset proves a store carrying
// instruments without the carry-forward counter stays silent instead of
// recording: the second conjunct must stay a nil-guard, not an equality.
func TestRecordSourceChangedSkipsWhenCounterUnset(t *testing.T) {
	t.Parallel()
	store, _ := NewStore(&noQueryer{})
	store.Instruments = &telemetry.Instruments{}
	store.recordSourceChanged(context.Background(), verification())
}

func TestVerifySourceWriterWrapsRowsAffectedError(t *testing.T) {
	t.Parallel()
	store, _ := NewStore(&noQueryer{})
	err := store.VerifySourceWriter(verification())(context.Background(), resultExec{result: failingResult{err: errSentinel}})
	if !errors.Is(err, errSentinel) {
		t.Fatalf("error = %v, want it to wrap the rows-affected cause", err)
	}
	if errors.Is(err, awscarry.ErrSourceChanged) {
		t.Fatalf("error = %v, a rows-affected failure is not a source change", err)
	}
}
