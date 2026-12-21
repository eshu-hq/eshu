// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

func TestCloudResourceAttributesBackfillerExtractsAllowlistAndStripsSecrets(t *testing.T) {
	t.Parallel()

	lambdaRaw := []byte(`{
		"runtime": "nodejs26.x",
		"package_type": "Zip",
		"vpc_config": {"vpc_id": "vpc-123"},
		"environment": {"SECRET_KEY": "do-not-persist"},
		"tags": {"owner": "team"},
		"role_arn": "arn:aws:iam::123:role/exec"
	}`)
	rdsRaw := []byte(`{
		"engine": "postgres",
		"engine_version": "16.4",
		"multi_az": true,
		"master_password": "secret"
	}`)
	nonAllowlistedOnly := []byte(`{"environment": {"TOKEN": "abc"}, "tags": {"a": "b"}}`)

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}}, // marker probe: incomplete
		{Data: [][]any{
			{"uid-lambda", "aws_lambda_function", "fact-1", lambdaRaw},
			{"uid-rds", "aws_rds_db_instance", "fact-2", rdsRaw},
			{"uid-empty", "aws_lambda_function", "fact-3", nonAllowlistedOnly},
		}},
	}}
	now := time.Date(2026, time.December, 18, 4, 0, 0, 0, time.UTC)
	backfiller := ownerstore.CloudResourceAttributesBackfiller{
		DB:  database,
		Now: func() time.Time { return now },
	}
	res, err := backfiller.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.AlreadyComplete || res.Pages != 1 {
		t.Fatalf("result = %+v, want 1 fresh page", res)
	}
	if got, want := len(database.Execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d (update + marker)", got, want)
	}

	upd := database.Execs[0]
	for _, want := range []string{
		"UPDATE graph_node_owner AS owner",
		"jsonb_build_object('attributes', batch.attrs)",
		"owner.winning_row->>'source_fact_id' = batch.source_fact_id",
		"NOT (owner.winning_row ? 'attributes')",
	} {
		if !strings.Contains(upd.Query, want) {
			t.Fatalf("update SQL missing %q:\n%s", want, upd.Query)
		}
	}
	uids := upd.Args[0].([]string)
	factIDs := upd.Args[1].([]string)
	attrsJSON := upd.Args[2].([]string)
	if !reflect.DeepEqual(uids, []string{"uid-lambda", "uid-rds"}) {
		t.Fatalf("updated uids = %v, want [uid-lambda uid-rds] (uid-empty skipped)", uids)
	}
	if !reflect.DeepEqual(factIDs, []string{"fact-1", "fact-2"}) {
		t.Fatalf("updated factIDs = %v, want [fact-1 fact-2]", factIDs)
	}

	var lambdaGot map[string]any
	if err := json.Unmarshal([]byte(attrsJSON[0]), &lambdaGot); err != nil {
		t.Fatalf("unmarshal lambda attrs: %v", err)
	}
	wantLambda := map[string]any{"runtime": "nodejs26.x", "package_type": "Zip", "vpc_id": "vpc-123"}
	if !reflect.DeepEqual(lambdaGot, wantLambda) {
		t.Fatalf("lambda attrs = %#v, want %#v", lambdaGot, wantLambda)
	}
	if strings.Contains(attrsJSON[0], "SECRET_KEY") || strings.Contains(attrsJSON[0], "tags") || strings.Contains(attrsJSON[0], "role_arn") {
		t.Fatalf("lambda attrs leaked secret/tag/role: %s", attrsJSON[0])
	}

	var rdsGot map[string]any
	if err := json.Unmarshal([]byte(attrsJSON[1]), &rdsGot); err != nil {
		t.Fatalf("unmarshal rds attrs: %v", err)
	}
	wantRDS := map[string]any{"engine": "postgres", "engine_version": "16.4", "multi_az": true}
	if !reflect.DeepEqual(rdsGot, wantRDS) {
		t.Fatalf("rds attrs = %#v, want %#v", rdsGot, wantRDS)
	}

	mark := database.Execs[1]
	if !strings.Contains(mark.Query, "ON CONFLICT (backfill_key) DO NOTHING") {
		t.Fatalf("marker insert is not idempotent:\n%s", mark.Query)
	}
	if got, want := mark.Args[0], ownerstore.CloudResourceAttributesBackfillKey; got != want {
		t.Fatalf("marker key = %v, want %q", got, want)
	}
}

func TestCloudResourceAttributesBackfillerSkipsMarkerWhenAlreadyComplete(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}}, // marker already present
		{Data: nil},             // no missing rows
	}}
	res, err := (ownerstore.CloudResourceAttributesBackfiller{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !res.AlreadyComplete || res.Pages != 0 || res.RowsUpdated != 0 {
		t.Fatalf("result = %+v, want AlreadyComplete with 0 pages/updates", res)
	}
	if len(database.Execs) != 0 {
		t.Fatalf("exec count = %d, want 0 when already complete and nothing missing", len(database.Execs))
	}
}

func TestCloudResourceAttributesBackfillCompleteErrorsOnNilQueryer(t *testing.T) {
	t.Parallel()

	complete, err := ownerstore.CloudResourceAttributesBackfillComplete(context.Background(), nil)
	if complete {
		t.Fatal("complete = true, want false for nil queryer")
	}
	if err == nil || !strings.Contains(err.Error(), "queryer is required") {
		t.Fatalf("error = %v, want queryer-required error", err)
	}
	if _, err := (ownerstore.CloudResourceAttributesBackfiller{}).Run(context.Background()); err == nil {
		t.Fatal("expected error for nil DB")
	}
}

type stubAttrsCandidateRows struct {
	rows    [][]any
	scanErr error
	iterErr error
	next    int
}

func (r *stubAttrsCandidateRows) Next() bool {
	if r.next >= len(r.rows) {
		return false
	}
	r.next++
	return true
}

func (r *stubAttrsCandidateRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.next-1]
	if len(dest) != len(row) {
		return fmt.Errorf("stubAttrsCandidateRows: got %d dests for %d cols", len(dest), len(row))
	}
	*dest[0].(*string) = row[0].(string)
	*dest[1].(*string) = row[1].(string)
	*dest[2].(*string) = row[2].(string)
	*dest[3].(*[]byte) = row[3].([]byte)
	return nil
}

func (r *stubAttrsCandidateRows) Err() error   { return r.iterErr }
func (r *stubAttrsCandidateRows) Close() error { return nil }

func TestCloudResourceAttributesBackfillCompleteErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg boom")

	t.Run("query error wraps and returns false", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}
		complete, err := ownerstore.CloudResourceAttributesBackfillComplete(context.Background(), database)
		if complete {
			t.Fatal("complete = true, want false on query error")
		}
		assertAttrsWrapped(t, err, sentinel, "check cloud resource attributes backfill completion")
	})

	t.Run("no rows is incomplete without error", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{}}}}
		complete, err := ownerstore.CloudResourceAttributesBackfillComplete(context.Background(), database)
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if complete {
			t.Fatal("complete = true, want false when probe returns no rows")
		}
	})

	t.Run("no rows with rows.Err returns false and error", func(t *testing.T) {
		t.Parallel()
		database := &stubExecQueryer{responses: []db.Rows{
			&stubRows{iterErr: sentinel},
		}}
		complete, err := ownerstore.CloudResourceAttributesBackfillComplete(context.Background(), database)
		if complete {
			t.Fatal("complete = true, want false on rows.Err")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("error = %v, want %v", err, sentinel)
		}
	})

	t.Run("scan error wraps and returns false", func(t *testing.T) {
		t.Parallel()
		database := &stubExecQueryer{responses: []db.Rows{
			&stubRows{values: []any{true}, scanErr: sentinel},
		}}
		complete, err := ownerstore.CloudResourceAttributesBackfillComplete(context.Background(), database)
		if complete {
			t.Fatal("complete = true, want false on scan error")
		}
		assertAttrsWrapped(t, err, sentinel, "scan cloud resource attributes backfill completion")
	})
}

func TestCloudResourceAttributesBackfillerPostMarkerRepairLogsOnlyWhenUpdated(t *testing.T) {
	t.Parallel()

	t.Run("repairs post-marker row and logs", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{true}}},
			{Data: [][]any{{"uid-post", "aws_lambda_function", "fact-post", []byte(`{"runtime":"nodejs26.x"}`)}}},
		}}
		var logs bytes.Buffer
		res, err := (ownerstore.CloudResourceAttributesBackfiller{
			DB:     database,
			Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}).Run(context.Background())
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if !res.AlreadyComplete || res.Pages != 1 || res.RowsUpdated != 1 {
			t.Fatalf("result = %+v, want AlreadyComplete with 1 updated row", res)
		}
		if len(database.Execs) != 1 || strings.Contains(database.Execs[0].Query, "graph_node_owner_backfill_state") {
			t.Fatalf("unexpected execs = %+v", database.Execs)
		}
		if !strings.Contains(logs.String(), "cloud_resource_owner.attrs_backfill.post_marker_repair") {
			t.Fatalf("expected post_marker_repair log, got:\n%s", logs.String())
		}
	})

	t.Run("zero post-marker updates emits no repair log", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{true}}},
			{Data: nil},
		}}
		var logs bytes.Buffer
		res, err := (ownerstore.CloudResourceAttributesBackfiller{
			DB:     database,
			Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}).Run(context.Background())
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if !res.AlreadyComplete || res.RowsUpdated != 0 {
			t.Fatalf("result = %+v, want 0 updated rows", res)
		}
		if strings.Contains(logs.String(), "post_marker_repair") {
			t.Fatalf("unexpected repair log when 0 rows updated:\n%s", logs.String())
		}
	})
}

func TestCloudResourceAttributesBackfillerSkipsInvalidCandidates(t *testing.T) {
	t.Parallel()

	validRaw := []byte(`{"runtime":"nodejs26.x"}`)
	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}},
		{Data: [][]any{
			{"uid-empty-attrs", "aws_lambda_function", "fact-1", []byte{}},
			{"   ", "aws_lambda_function", "fact-2", validRaw},
			{"uid-blank-fact", "aws_lambda_function", "   ", validRaw},
			{"uid-bad-json", "aws_lambda_function", "fact-4", []byte(`{bad`)},
			{"uid-valid", "aws_lambda_function", "fact-5", validRaw},
		}},
	}}
	res, err := (ownerstore.CloudResourceAttributesBackfiller{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Pages != 1 || len(database.Execs) != 2 {
		t.Fatalf("result=%+v execs=%d, want 1 page and 2 execs", res, len(database.Execs))
	}
	if got := database.Execs[0].Args[0].([]string); !reflect.DeepEqual(got, []string{"uid-valid"}) {
		t.Fatalf("updated uids = %v, want [uid-valid]", got)
	}
}

func TestCloudResourceAttributesBackfillerRunErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg boom")
	probeIncomplete := fake.Rows{Data: [][]any{{false}}}
	validRow := []any{"uid-a", "aws_lambda_function", "fact-a", []byte(`{"runtime":"nodejs26.x"}`)}

	cases := map[string]struct {
		database    *fake.ExecQueryer
		stub        *stubExecQueryer
		wantContext string
	}{
		"page query": {
			database: &fake.ExecQueryer{QueryResponses: []fake.Rows{
				probeIncomplete, {FailWith: sentinel},
			}},
			wantContext: "page cloud resource owner attributes candidates after",
		},
		"page scan": {
			stub: &stubExecQueryer{responses: []db.Rows{
				&stubRows{values: []any{false}},
				&stubAttrsCandidateRows{rows: [][]any{validRow}, scanErr: sentinel},
			}},
			wantContext: "scan cloud resource owner attributes candidate",
		},
		"page iterate": {
			stub: &stubExecQueryer{responses: []db.Rows{
				&stubRows{values: []any{false}},
				&stubAttrsCandidateRows{rows: [][]any{validRow}, iterErr: sentinel},
			}},
			wantContext: "iterate cloud resource owner attributes candidates",
		},
		"update exec": {
			database: &fake.ExecQueryer{
				QueryResponses: []fake.Rows{probeIncomplete, {Data: [][]any{validRow}}},
				ExecErrors:     []error{sentinel},
			},
			wantContext: "update cloud resource owner attributes page after",
		},
		"rows affected": {
			database: &fake.ExecQueryer{
				QueryResponses: []fake.Rows{probeIncomplete, {Data: [][]any{validRow}}},
				ExecResults:    []sql.Result{rowsAffectedErrorResult{err: sentinel}},
			},
			wantContext: "count updated cloud resource owner attributes rows",
		},
		"marker insert": {
			database: &fake.ExecQueryer{
				QueryResponses: []fake.Rows{probeIncomplete, {Data: [][]any{}}},
				ExecErrors:     []error{sentinel},
			},
			wantContext: "mark cloud resource attributes backfill complete",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var database db.ExecQueryer = tc.database
			if tc.stub != nil {
				database = tc.stub
			}
			_, err := (ownerstore.CloudResourceAttributesBackfiller{DB: database}).Run(context.Background())
			assertAttrsWrapped(t, err, sentinel, tc.wantContext)
		})
	}
}

func assertAttrsWrapped(t *testing.T, err error, sentinel error, contextSubstring string) {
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
