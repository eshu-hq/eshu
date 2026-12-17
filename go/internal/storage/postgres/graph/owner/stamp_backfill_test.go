// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// TestCloudResourceStampBackfillerPagesStampsAndMarks pins the #12438
// one-time stamp backfill contract: marker probe first, uid keyset pages,
// one fact-PK-join stamp update per page, and the idempotent marker insert
// last with the stable key.
func TestCloudResourceStampBackfillerPagesStampsAndMarks(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}},              // marker probe: incomplete
		{Data: [][]any{{"uid-a"}, {"uid-b"}}}, // first (short) page
	}}
	now := time.Date(2026, time.December, 9, 12, 0, 0, 0, time.UTC)
	backfiller := ownerstore.CloudResourceStampBackfiller{
		DB:  database,
		Now: func() time.Time { return now },
	}
	result, err := backfiller.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.AlreadyComplete || result.Pages != 1 {
		t.Fatalf("result = %+v, want one fresh page", result)
	}
	if got, want := len(database.Execs), 2; got != want {
		t.Fatalf("exec calls = %d, want %d (stamp update + marker)", got, want)
	}
	stamp := database.Execs[0]
	for _, want := range []string{
		"fact.domain_family = 'cloud_infra'",
		"fact.fact_id = owner.winning_row->>'source_fact_id'",
		"owner.winning_row->>'generation_id' IS NULL",
		// The Go stamp writer (payloadcore.StampOwnerLiveness) trims the
		// scope and generation keys, so the backfill SQL must trim the
		// same way or the two producers write different stamps for the
		// same winning fact.
		"btrim(fact.scope_id",
		"btrim(fact.generation_id",
		"'source_is_tombstone', fact.is_tombstone",
		"'source_payload_appsync_key'",
	} {
		if !strings.Contains(stamp.Query, want) {
			t.Fatalf("stamp update missing %q:\n%s", want, stamp.Query)
		}
	}
	if got, want := stamp.Args[0], []string{"uid-a", "uid-b"}; len(got.([]string)) != len(want) {
		t.Fatalf("stamp page uids = %v, want %v", got, want)
	}
	mark := database.Execs[1]
	if !strings.Contains(mark.Query, "ON CONFLICT (backfill_key) DO NOTHING") {
		t.Fatalf("marker insert is not idempotent:\n%s", mark.Query)
	}
	if got, want := mark.Args[0], ownerstore.CloudResourceStampBackfillKey; got != want {
		t.Fatalf("marker key = %v, want %q", got, want)
	}
	if got, want := database.Queries[1].Args[0], ""; got != want {
		t.Fatalf("first page after-uid = %v, want empty", got)
	}
	// The marker-absent first pass walks every CloudResource owner row;
	// only marker-present repair passes narrow the page to unstamped rows.
	if strings.Contains(database.Queries[1].Query, "winning_row->>'generation_id' IS NULL") {
		t.Fatalf("first-pass page query narrowed to unstamped rows:\n%s", database.Queries[1].Query)
	}
}

// TestCloudResourceStampBackfillerSkipsWhenMarkerExists pins the steady
// state with no post-marker unstamped rows: a marker-present Run still
// executes the bounded stamp pass (marker probe + one empty keyset page),
// writes nothing, and skips only the marker insert.
func TestCloudResourceStampBackfillerSkipsWhenMarkerExists(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}}, // marker probe: complete
		{Data: [][]any{}},       // first page: no owner rows
	}}
	result, err := (ownerstore.CloudResourceStampBackfiller{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.AlreadyComplete || result.RowsStamped != 0 || len(database.Execs) != 0 {
		t.Fatalf("result = %+v execs = %d, want already-complete no-op", result, len(database.Execs))
	}
	if got, want := len(database.Queries), 2; got != want {
		t.Fatalf("queries = %d, want %d (probe + stamp pass page)", got, want)
	}
	if got, want := database.Queries[0].Args[0], ownerstore.CloudResourceStampBackfillKey; got != want {
		t.Fatalf("probe key = %v, want %q", got, want)
	}
	// A marker-present repair pass pages only rows still missing stamps,
	// so the periodic repair loop never fact-joins stamped rows.
	if !strings.Contains(database.Queries[1].Query, "winning_row->>'generation_id' IS NULL") {
		t.Fatalf("repair page query does not narrow to unstamped rows:\n%s", database.Queries[1].Query)
	}
}

// TestCloudResourceStampBackfillerStampsPostMarkerRows is the PROBE-P3
// regression: a winning row written without stamps after the marker (an old
// replica during rollout, or the graph seed) must be stamp-repaired by a
// later marker-present Run, which skips only the marker insert and logs the
// repaired count.
func TestCloudResourceStampBackfillerStampsPostMarkerRows(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}},              // marker probe: complete
		{Data: [][]any{{"uid-post-marker"}}}, // post-marker unstamped row
	}}
	var logs bytes.Buffer
	backfiller := ownerstore.CloudResourceStampBackfiller{
		DB:     database,
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	result, err := backfiller.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.AlreadyComplete || result.Pages != 1 || result.RowsStamped != 1 {
		t.Fatalf("result = %+v, want already-complete with 1 post-marker row stamped", result)
	}
	if got, want := len(database.Execs), 1; got != want {
		t.Fatalf("exec calls = %d, want %d (stamp update only, no marker insert)", got, want)
	}
	if strings.Contains(database.Execs[0].Query, "graph_node_owner_backfill_state") {
		t.Fatalf("marker-present run re-inserted the marker:\n%s", database.Execs[0].Query)
	}
	if !strings.Contains(database.Execs[0].Query, "owner.winning_row->>'generation_id' IS NULL") {
		t.Fatalf("stamp update lost its idempotent predicate:\n%s", database.Execs[0].Query)
	}
	for _, want := range []string{"post-marker", "rows_stamped", "1"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("post-marker repair log missing %q:\n%s", want, logs.String())
		}
	}
}

// stubRows is a db.Rows with injectable Scan and iteration errors, which
// fake.Rows cannot express (its Err is always nil and its Scan errors are
// anonymous). It yields one single-column value per row.
type stubRows struct {
	values  []any
	scanErr error
	iterErr error
	next    int
}

func (r *stubRows) Next() bool {
	if r.next >= len(r.values) {
		return false
	}
	r.next++
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if len(dest) != 1 || r.next == 0 {
		return fmt.Errorf("stubRows: Scan with %d destinations at row %d", len(dest), r.next)
	}
	switch d := dest[0].(type) {
	case *bool:
		*d = r.values[r.next-1].(bool)
	case *string:
		*d = r.values[r.next-1].(string)
	default:
		return fmt.Errorf("stubRows: unsupported destination %T", dest[0])
	}
	return nil
}

func (r *stubRows) Err() error   { return r.iterErr }
func (r *stubRows) Close() error { return nil }

// stubExecQueryer answers QueryContext from a FIFO of staged rows so a test
// can drive a full Run (probe, then page) with stubRows error injection.
// ExecContext always reports one row affected.
type stubExecQueryer struct {
	responses []db.Rows
}

func (q *stubExecQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if len(q.responses) == 0 {
		return nil, fmt.Errorf("stubExecQueryer: unexpected query: %s", query)
	}
	rows := q.responses[0]
	q.responses = q.responses[1:]
	return rows, nil
}

func (q *stubExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fake.Result{}, nil
}

type rowsAffectedErrorResult struct{ err error }

func (r rowsAffectedErrorResult) LastInsertId() (int64, error) { return 0, nil }
func (r rowsAffectedErrorResult) RowsAffected() (int64, error) { return 0, r.err }

// assertStampWrapped requires err to wrap sentinel (a %w chain, not a %v
// rendering) and to carry the operation context substring.
func assertStampWrapped(t *testing.T, err error, sentinel error, contextSubstring string) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want wrapped sentinel")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want it to wrap %v", err, sentinel)
	}
	if !strings.Contains(err.Error(), contextSubstring) {
		t.Fatalf("error = %q, want context %q", err.Error(), contextSubstring)
	}
}

// TestCloudResourceStampBackfillCompleteErrors pins every failure branch of
// the marker probe: each one must report incomplete and wrap the driver
// error with its operation context, because the summary reader fails the
// request on a probe error instead of guessing a query path.
func TestCloudResourceStampBackfillCompleteErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg boom")

	t.Run("nil queryer", func(t *testing.T) {
		t.Parallel()
		complete, err := ownerstore.CloudResourceStampBackfillComplete(context.Background(), nil)
		if complete {
			t.Fatal("complete = true, want false for nil queryer")
		}
		if err == nil || !strings.Contains(err.Error(), "queryer is required") {
			t.Fatalf("error = %v, want queryer-required error", err)
		}
	})

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}
		complete, err := ownerstore.CloudResourceStampBackfillComplete(context.Background(), database)
		if complete {
			t.Fatal("complete = true, want false on query error")
		}
		assertStampWrapped(t, err, sentinel, "check cloud resource stamp backfill completion")
	})

	t.Run("no rows is incomplete without error", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{}}}}
		complete, err := ownerstore.CloudResourceStampBackfillComplete(context.Background(), database)
		if err != nil {
			t.Fatalf("error = %v, want nil for an empty probe result", err)
		}
		if complete {
			t.Fatal("complete = true, want false when the probe returns no row")
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		database := &stubExecQueryer{responses: []db.Rows{
			&stubRows{values: []any{true}, scanErr: sentinel},
		}}
		complete, err := ownerstore.CloudResourceStampBackfillComplete(context.Background(), database)
		if complete {
			t.Fatal("complete = true, want false on scan error")
		}
		assertStampWrapped(t, err, sentinel, "scan cloud resource stamp backfill completion")
	})
}

// TestCloudResourceStampBackfillerRunErrors pins the wrapped failure of
// every Run stage after the marker probe (page read, page scan, page
// iteration, stamp exec, rows-affected count, marker insert): the
// background runner logs and retries on these, so each must keep its %w
// chain for classification and name its stage.
func TestCloudResourceStampBackfillerRunErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg boom")
	probeIncomplete := fake.Rows{Data: [][]any{{false}}}

	cases := map[string]struct {
		database    *fake.ExecQueryer
		stub        *stubExecQueryer
		wantContext string
	}{
		"page query": {
			database: &fake.ExecQueryer{QueryResponses: []fake.Rows{
				probeIncomplete, {FailWith: sentinel},
			}},
			wantContext: "page cloud resource owner uids after",
		},
		"page scan": {
			stub: &stubExecQueryer{responses: []db.Rows{
				&stubRows{values: []any{false}},
				&stubRows{values: []any{"uid-a"}, scanErr: sentinel},
			}},
			wantContext: "scan cloud resource owner uid",
		},
		"page iterate": {
			stub: &stubExecQueryer{responses: []db.Rows{
				&stubRows{values: []any{false}},
				&stubRows{values: []any{"uid-a"}, iterErr: sentinel},
			}},
			wantContext: "iterate cloud resource owner uids",
		},
		"stamp exec": {
			database: &fake.ExecQueryer{
				QueryResponses: []fake.Rows{probeIncomplete, {Data: [][]any{{"uid-a"}}}},
				ExecErrors:     []error{sentinel},
			},
			wantContext: "stamp cloud resource owner page after",
		},
		"rows affected": {
			database: &fake.ExecQueryer{
				QueryResponses: []fake.Rows{probeIncomplete, {Data: [][]any{{"uid-a"}}}},
				ExecResults:    []sql.Result{rowsAffectedErrorResult{err: sentinel}},
			},
			wantContext: "count stamped cloud resource owner rows",
		},
		"marker insert": {
			database: &fake.ExecQueryer{
				QueryResponses: []fake.Rows{probeIncomplete, {Data: [][]any{}}},
				ExecErrors:     []error{sentinel},
			},
			wantContext: "mark cloud resource stamp backfill complete",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var database db.ExecQueryer = tc.database
			if tc.stub != nil {
				database = tc.stub
			}
			backfiller := ownerstore.CloudResourceStampBackfiller{DB: database}
			_, err := backfiller.Run(context.Background())
			assertStampWrapped(t, err, sentinel, tc.wantContext)
		})
	}
}
