// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/content"
	contentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/content"
)

func TestPostgresContentWriterUpsertsFileAndEntityRowsAndDeletesTombstones(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC)
	database := &recordingExecQueryer{}
	writer := contentstore.NewContentWriter(database)
	writer.Now = func() time.Time { return now }

	result, err := writer.Write(context.Background(), content.Materialization{
		RepoID:       "repository:r_test",
		ScopeID:      "scope-123",
		GenerationID: "generation-456",
		SourceSystem: "git",
		Records: []content.Record{
			{
				Path:   "schema.sql",
				Body:   "CREATE TABLE users (\n  id BIGINT\n);\n",
				Digest: "digest-1",
				Metadata: map[string]string{
					"language":         "sql",
					"artifact_type":    "schema",
					"template_dialect": "ansi",
					"iac_relevant":     "true",
					"commit_sha":       "abc123",
				},
			},
			{
				Path:    "old.sql",
				Deleted: true,
			},
		},
		Entities: []content.EntityRecord{
			{
				EntityID:        "content-entity:e_ab12cd34ef56",
				Path:            "schema.sql",
				EntityType:      "SqlTable",
				EntityName:      "public.users",
				StartLine:       10,
				EndLine:         20,
				StartByte:       intPtr(128),
				EndByte:         intPtr(256),
				Language:        "sql",
				ArtifactType:    "schema",
				TemplateDialect: "ansi",
				IACRelevant:     boolPtr(true),
				SourceCache:     "create table public.users",
				Metadata: map[string]any{
					"docstring":  "Primary table.",
					"decorators": []string{"@tracked"},
				},
			},
			{
				EntityID:   "content-entity:e_old",
				Path:       "old.sql",
				EntityType: "SqlTable",
				EntityName: "public.old_users",
				StartLine:  1,
				EndLine:    1,
				Deleted:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	if got, want := result.RecordCount, 2; got != want {
		t.Fatalf("Write().RecordCount = %d, want %d", got, want)
	}
	if got, want := result.EntityCount, 2; got != want {
		t.Fatalf("Write().EntityCount = %d, want %d", got, want)
	}
	if got, want := result.DeletedCount, 2; got != want {
		t.Fatalf("Write().DeletedCount = %d, want %d", got, want)
	}
	// 7 batched statements plus the #5329 stale-entity reap DELETE that runs
	// after the entity insert for every path with a fresh entity this call
	// (here, schema.sql), plus the two #6835 fingerprint side-table reaps
	// that always run after the entity reap so tombstoned entities never
	// leave orphan fingerprint rows (no fp upsert here: no fixture entity
	// carries fingerprint metadata), plus the two withdrawn converges for
	// those keyless entities. The #7230 fingerprint side-table reap runs
	// after the entity reap as two stale-id reads (asserted below); the fake
	// reports nothing stale, so it issues no delete.
	// The fixture tombstones one entity, so the derive runs two transactions:
	// lock + delete by entity_id, then lock + delete + insert for the paths.
	if got, want := len(database.txExecs), 5; got != want {
		t.Fatalf("infra inventory derive statements = %d, want id lock+delete then path lock+delete+insert", got)
	}
	if got, want := len(database.execs), 11; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	// Batched order: file deletes first, then file reference cleanup and
	// upsert batch, then entity deletes, then entity upsert batch, then the
	// withdrawn fingerprint converges (scoped, ANY()) inside the fingerprint
	// batch call, then the entity reap; the fingerprint side-table reap
	// follows as reads.
	if !strings.Contains(database.execs[0].query, "DELETE FROM content_entities") {
		t.Fatalf("file tombstone entity cleanup query = %q, want content_entities delete", database.execs[0].query)
	}
	if !strings.Contains(database.execs[1].query, "DELETE FROM content_file_references") {
		t.Fatalf("file tombstone reference cleanup query = %q, want content_file_references delete", database.execs[1].query)
	}
	if !strings.Contains(database.execs[2].query, "DELETE FROM content_files") {
		t.Fatalf("file delete query = %q, want content_files delete", database.execs[2].query)
	}
	if !strings.Contains(database.execs[3].query, "DELETE FROM content_file_references") {
		t.Fatalf("stale reference cleanup query = %q, want content_file_references delete", database.execs[3].query)
	}
	if !strings.Contains(database.execs[4].query, "INSERT INTO content_files") {
		t.Fatalf("upsert query = %q, want content_files insert", database.execs[4].query)
	}
	if !strings.Contains(database.execs[5].query, "DELETE FROM content_entities") {
		t.Fatalf("entity delete query = %q, want content_entities delete", database.execs[5].query)
	}
	if !strings.Contains(database.execs[6].query, "INSERT INTO content_entities") {
		t.Fatalf("entity query = %q, want content_entities insert", database.execs[6].query)
	}
	if !strings.Contains(database.execs[9].query, "DELETE FROM content_entities") || !strings.Contains(database.execs[9].query, "entity_id <> ALL") {
		t.Fatalf("reap query = %q, want the stale-entity reap DELETE", database.execs[9].query)
	}
	if !strings.Contains(database.execs[7].query, "DELETE FROM code_function_fingerprint") || !strings.Contains(database.execs[7].query, "ANY(") {
		t.Fatalf("withdrawn fingerprint query = %q, want the scoped withdrawn DELETE", database.execs[7].query)
	}
	if !strings.Contains(database.execs[8].query, "DELETE FROM code_fingerprint_band") || !strings.Contains(database.execs[8].query, "ANY(") {
		t.Fatalf("withdrawn band query = %q, want the scoped withdrawn DELETE", database.execs[8].query)
	}
	if !strings.Contains(database.execs[10].query, "INSERT INTO repository_content_coverage_summaries") {
		t.Fatalf("coverage summary query = %q, want repository_content_coverage_summaries upsert", database.execs[10].query)
	}
	if got, want := len(database.queries), 2; got != want {
		t.Fatalf("fingerprint reap reads = %d, want %d", got, want)
	}
	for i, table := range []string{"FROM code_function_fingerprint", "FROM code_fingerprint_band"} {
		query := database.queries[i]
		if !strings.Contains(query, table) || !strings.Contains(query, "EXCEPT") {
			t.Fatalf("fingerprint reap read %d = %q, want the %s stale-id EXCEPT read", i, query, table)
		}
	}

	args := database.execs[4].args
	if got, want := args[0], "repository:r_test"; got != want {
		t.Fatalf("repo_id arg = %v, want %v", got, want)
	}
	if got, want := args[1], "schema.sql"; got != want {
		t.Fatalf("relative_path arg = %v, want %v", got, want)
	}
	if got, want := args[2], "abc123"; got != want {
		t.Fatalf("commit_sha arg = %v, want %v", got, want)
	}
	if got, want := args[3], "CREATE TABLE users (\n  id BIGINT\n);\n"; got != want {
		t.Fatalf("content arg = %q, want %q", got, want)
	}
	if got, want := args[4], "digest-1"; got != want {
		t.Fatalf("content_hash arg = %v, want %v", got, want)
	}
	if got, want := args[5], 3; got != want {
		t.Fatalf("line_count arg = %v, want %v", got, want)
	}
	if got, want := args[6], "sql"; got != want {
		t.Fatalf("language arg = %v, want %v", got, want)
	}
	if got, want := args[7], "schema"; got != want {
		t.Fatalf("artifact_type arg = %v, want %v", got, want)
	}
	if got, want := args[8], "ansi"; got != want {
		t.Fatalf("template_dialect arg = %v, want %v", got, want)
	}
	if got, want := args[9], true; got != want {
		t.Fatalf("iac_relevant arg = %v, want %v", got, want)
	}
	if got, want := args[10], now; got != want {
		t.Fatalf("indexed_at arg = %v, want %v", got, want)
	}

	entityArgs := database.execs[6].args
	if got, want := entityArgs[0], "content-entity:e_ab12cd34ef56"; got != want {
		t.Fatalf("entity_id arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[1], "repository:r_test"; got != want {
		t.Fatalf("repo_id arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[2], "schema.sql"; got != want {
		t.Fatalf("relative_path arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[3], "SqlTable"; got != want {
		t.Fatalf("entity_type arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[4], "public.users"; got != want {
		t.Fatalf("entity_name arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[5], 10; got != want {
		t.Fatalf("start_line arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[6], 20; got != want {
		t.Fatalf("end_line arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[7], 128; got != want {
		t.Fatalf("start_byte arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[8], 256; got != want {
		t.Fatalf("end_byte arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[9], "sql"; got != want {
		t.Fatalf("language arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[10], "schema"; got != want {
		t.Fatalf("artifact_type arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[11], "ansi"; got != want {
		t.Fatalf("template_dialect arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[12], true; got != want {
		t.Fatalf("iac_relevant arg = %v, want %v", got, want)
	}
	if got, want := entityArgs[13], "create table public.users"; got != want {
		t.Fatalf("source_cache arg = %v, want %v", got, want)
	}
	entityMetadata, ok := entityArgs[14].([]byte)
	if !ok {
		t.Fatalf("entity metadata arg = %T, want []byte", entityArgs[14])
	}
	if got, want := string(entityMetadata), `{"decorators":["@tracked"],"docstring":"Primary table."}`; got != want {
		t.Fatalf("entity metadata arg = %s, want %s", got, want)
	}
	if got, want := entityArgs[15], now; got != want {
		t.Fatalf("indexed_at arg = %v, want %v", got, want)
	}

	if got, want := database.execs[0].args[0], "repository:r_test"; got != want {
		t.Fatalf("delete repo_id arg = %v, want %v", got, want)
	}
	if got, want := database.execs[0].args[1], "old.sql"; got != want {
		t.Fatalf("delete relative_path arg = %v, want %v", got, want)
	}
	if got, want := database.execs[1].args[0], "repository:r_test"; got != want {
		t.Fatalf("delete repo_id arg = %v, want %v", got, want)
	}
	if got, want := database.execs[1].args[1], "old.sql"; got != want {
		t.Fatalf("delete relative_path arg = %v, want %v", got, want)
	}
	if got, want := database.execs[2].args[0], "repository:r_test"; got != want {
		t.Fatalf("delete repo_id arg = %v, want %v", got, want)
	}
	if got, want := database.execs[2].args[1], "old.sql"; got != want {
		t.Fatalf("delete relative_path arg = %v, want %v", got, want)
	}
	if got, want := database.execs[5].args[0], "repository:r_test"; got != want {
		t.Fatalf("entity delete repo_id arg = %v, want %v", got, want)
	}
	if got, want := database.execs[5].args[1], "content-entity:e_old"; got != want {
		t.Fatalf("entity delete entity_id arg = %v, want %v", got, want)
	}

	if got, want := database.execs[7].args[0], "repository:r_test"; got != want {
		t.Fatalf("reap repo_id arg = %v, want %v", got, want)
	}
}

func TestPostgresContentWriterRejectsMissingRepoID(t *testing.T) {
	t.Parallel()

	writer := contentstore.NewContentWriter(&recordingExecQueryer{})
	_, err := writer.Write(context.Background(), content.Materialization{
		ScopeID:      "scope-123",
		GenerationID: "generation-456",
		Records: []content.Record{{
			Path: "schema.sql",
			Body: "SELECT 1;\n",
		}},
	})
	if err == nil {
		t.Fatal("Write() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "repo_id") {
		t.Fatalf("Write() error = %q, want repo_id context", err)
	}
}

// recordingExecQueryer records non-transactional statements in execs and the
// infra inventory derive transaction's statements in txExecs, so the exact
// content statement assertions stay independent of the derive step.
type recordingExecQueryer struct {
	execs   []recordingExecCall
	txExecs []recordingExecCall
	queries []string
}

func (f *recordingExecQueryer) Begin(context.Context) (db.Transaction, error) {
	return recordingTx{parent: f}, nil
}

type recordingTx struct{ parent *recordingExecQueryer }

func (tx recordingTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.parent.txExecs = append(tx.parent.txExecs, recordingExecCall{query: query, args: args})
	return recordingResult{}, nil
}

// QueryContext answers the infra inventory derive lock, which returns the
// connection's writer session setting; it is recorded with txExecs so the
// statement counts still see the lock first.
func (tx recordingTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if !strings.Contains(query, "pg_advisory_xact_lock") {
		return nil, context.Canceled
	}
	tx.parent.txExecs = append(tx.parent.txExecs, recordingExecCall{query: query, args: args})
	return &writerSettingRows{}, nil
}

// writerSettingRows is the derive lock's one-row result: a fenced session.
type writerSettingRows struct{ read bool }

func (r *writerSettingRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *writerSettingRows) Scan(dest ...any) error {
	*dest[0].(*string) = "derive"
	return nil
}

func (r *writerSettingRows) Err() error   { return nil }
func (r *writerSettingRows) Close() error { return nil }

func (recordingTx) Commit() error   { return nil }
func (recordingTx) Rollback() error { return nil }

type recordingExecCall struct {
	query string
	args  []any
}

func (f *recordingExecQueryer) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.execs = append(f.execs, recordingExecCall{query: query, args: args})
	return recordingResult{}, nil
}

// QueryContext answers the #7230 fingerprint reap's stale-id reads with no
// rows (the fixture's side tables hold nothing stale) and records them;
// any other read is unexpected.
func (f *recordingExecQueryer) QueryContext(
	_ context.Context,
	query string,
	_ ...any,
) (db.Rows, error) {
	if !strings.Contains(query, "EXCEPT") || !strings.Contains(query, "FROM content_entities") {
		return nil, context.Canceled
	}
	f.queries = append(f.queries, query)
	return &noRows{}, nil
}

// noRows is an empty result set.
type noRows struct{}

func (*noRows) Next() bool        { return false }
func (*noRows) Scan(...any) error { return nil }
func (*noRows) Err() error        { return nil }
func (*noRows) Close() error      { return nil }

type recordingResult struct{}

func (recordingResult) LastInsertId() (int64, error) { return 0, nil }

func (recordingResult) RowsAffected() (int64, error) { return 0, nil }

func intPtr(value int) *int {
	return &value
}

func boolPtr(value bool) *bool {
	return &value
}
