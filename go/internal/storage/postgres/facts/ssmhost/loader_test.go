// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordedQuery struct {
	sql         string
	args        []any
	execMode    pgx.QueryExecMode
	hasExecMode bool
}

type fakeRowData struct {
	factID         string
	scopeID        string
	generationID   string
	factKind       string
	stableFactKey  string
	schemaVersion  string
	collectorKind  string
	fencingToken   int64
	confidence     string
	sourceSystem   string
	sourceFactKey  string
	sourceURI      string
	sourceRecordID string
	observedAt     time.Time
	isTombstone    bool
	payloadJSON    []byte
}

type fakeRows struct {
	rows   []fakeRowData
	idx    int
	err    error
	closed bool
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	values := []any{
		row.factID,
		row.scopeID,
		row.generationID,
		row.factKind,
		row.stableFactKey,
		row.schemaVersion,
		row.collectorKind,
		row.fencingToken,
		row.confidence,
		row.sourceSystem,
		row.sourceFactKey,
		row.sourceURI,
		row.sourceRecordID,
		row.observedAt,
		row.isTombstone,
		row.payloadJSON,
	}
	if len(dest) != len(values) {
		return errors.New("unexpected scan column count")
	}
	for i, d := range dest {
		switch target := d.(type) {
		case *string:
			*target = values[i].(string)
		case *int64:
			*target = values[i].(int64)
		case *bool:
			*target = values[i].(bool)
		case *time.Time:
			*target = values[i].(time.Time)
		case *[]byte:
			src := values[i].([]byte)
			cp := make([]byte, len(src))
			copy(cp, src)
			*target = cp
		default:
			return errors.New("unsupported scan destination type")
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.err }
func (r *fakeRows) Close() error { r.closed = true; return nil }

type fakeQueryExecutor struct {
	queries    []recordedQuery
	handler    func(call int, query string, args []any) (db.Rows, error)
	committed  int
	rolledBack int
}

func (f *fakeQueryExecutor) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	rec := recordedQuery{sql: query, args: args}
	if len(args) > 0 {
		if mode, ok := args[0].(pgx.QueryExecMode); ok {
			rec.execMode = mode
			rec.hasExecMode = true
			rec.args = args[1:]
		}
	}
	f.queries = append(f.queries, rec)
	if f.handler == nil {
		return &fakeRows{}, nil
	}
	return f.handler(len(f.queries)-1, query, rec.args)
}

func (f *fakeQueryExecutor) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (f *fakeQueryExecutor) QueryRowContext(context.Context, string, ...any) db.Row {
	return nil
}

func (f *fakeQueryExecutor) Commit() error {
	f.committed++
	return nil
}

func (f *fakeQueryExecutor) Rollback() error {
	f.rolledBack++
	return nil
}

type fakeRepeatableReadBeginner struct {
	*fakeQueryExecutor
	beginCalls int
}

func (b *fakeRepeatableReadBeginner) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	b.beginCalls++
	return b.fakeQueryExecutor, nil
}

type fakeReadSnapshotBeginner struct {
	*fakeQueryExecutor
	beginCalls int
}

func (b *fakeReadSnapshotBeginner) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	b.beginCalls++
	return b.fakeQueryExecutor, nil
}

func mustFakeRow(t *testing.T, factID, factKind string, payload map[string]any) fakeRowData {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return fakeRowData{
		factID:         factID,
		scopeID:        "scope-aws-1",
		generationID:   "gen-2",
		factKind:       factKind,
		stableFactKey:  factKind + "/" + factID,
		schemaVersion:  cloud.SSMHostSchemaVersionV1,
		collectorKind:  "collector-aws-cloud",
		fencingToken:   42,
		confidence:     "authoritative",
		sourceSystem:   "aws-ssm",
		sourceFactKey:  "src-" + factID,
		sourceURI:      "https://example.invalid/" + factID,
		sourceRecordID: "rec-" + factID,
		observedAt:     time.Date(2026, 10, 29, 22, 33, 2, 0, time.UTC),
		isTombstone:    false,
		payloadJSON:    raw,
	}
}

func TestNewLoaderAndFailClosedGuards(t *testing.T) {
	t.Parallel()

	if _, err := NewLoader(nil); err == nil {
		t.Fatal("NewLoader(nil) succeeded, want error")
	}

	exec := &fakeQueryExecutor{}
	loader, err := NewLoader(exec)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	ctx := context.Background()

	if envs, truncated, err := loader.ListSSMHostFactEnvelopes(ctx, []string{"", "  "}, 10); err != nil || truncated || envs != nil {
		t.Fatalf("empty instanceIDs = (%v, %v, %v), want (nil, false, nil)", envs, truncated, err)
	}
	if envs, truncated, err := loader.ListSSMHostApplicationFactEnvelopes(ctx, nil, []string{"  "}, 10); err != nil || truncated || envs != nil {
		t.Fatalf("empty package filter = (%v, %v, %v), want (nil, false, nil)", envs, truncated, err)
	}
	if envs, truncated, err := loader.ListActiveSSMHostEnvelopesByHosts(ctx, []cloud.SSMHostTuple{{Partition: "aws", InstanceID: ""}}, 10); err != nil || truncated || envs != nil {
		t.Fatalf("empty hosts = (%v, %v, %v), want (nil, false, nil)", envs, truncated, err)
	}
	if len(exec.queries) != 0 {
		t.Fatalf("expected zero DB queries for empty selectors, got %d", len(exec.queries))
	}

	if _, _, err := loader.ListSSMHostFactEnvelopes(ctx, []string{"i-1"}, -1); err == nil {
		t.Fatal("negative limit succeeded, want error")
	}
	if _, _, err := loader.ListActiveHostFactEnvelopes(ctx, Filter{}); err == nil {
		t.Fatal("empty Filter without AllowAll succeeded, want error")
	}
	if _, _, err := loader.ListActiveHostFactEnvelopes(ctx, Filter{
		InstanceIDs: []string{"i-1"},
		FactKinds:   []string{"container_image_identity"},
	}); err == nil {
		t.Fatal("non-SSM FactKinds succeeded, want error")
	}
}

func TestListSSMHostFactEnvelopesRepeatableReadAndCursorPagination(t *testing.T) {
	t.Parallel()

	row1 := mustFakeRow(t, "fact-1", cloud.SSMHostApplicationFactKind, map[string]any{
		"instance_id": "i-0abc", "name": "openssl",
	})
	row2 := mustFakeRow(t, "fact-2", cloud.SSMHostApplicationFactKind, map[string]any{
		"instance_id": "i-0abc", "name": "curl",
	})
	row3 := mustFakeRow(t, "fact-3", cloud.SSMHostPlatformFactKind, map[string]any{
		"instance_id": "i-0abc", "platform_name": "AmazonLinux",
	})

	exec := &fakeQueryExecutor{
		handler: func(call int, query string, args []any) (db.Rows, error) {
			switch call {
			case 0:
				return &fakeRows{rows: []fakeRowData{row1, row2}}, nil
			case 1:
				return &fakeRows{rows: []fakeRowData{row3}}, nil
			default:
				return nil, errors.New("unexpected extra page query")
			}
		},
	}
	beginner := &fakeRepeatableReadBeginner{fakeQueryExecutor: exec}
	loader, err := NewLoader(beginner)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	loader.pageSize = 2

	envs, truncated, err := loader.ListSSMHostFactEnvelopes(context.Background(), []string{" i-0abc ", "i-0abc"}, 0)
	if err != nil {
		t.Fatalf("ListSSMHostFactEnvelopes: %v", err)
	}
	if truncated {
		t.Fatal("truncated = true, want false")
	}
	if beginner.beginCalls != 1 || exec.committed != 1 {
		t.Fatalf("begin=%d commit=%d, want 1 and 1", beginner.beginCalls, exec.committed)
	}
	if len(envs) != 3 {
		t.Fatalf("len(envs) = %d, want 3", len(envs))
	}
	if envs[0].FactID != "fact-1" || envs[1].FactID != "fact-2" || envs[2].FactID != "fact-3" {
		t.Fatalf("unexpected fact IDs: %+v", envs)
	}
	if envs[0].SourceRef.ScopeID != "scope-aws-1" || envs[0].SourceRef.GenerationID != "gen-2" {
		t.Fatalf("SourceRef scope/gen = (%q, %q), want (scope-aws-1, gen-2)", envs[0].SourceRef.ScopeID, envs[0].SourceRef.GenerationID)
	}
	if envs[0].Payload["name"] != "openssl" {
		t.Fatalf("Payload[name] = %v, want openssl", envs[0].Payload["name"])
	}

	if len(exec.queries) != 2 {
		t.Fatalf("len(queries) = %d, want 2", len(exec.queries))
	}
	firstSQL := exec.queries[0].sql
	for _, wantClause := range []string{
		"WITH candidate AS MATERIALIZED",
		"INNER JOIN ingestion_scopes scope",
		"scope.active_generation_id = pair.generation_id",
		"INNER JOIN scope_generations generation",
		"generation.status = 'active'",
		"fact.is_tombstone = FALSE",
		"fact.fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')",
		"fact.payload->>'instance_id' = ANY($1)",
		"ORDER BY candidate.fact_id ASC",
		"LIMIT $2",
	} {
		if !strings.Contains(firstSQL, wantClause) {
			t.Fatalf("first page SQL missing %q:\n%s", wantClause, firstSQL)
		}
	}
	if !exec.queries[0].hasExecMode || exec.queries[0].execMode != pgx.QueryExecModeCacheDescribe {
		t.Fatalf("exec mode = (%v, %v), want QueryExecModeCacheDescribe", exec.queries[0].execMode, exec.queries[0].hasExecMode)
	}
	if strings.Contains(firstSQL, "fact.fact_id >") {
		t.Fatalf("first page SQL must not contain cursor predicate:\n%s", firstSQL)
	}
	if !strings.Contains(exec.queries[1].sql, "fact.fact_id > $2") {
		t.Fatalf("second page SQL missing direct cursor predicate:\n%s", exec.queries[1].sql)
	}
	if exec.queries[1].args[1] != "fact-2" {
		t.Fatalf("second page cursor arg = %v, want fact-2", exec.queries[1].args[1])
	}
}

func TestListSSMHostFactEnvelopesLimitTruncationAndSnapshotBeginner(t *testing.T) {
	t.Parallel()

	row1 := mustFakeRow(t, "fact-1", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row2 := mustFakeRow(t, "fact-2", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row3 := mustFakeRow(t, "fact-3", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})

	exec := &fakeQueryExecutor{
		handler: func(_ int, _ string, args []any) (db.Rows, error) {
			if gotLimit, ok := args[len(args)-1].(int); !ok || gotLimit != 3 {
				return nil, errors.New("expected limit+1 (3) query limit")
			}
			return &fakeRows{rows: []fakeRowData{row1, row2, row3}}, nil
		},
	}
	snap := &fakeReadSnapshotBeginner{fakeQueryExecutor: exec}
	loader, err := NewLoader(snap)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	loader.pageSize = 10

	envs, truncated, err := loader.ListSSMHostFactEnvelopes(context.Background(), []string{"i-1"}, 2)
	if err != nil {
		t.Fatalf("ListSSMHostFactEnvelopes: %v", err)
	}
	if !truncated {
		t.Fatal("truncated = false, want true")
	}
	if len(envs) != 2 {
		t.Fatalf("len(envs) = %d, want 2", len(envs))
	}
	if snap.beginCalls != 1 || exec.committed != 1 {
		t.Fatalf("snapshot begin=%d commit=%d, want 1 and 1", snap.beginCalls, exec.committed)
	}
}

func TestLoaderCursorStallAndRollbackOnError(t *testing.T) {
	t.Parallel()

	row1 := mustFakeRow(t, "fact-1", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	exec := &fakeQueryExecutor{
		handler: func(_ int, _ string, _ []any) (db.Rows, error) {
			return &fakeRows{rows: []fakeRowData{row1}}, nil
		},
	}
	beginner := &fakeRepeatableReadBeginner{fakeQueryExecutor: exec}
	loader, err := NewLoader(beginner)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	loader.pageSize = 1

	if _, _, err := loader.ListSSMHostFactEnvelopes(context.Background(), []string{"i-1"}, 0); err == nil {
		t.Fatal("stalled cursor succeeded, want error")
	}
	if exec.committed != 0 || exec.rolledBack != 1 {
		t.Fatalf("commit=%d rollback=%d, want 0 and 1", exec.committed, exec.rolledBack)
	}
}

func TestListApplicationAndHostTupleQueries(t *testing.T) {
	t.Parallel()

	exec := &fakeQueryExecutor{
		handler: func(_ int, _ string, _ []any) (db.Rows, error) {
			return &fakeRows{}, nil
		},
	}
	loader, err := NewLoader(exec)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}

	if _, _, err := loader.ListSSMHostApplicationFactEnvelopes(
		context.Background(),
		[]string{" openssl-libs "},
		[]string{"openssl", "openssl"},
		100,
	); err != nil {
		t.Fatalf("ListSSMHostApplicationFactEnvelopes: %v", err)
	}
	appSQL := exec.queries[0].sql
	for _, want := range []string{
		"fact.fact_kind = 'aws_ssm_host_application'",
		"fact.payload->>'package_id' = ANY($1)",
		"fact.payload->>'name' = ANY($2)",
	} {
		if !strings.Contains(appSQL, want) {
			t.Fatalf("application SQL missing %q:\n%s", want, appSQL)
		}
	}
	if strings.Contains(appSQL, "fact.fact_kind = ANY") {
		t.Fatalf("application SQL must use constant literal fact_kind, not ANY($1):\n%s", appSQL)
	}

	if _, _, err := loader.ListActiveApplicationFactEnvelopes(context.Background(), PackageFilter{
		Names:                []string{" OpenSSL ", "openssl"},
		CaseInsensitiveNames: true,
		Limit:                50,
	}); err != nil {
		t.Fatalf("ListActiveApplicationFactEnvelopes case-insensitive: %v", err)
	}
	ciSQL := exec.queries[1].sql
	if !strings.Contains(ciSQL, "LOWER(COALESCE(fact.payload->>'name', '')) = ANY($1)") {
		t.Fatalf("case-insensitive SQL mismatch:\n%s", ciSQL)
	}
	argVal, err := exec.queries[1].args[0].(driver.Valuer).Value()
	if err != nil {
		t.Fatalf("driver value: %v", err)
	}
	if got := argVal.(string); got != "{\"openssl\"}" {
		t.Fatalf("lowercased deduped names array = %q, want {\"openssl\"}", got)
	}

	hosts := []cloud.SSMHostTuple{
		{Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-same"},
		{Partition: "aws", AccountID: "222222222222", Region: "us-west-2", InstanceID: "i-same"},
		{Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-same"},
	}
	if _, _, err := loader.ListActiveSSMHostEnvelopesByHosts(context.Background(), hosts, 50); err != nil {
		t.Fatalf("ListActiveSSMHostEnvelopesByHosts: %v", err)
	}
	hostSQL := exec.queries[2].sql
	for _, want := range []string{
		"fact.fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')",
		"fact.payload->>'instance_id' = ANY($1)",
		"UNNEST($2::text[], $3::text[], $4::text[], $5::text[])",
	} {
		if !strings.Contains(hostSQL, want) {
			t.Fatalf("host tuple SQL missing %q:\n%s", want, hostSQL)
		}
	}
	accounts := exec.queries[2].args[2].(array.StringArray)
	if len(accounts) != 2 {
		t.Fatalf("deduped host count = %d, want 2", len(accounts))
	}

	if _, _, err := loader.ListActiveApplicationFactEnvelopes(context.Background(), PackageFilter{
		Names:        []string{"tomcat"},
		NamePrefixes: []string{"Apache_Tomcat-", "100%"},
		Limit:        50,
	}); err != nil {
		t.Fatalf("ListActiveApplicationFactEnvelopes with NamePrefixes: %v", err)
	}
	prefQuery := exec.queries[3]
	for _, want := range []string{
		"LOWER(COALESCE(fact.payload->>'name', '')) LIKE $2 ESCAPE '\\'",
		"LOWER(COALESCE(fact.payload->>'name', '')) LIKE $3 ESCAPE '\\'",
	} {
		if !strings.Contains(prefQuery.sql, want) {
			t.Fatalf("prefix SQL missing explicit LIKE ESCAPE predicate %q:\n%s", want, prefQuery.sql)
		}
	}
	if strings.Contains(prefQuery.sql, "UNNEST(") {
		t.Fatalf("prefix SQL must not use UNNEST(prefix patterns):\n%s", prefQuery.sql)
	}
	if prefQuery.args[1] != "100\\%%" || prefQuery.args[2] != "apache\\_tomcat-%" {
		t.Fatalf("escaped NamePrefixes args = (%v, %v), want (100\\%%, apache\\_tomcat-%%)", prefQuery.args[1], prefQuery.args[2])
	}
}

func TestListSSMHostFactEnvelopesExactPageBoundaryLimit(t *testing.T) {
	t.Parallel()

	row1 := mustFakeRow(t, "fact-1", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row2 := mustFakeRow(t, "fact-2", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row3 := mustFakeRow(t, "fact-3", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})

	t.Run("exact fit without extra row", func(t *testing.T) {
		t.Parallel()
		exec := &fakeQueryExecutor{
			handler: func(call int, _ string, _ []any) (db.Rows, error) {
				if call == 0 {
					return &fakeRows{rows: []fakeRowData{row1, row2}}, nil
				}
				return &fakeRows{}, nil
			},
		}
		loader, err := NewLoader(exec)
		if err != nil {
			t.Fatalf("NewLoader: %v", err)
		}
		loader.pageSize = 2
		envs, truncated, err := loader.ListSSMHostFactEnvelopes(context.Background(), []string{"i-1"}, 2)
		if err != nil || truncated || len(envs) != 2 {
			t.Fatalf("got (len=%d, truncated=%v, err=%v), want (2, false, nil)", len(envs), truncated, err)
		}
	})

	t.Run("exact page boundary with third row triggers truncation", func(t *testing.T) {
		t.Parallel()
		exec := &fakeQueryExecutor{
			handler: func(call int, _ string, _ []any) (db.Rows, error) {
				if call == 0 {
					return &fakeRows{rows: []fakeRowData{row1, row2}}, nil
				}
				return &fakeRows{rows: []fakeRowData{row3}}, nil
			},
		}
		loader, err := NewLoader(exec)
		if err != nil {
			t.Fatalf("NewLoader: %v", err)
		}
		loader.pageSize = 2
		envs, truncated, err := loader.ListSSMHostFactEnvelopes(context.Background(), []string{"i-1"}, 2)
		if err != nil || !truncated || len(envs) != 2 {
			t.Fatalf("got (len=%d, truncated=%v, err=%v), want (2, true, nil)", len(envs), truncated, err)
		}
	})
}
