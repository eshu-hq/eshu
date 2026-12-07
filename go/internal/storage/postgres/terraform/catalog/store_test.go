// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingTx struct {
	execs      []string
	summaries  []string
	committed  bool
	rolledBack bool
}

func (t *recordingTx) ExecContext(ctx context.Context, query string, _ ...any) (sql.Result, error) {
	t.execs = append(t.execs, query)
	t.summaries = append(t.summaries, db.QuerySummaryFromContext(ctx))
	return nil, nil
}

func (t *recordingTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

func (t *recordingTx) Commit() error {
	t.committed = true
	return nil
}

func (t *recordingTx) Rollback() error {
	t.rolledBack = true
	return nil
}

type recordingBeginner struct {
	tx *recordingTx
}

func (b *recordingBeginner) Begin(context.Context) (db.Transaction, error) {
	return b.tx, nil
}

type panicQueryer struct{}

func (panicQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	panic("QueryContext must not be called for empty scoped grant")
}

type emptyRows struct{}

func (emptyRows) Next() bool        { return false }
func (emptyRows) Scan(...any) error { return nil }
func (emptyRows) Err() error        { return nil }
func (emptyRows) Close() error      { return nil }

type recordedQuery struct {
	summary string
	query   string
	args    []any
}

type recordingQueryer struct {
	queries []recordedQuery
}

func (q *recordingQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, recordedQuery{
		summary: db.QuerySummaryFromContext(ctx),
		query:   query,
		args:    append([]any(nil), args...),
	})
	return emptyRows{}, nil
}

func TestWriterReplaceScopeGenerationCommitsDeleteAndInserts(t *testing.T) {
	t.Parallel()

	tx := &recordingTx{}
	writer := NewWriter(&recordingBeginner{tx: tx})
	maj, minV, pat := 5, 42, 0
	err := writer.ReplaceScopeGeneration(
		context.Background(),
		"git:repo-1",
		"gen-1",
		[]ProviderDeclarationRow{{
			RepoID:         "repo-1",
			RelativePath:   ".terraform.lock.hcl",
			LineNumber:     3,
			ProviderName:   "aws",
			ProviderSource: "registry.terraform.io/hashicorp/aws",
			SourceKind:     ProviderSourceKindLockfile,
			RawVersion:     "5.42.0",
			Constraints:    "~> 5.0",
			SpecKind:       SpecKindExact,
			VersionMajor:   &maj,
			VersionMinor:   &minV,
			VersionPatch:   &pat,
			HashCount:      2,
		}},
		[]ModuleDeclarationRow{{
			RepoID:           "repo-1",
			RelativePath:     "main.tf",
			LineNumber:       10,
			ModuleName:       "vpc",
			Source:           "terraform-aws-modules/vpc/aws",
			NormalizedSource: "terraform-aws-modules/vpc/aws",
			SourceKind:       ModuleSourceKindRegistry,
			RawVersion:       "5.5.0",
			SpecKind:         SpecKindExact,
			VersionMajor:     &maj,
			VersionMinor:     &minV,
			VersionPatch:     &pat,
		}},
	)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration() error = %v", err)
	}
	if !tx.committed || tx.rolledBack {
		t.Fatalf("tx committed=%v rolledBack=%v, want committed=true rolledBack=false", tx.committed, tx.rolledBack)
	}
	if len(tx.execs) != 5 {
		t.Fatalf("exec count = %d, want 5 (1 advisory lock + 2 deletes + 2 inserts)", len(tx.execs))
	}
	if !strings.Contains(tx.execs[0], "pg_advisory_xact_lock(hashtextextended($1, 0))") {
		t.Fatalf("exec[0] = %q, want pg_advisory_xact_lock(hashtextextended($1, 0))", tx.execs[0])
	}
	for i, summary := range tx.summaries {
		if !strings.HasPrefix(summary, "terraform_catalog.") {
			t.Fatalf("summary[%d] = %q, want terraform_catalog.* prefix", i, summary)
		}
	}
}

func TestReaderEmptyScopedGrantNeverQueriesDatabase(t *testing.T) {
	t.Parallel()

	reader := NewReader(panicQueryer{})

	pPage, err := reader.ListProviders(context.Background(), ProviderFilter{Scoped: true})
	if err != nil {
		t.Fatalf("ListProviders() error = %v", err)
	}
	if len(pPage.Rows) != 0 || len(pPage.Groups) != 0 {
		t.Fatalf("ListProviders() = %+v, want empty page", pPage)
	}

	pExcl, err := reader.CountExcludedProviders(context.Background(), ProviderFilter{
		Scoped:        true,
		VersionBounds: []int{5},
	})
	if err != nil || pExcl.Total != 0 {
		t.Fatalf("CountExcludedProviders() = %+v, %v, want 0", pExcl, err)
	}

	mPage, err := reader.ListModules(context.Background(), ModuleFilter{Scoped: true})
	if err != nil {
		t.Fatalf("ListModules() error = %v", err)
	}
	if len(mPage.Rows) != 0 || len(mPage.Groups) != 0 {
		t.Fatalf("ListModules() = %+v, want empty page", mPage)
	}

	mExcl, err := reader.CountExcludedModules(context.Background(), ModuleFilter{
		Scoped:        true,
		VersionBounds: []int{5},
	})
	if err != nil || mExcl.Total != 0 {
		t.Fatalf("CountExcludedModules() = %+v, %v, want 0", mExcl, err)
	}

	counts, err := reader.ListModuleConsumerCounts(context.Background(), []string{"terraform-aws-modules/vpc/aws"}, ModuleFilter{Scoped: true})
	if err != nil || len(counts) != 0 {
		t.Fatalf("ListModuleConsumerCounts() = %+v, %v, want empty", counts, err)
	}
}

func TestSQLBuilderAppendGrantPredicate(t *testing.T) {
	t.Parallel()

	t.Run("unscoped AllRepos omits predicate and args", func(t *testing.T) {
		t.Parallel()
		var b sqlBuilder
		b.appendGrantPredicate(false, []string{"repo-a"}, []string{"git:repo-a"})
		if got := b.whereClause(); got != "" {
			t.Fatalf("whereClause() = %q, want empty when Scoped=false", got)
		}
		if len(b.args) != 0 {
			t.Fatalf("args = %v, want empty when Scoped=false", b.args)
		}
	})

	t.Run("scoped repos only emits cleaned repo ANY predicate and arg", func(t *testing.T) {
		t.Parallel()
		var b sqlBuilder
		b.appendGrantPredicate(true, []string{" repo-a ", "", "repo-a", "repo-b"}, nil)
		wantSQL := "\nWHERE (d.repo_id <> '' AND d.repo_id = ANY($1::text[]))"
		if got := b.whereClause(); got != wantSQL {
			t.Fatalf("whereClause() = %q, want %q", got, wantSQL)
		}
		wantArgs := []any{array.StringArray{"repo-a", "repo-b"}}
		if !reflect.DeepEqual(b.args, wantArgs) {
			t.Fatalf("args = %#v, want %#v", b.args, wantArgs)
		}
	})

	t.Run("scoped scopes only emits scope ANY predicate and arg", func(t *testing.T) {
		t.Parallel()
		var b sqlBuilder
		b.appendGrantPredicate(true, nil, []string{"git:repo-a", " ", "git:repo-a"})
		wantSQL := "\nWHERE d.scope_id = ANY($1::text[])"
		if got := b.whereClause(); got != wantSQL {
			t.Fatalf("whereClause() = %q, want %q", got, wantSQL)
		}
		wantArgs := []any{array.StringArray{"git:repo-a"}}
		if !reflect.DeepEqual(b.args, wantArgs) {
			t.Fatalf("args = %#v, want %#v", b.args, wantArgs)
		}
	})

	t.Run("scoped repos and scopes emits combined OR predicate and both args", func(t *testing.T) {
		t.Parallel()
		var b sqlBuilder
		b.appendGrantPredicate(true, []string{"repo-a"}, []string{"state_snapshot:s3:abc"})
		wantSQL := "\nWHERE ((d.repo_id <> '' AND d.repo_id = ANY($1::text[])) OR d.scope_id = ANY($2::text[]))"
		if got := b.whereClause(); got != wantSQL {
			t.Fatalf("whereClause() = %q, want %q", got, wantSQL)
		}
		wantArgs := []any{
			array.StringArray{"repo-a"},
			array.StringArray{"state_snapshot:s3:abc"},
		}
		if !reflect.DeepEqual(b.args, wantArgs) {
			t.Fatalf("args = %#v, want %#v", b.args, wantArgs)
		}
	})

	t.Run("scoped with empty cleaned inputs fails closed with FALSE", func(t *testing.T) {
		t.Parallel()
		var b sqlBuilder
		b.appendGrantPredicate(true, []string{"  "}, []string{""})
		if got := b.whereClause(); got != "\nWHERE FALSE" {
			t.Fatalf("whereClause() = %q, want \\nWHERE FALSE", got)
		}
		if len(b.args) != 0 {
			t.Fatalf("args = %v, want empty", b.args)
		}
	})
}

func TestReaderGrantPredicateAppliedAcrossAllReadQueries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	allowedRepos := []string{"repo-a", "repo-c"}
	allowedScopes := []string{"state_snapshot:s3:abc"}
	wantReposArg := array.StringArray{"repo-a", "repo-c"}
	wantScopesArg := array.StringArray{"state_snapshot:s3:abc"}

	hasArg := func(args []any, want array.StringArray) bool {
		for _, a := range args {
			if sa, ok := a.(array.StringArray); ok && reflect.DeepEqual(sa, want) {
				return true
			}
		}
		return false
	}

	runAllReads := func(t *testing.T, scoped bool) []recordedQuery {
		t.Helper()
		q := &recordingQueryer{}
		reader := NewReader(q)

		var grantRepos, grantScopes []string
		if scoped {
			grantRepos = allowedRepos
			grantScopes = allowedScopes
		}

		for _, gb := range []string{GroupByNone, GroupByProviderSource, GroupByVersion, GroupByRepo} {
			if _, err := reader.ListProviders(ctx, ProviderFilter{
				ProviderSource:  "registry.terraform.io/hashicorp/aws",
				GroupBy:         gb,
				VersionBounds:   []int{5},
				Scoped:          scoped,
				AllowedRepoIDs:  grantRepos,
				AllowedScopeIDs: grantScopes,
			}); err != nil {
				t.Fatalf("ListProviders(group_by=%s, scoped=%v): %v", gb, scoped, err)
			}
		}
		if _, err := reader.CountExcludedProviders(ctx, ProviderFilter{
			ProviderSource:  "registry.terraform.io/hashicorp/aws",
			VersionBounds:   []int{5},
			Scoped:          scoped,
			AllowedRepoIDs:  grantRepos,
			AllowedScopeIDs: grantScopes,
		}); err != nil {
			t.Fatalf("CountExcludedProviders(scoped=%v): %v", scoped, err)
		}

		for _, gb := range []string{GroupByNone, GroupBySource, GroupBySourceVersion, GroupByRepo} {
			if _, err := reader.ListModules(ctx, ModuleFilter{
				Source:          "terraform-aws-modules/vpc/aws",
				GroupBy:         gb,
				VersionBounds:   []int{5},
				Scoped:          scoped,
				AllowedRepoIDs:  grantRepos,
				AllowedScopeIDs: grantScopes,
			}); err != nil {
				t.Fatalf("ListModules(group_by=%s, scoped=%v): %v", gb, scoped, err)
			}
		}
		if _, err := reader.CountExcludedModules(ctx, ModuleFilter{
			Source:          "terraform-aws-modules/vpc/aws",
			VersionBounds:   []int{5},
			Scoped:          scoped,
			AllowedRepoIDs:  grantRepos,
			AllowedScopeIDs: grantScopes,
		}); err != nil {
			t.Fatalf("CountExcludedModules(scoped=%v): %v", scoped, err)
		}
		if _, err := reader.ListModuleConsumerCounts(ctx, []string{"terraform-aws-modules/vpc/aws"}, ModuleFilter{
			Scoped:          scoped,
			AllowedRepoIDs:  grantRepos,
			AllowedScopeIDs: grantScopes,
		}); err != nil {
			t.Fatalf("ListModuleConsumerCounts(scoped=%v): %v", scoped, err)
		}
		return q.queries
	}

	scopedQueries := runAllReads(t, true)
	if len(scopedQueries) != 11 {
		t.Fatalf("scoped query count = %d, want 11", len(scopedQueries))
	}
	for _, rq := range scopedQueries {
		if !strings.Contains(rq.query, "d.repo_id <> '' AND d.repo_id = ANY(") || !strings.Contains(rq.query, "d.scope_id = ANY(") {
			t.Fatalf("scoped query %s missing grant predicate:\n%s", rq.summary, rq.query)
		}
		if !hasArg(rq.args, wantReposArg) || !hasArg(rq.args, wantScopesArg) {
			t.Fatalf("scoped query %s missing bound grant args %v / %v: got %#v", rq.summary, wantReposArg, wantScopesArg, rq.args)
		}
	}

	unscopedQueries := runAllReads(t, false)
	if len(unscopedQueries) != 11 {
		t.Fatalf("unscoped query count = %d, want 11", len(unscopedQueries))
	}
	for _, rq := range unscopedQueries {
		if strings.Contains(rq.query, "d.repo_id = ANY(") || strings.Contains(rq.query, "d.scope_id = ANY(") {
			t.Fatalf("unscoped query %s unexpectedly includes grant predicate:\n%s", rq.summary, rq.query)
		}
		if hasArg(rq.args, wantReposArg) || hasArg(rq.args, wantScopesArg) {
			t.Fatalf("unscoped query %s unexpectedly includes grant args: %#v", rq.summary, rq.args)
		}
	}
}
