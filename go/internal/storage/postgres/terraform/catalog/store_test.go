// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type recordingTx struct {
	execs      []string
	execArgs   [][]any
	summaries  []string
	committed  bool
	rolledBack bool
}

func (t *recordingTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.execs = append(t.execs, query)
	t.execArgs = append(t.execArgs, append([]any(nil), args...))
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

// TestReaderModuleQueriesExcludeUnresolvedInterpolationSources verifies that
// every module read query (ungrouped plain + selective CTE, grouped by source /
// source_version / repo, excluded counts, and consumer counts):
//  1. Excludes rows whose normalized_source carries raw `${` or `{{` tokens,
//     while NEVER filtering on raw d.source or d.raw_version so clean
//     normalized_source rows with `?ref=${...}` remain visible (#13585, #13678).
//  2. Projects sanitized source (stripping `?.*` when source contains `${` or
//     `{{`, and falling back to `d.normalized_source` when the pre-query segment
//     still contains `${` or `{{`, such as pre-reprojection URL userinfo
//     credentials) and sanitized raw_version (empty string when raw_version
//     contains `${` or `{{`) in ungrouped reads (plain + selective CTE) and
//     grouped source_version reads (SELECT, GROUP BY, ORDER BY, and cursor
//     predicate).
func TestReaderModuleQueriesExcludeUnresolvedInterpolationSources(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	q := &recordingQueryer{}
	reader := NewReader(q)

	for _, gb := range []string{GroupByNone, GroupBySource, GroupBySourceVersion, GroupByRepo} {
		if _, err := reader.ListModules(ctx, ModuleFilter{GroupBy: gb}); err != nil {
			t.Fatalf("ListModules(group_by=%s): %v", gb, err)
		}
	}
	if _, err := reader.ListModules(ctx, ModuleFilter{GroupBy: GroupByNone, SourceKind: ModuleSourceKindGit, RepoID: "repo-infra-stack"}); err != nil {
		t.Fatalf("ListModules(selective CTE): %v", err)
	}
	if _, err := reader.ListModules(ctx, ModuleFilter{
		GroupBy: GroupBySourceVersion,
		Cursor: &ModuleCursor{
			GroupBy:          GroupBySourceVersion,
			NormalizedSource: "github.com/acme/tf-modules//wrapper",
			SourceKind:       ModuleSourceKindGit,
			VersionMajor:     -1,
			VersionMinor:     -1,
			VersionPatch:     -1,
			RawVersion:       "",
			SpecKind:         SpecKindUnresolved,
		},
	}); err != nil {
		t.Fatalf("ListModules(source_version cursor): %v", err)
	}
	if _, err := reader.CountExcludedModules(ctx, ModuleFilter{VersionBounds: []int{5}}); err != nil {
		t.Fatalf("CountExcludedModules(): %v", err)
	}
	if _, err := reader.ListModuleConsumerCounts(ctx, []string{"github.com/acme/net-modules//vpc"}, ModuleFilter{}); err != nil {
		t.Fatalf("ListModuleConsumerCounts(): %v", err)
	}

	if len(q.queries) != 8 {
		t.Fatalf("query count = %d, want 8 module reads", len(q.queries))
	}

	const (
		wantSourceProjection = "CASE WHEN d.source LIKE '%${%' OR d.source LIKE '%{{%' THEN CASE WHEN SPLIT_PART(d.source, '?', 1) LIKE '%${%' OR SPLIT_PART(d.source, '?', 1) LIKE '%{{%' THEN d.normalized_source ELSE SPLIT_PART(d.source, '?', 1) END ELSE d.source END AS source"
		wantRawVerExpr       = "CASE WHEN d.raw_version LIKE '%${%' OR d.raw_version LIKE '%{{%' THEN '' ELSE d.raw_version END"
		wantRawVerProjection = wantRawVerExpr + " AS raw_version"
	)

	for _, rq := range q.queries {
		if !strings.Contains(rq.query, "d.normalized_source NOT LIKE '%${%' AND d.normalized_source NOT LIKE '%{{%'") {
			t.Fatalf("query %s missing normalized_source unresolved-interpolation exclusion:\n%s", rq.summary, rq.query)
		}
		if strings.Contains(rq.query, "d.source NOT LIKE") || strings.Contains(rq.query, "d.raw_version NOT LIKE") {
			t.Fatalf("query %s must not drop valid ?ref=${...} rows by filtering on raw source/raw_version:\n%s", rq.summary, rq.query)
		}
	}

	// Both ungrouped plain (index 0) and selective CTE (index 4) must project
	// sanitized source and raw_version.
	for _, idx := range []int{0, 4} {
		rq := q.queries[idx]
		if !strings.Contains(rq.query, wantSourceProjection) {
			t.Fatalf("ungrouped query[%d] (%s) missing sanitized source projection:\n%s", idx, rq.summary, rq.query)
		}
		if !strings.Contains(rq.query, wantRawVerProjection) {
			t.Fatalf("ungrouped query[%d] (%s) missing sanitized raw_version projection:\n%s", idx, rq.summary, rq.query)
		}
	}

	// Grouped by source_version (index 2 without cursor, index 5 with cursor)
	// must apply sanitized raw_version across SELECT, GROUP BY, ORDER BY, and
	// cursor comparison.
	for _, idx := range []int{2, 5} {
		rq := q.queries[idx]
		if !strings.Contains(rq.query, wantRawVerProjection) {
			t.Fatalf("source_version query[%d] missing sanitized raw_version in SELECT:\n%s", idx, rq.query)
		}
		wantOccurrences := 3 // SELECT, GROUP BY, ORDER BY
		if idx == 5 {
			wantOccurrences = 4 // plus cursor WHERE tuple
		}
		if got := strings.Count(rq.query, wantRawVerExpr); got != wantOccurrences {
			t.Fatalf("source_version query[%d] sanitized raw_version occurrences = %d, want %d:\n%s", idx, got, wantOccurrences, rq.query)
		}
	}
}

// TestWriterReplaceScopeGenerationFiltersUnresolvedModuleInterpolations proves
// that Writer.ReplaceScopeGeneration purges prior scope-generation rows, drops
// module rows carrying unresolved `${...}`, `{{...}}`, or bare `$IDENT` tokens
// with a structured slog.Warn carrying dropped_count/scope_id/generation_id,
// and preserves clean rows (including rows whose normalized_source is clean and
// whose source/raw_version were already sanitized).
func TestWriterReplaceScopeGenerationFiltersUnresolvedModuleInterpolations(t *testing.T) {
	t.Run("mixed batch persists only clean rows and logs structured warning", func(t *testing.T) {
		logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
			return slog.NewTextHandler(w, nil)
		})
		tx := &recordingTx{}
		writer := NewWriter(&recordingBeginner{tx: tx})
		maj, minV, pat := 1, 2, 3
		err := writer.ReplaceScopeGeneration(
			context.Background(),
			"git:repo-infra-stack",
			"gen-1",
			nil,
			[]ModuleDeclarationRow{
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       10,
					ModuleName:       "clean_vpc",
					Source:           "git::https://github.com/acme/tf-modules.git//vpc?ref=v1.2.3",
					NormalizedSource: "github.com/acme/tf-modules//vpc",
					SourceKind:       ModuleSourceKindGit,
					RawVersion:       "v1.2.3",
					SpecKind:         SpecKindExact,
					VersionMajor:     &maj,
					VersionMinor:     &minV,
					VersionPatch:     &pat,
				},
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       15,
					ModuleName:       "sanitized_ref_row",
					Source:           "git::git@github.com:acme/tf-modules.git//wrapper",
					NormalizedSource: "github.com/acme/tf-modules//wrapper",
					SourceKind:       ModuleSourceKindGit,
					RawVersion:       "",
					SpecKind:         SpecKindUnresolved,
				},
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       20,
					ModuleName:       "dirty_source_ref",
					Source:           "git::git@github.com:acme/tf-modules.git//wrapper?ref=${feature.version.value}",
					NormalizedSource: "github.com/acme/tf-modules//wrapper",
					SourceKind:       ModuleSourceKindGit,
					RawVersion:       "",
					SpecKind:         SpecKindUnresolved,
				},
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       30,
					ModuleName:       "dirty_normalized",
					Source:           "git::${feature.mod.value}//vpc",
					NormalizedSource: "${feature.mod.value}//vpc",
					SourceKind:       ModuleSourceKindGit,
					RawVersion:       "",
					SpecKind:         SpecKindUnresolved,
				},
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       40,
					ModuleName:       "dirty_version",
					Source:           "git::https://github.com/acme/tf-modules.git//net",
					NormalizedSource: "github.com/acme/tf-modules//net",
					SourceKind:       ModuleSourceKindGit,
					RawVersion:       "${var.net_version}",
					SpecKind:         SpecKindUnresolved,
				},
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       50,
					ModuleName:       "dirty_template",
					Source:           "{{ .ModuleSource }}",
					NormalizedSource: "{{ .ModuleSource }}",
					SourceKind:       ModuleSourceKindLocal,
					RawVersion:       "",
					SpecKind:         SpecKindUnresolved,
				},
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       60,
					ModuleName:       "dirty_bare_dollar",
					Source:           "$MODULE_SOURCE",
					NormalizedSource: "$MODULE_SOURCE",
					SourceKind:       ModuleSourceKindLocal,
					RawVersion:       "",
					SpecKind:         SpecKindUnresolved,
				},
			},
		)
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if len(tx.execs) != 4 {
			t.Fatalf("exec count = %d, want 4 (lock + 2 deletes + 1 module insert)", len(tx.execs))
		}
		if !strings.Contains(tx.execs[2], "DELETE FROM terraform_module_declarations WHERE scope_id = $1 AND generation_id = $2") {
			t.Fatalf("exec[2] = %q, want module slice delete", tx.execs[2])
		}
		insertArgs := tx.execArgs[3]
		if len(insertArgs) != 28 {
			t.Fatalf("module insert args len = %d, want 28 (2 clean rows); args = %#v", len(insertArgs), insertArgs)
		}
		if got1, got2 := insertArgs[5], insertArgs[19]; got1 != "clean_vpc" || got2 != "sanitized_ref_row" {
			t.Fatalf("inserted module_names = (%#v, %#v), want (clean_vpc, sanitized_ref_row)", got1, got2)
		}
		logOut := logs.String()
		for _, want := range []string{
			"level=WARN",
			"dropped_count=5",
			"scope_id=git:repo-infra-stack",
			"generation_id=gen-1",
		} {
			if !strings.Contains(logOut, want) {
				t.Fatalf("warn log missing %q; got:\n%s", want, logOut)
			}
		}
	})

	t.Run("all-interpolated batch deletes stale slice, inserts nothing, and logs warning", func(t *testing.T) {
		logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
			return slog.NewTextHandler(w, nil)
		})
		tx := &recordingTx{}
		writer := NewWriter(&recordingBeginner{tx: tx})
		err := writer.ReplaceScopeGeneration(
			context.Background(),
			"git:repo-infra-stack",
			"gen-2",
			nil,
			[]ModuleDeclarationRow{
				{
					RepoID:           "repo-infra-stack",
					RelativePath:     "main.tf",
					LineNumber:       10,
					ModuleName:       "dirty_git",
					Source:           "git::git@github.com:acme/tf-modules.git//wrapper?ref=${local.ref}",
					NormalizedSource: "github.com/acme/tf-modules//wrapper",
					SourceKind:       ModuleSourceKindGit,
					RawVersion:       "${local.ref}",
					SpecKind:         SpecKindUnresolved,
				},
			},
		)
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if len(tx.execs) != 3 {
			t.Fatalf("exec count = %d, want 3 (lock + 2 deletes, 0 inserts)", len(tx.execs))
		}
		logOut := logs.String()
		if !strings.Contains(logOut, "level=WARN") || !strings.Contains(logOut, "dropped_count=1") || !strings.Contains(logOut, "generation_id=gen-2") {
			t.Fatalf("expected structured warn log for dropped row; got:\n%s", logOut)
		}
	})

	t.Run("clean batch emits no warning", func(t *testing.T) {
		logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
			return slog.NewTextHandler(w, nil)
		})
		tx := &recordingTx{}
		writer := NewWriter(&recordingBeginner{tx: tx})
		err := writer.ReplaceScopeGeneration(
			context.Background(),
			"git:repo-clean",
			"gen-3",
			nil,
			[]ModuleDeclarationRow{
				{
					RepoID:           "repo-clean",
					RelativePath:     "main.tf",
					LineNumber:       10,
					ModuleName:       "clean_vpc",
					Source:           "terraform-aws-modules/vpc/aws",
					NormalizedSource: "terraform-aws-modules/vpc/aws",
					SourceKind:       ModuleSourceKindRegistry,
					RawVersion:       "5.5.0",
					SpecKind:         SpecKindExact,
				},
			},
		)
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if logs.Len() != 0 {
			t.Fatalf("clean batch unexpectedly logged:\n%s", logs.String())
		}
	})
}

// TestWriterReplaceScopeGenerationRetractsStaleModuleRows proves a
// re-projection retracts stale rows (e.g. dormant `${feature.*}` rows the
// current extractor no longer emits): the slice DELETE runs inside the same
// transaction and a re-run with no module rows inserts nothing back.
func TestWriterReplaceScopeGenerationRetractsStaleModuleRows(t *testing.T) {
	t.Parallel()

	tx := &recordingTx{}
	writer := NewWriter(&recordingBeginner{tx: tx})
	if err := writer.ReplaceScopeGeneration(context.Background(), "git:repo-qa", "gen-2", nil, nil); err != nil {
		t.Fatalf("ReplaceScopeGeneration() error = %v", err)
	}
	if !tx.committed || tx.rolledBack {
		t.Fatalf("tx committed=%v rolledBack=%v, want committed=true rolledBack=false", tx.committed, tx.rolledBack)
	}
	if len(tx.execs) != 3 {
		t.Fatalf("exec count = %d, want 3 (lock + 2 deletes, no inserts): %q", len(tx.execs), tx.execs)
	}
	if !strings.Contains(tx.execs[2], "DELETE FROM terraform_module_declarations WHERE scope_id = $1 AND generation_id = $2") {
		t.Fatalf("exec[2] = %q, want module slice delete", tx.execs[2])
	}
	for _, exec := range tx.execs {
		if strings.Contains(exec, "INSERT INTO terraform_module_declarations") {
			t.Fatalf("re-projection with no modules must not reinsert stale rows: %q", exec)
		}
	}
}

type sliceRows struct {
	rows [][]any
	pos  int
}

func (r *sliceRows) Next() bool {
	if r.pos >= len(r.rows) {
		return false
	}
	r.pos++
	return true
}

func (r *sliceRows) Scan(dest ...any) error {
	row := r.rows[r.pos-1]
	for i, d := range dest {
		switch p := d.(type) {
		case *string:
			*p, _ = row[i].(string)
		case *[]byte:
			*p, _ = row[i].([]byte)
		}
	}
	return nil
}

func (r *sliceRows) Err() error   { return nil }
func (r *sliceRows) Close() error { return nil }

type fixedRowsQueryer struct {
	rows    [][]any
	queries []string
}

func (q *fixedRowsQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return &sliceRows{rows: q.rows}, nil
}

// TestListActiveUsesModuleRelationshipsReturnsAllSubdirSourceRefs is the
// reader half of the Wave 1A (#13585) `//vpc` regression: an active
// USES_MODULE edge whose evidence preview carries >=6 `//subdir` source refs
// to the same module repo must come back whole, with the 6th+ subdir (`//vpc`)
// present, so downstream resolved_repo_id enrichment can see it.
func TestListActiveUsesModuleRelationshipsReturnsAllSubdirSourceRefs(t *testing.T) {
	t.Parallel()

	subdirs := []string{"account_config", "backup", "cloudtrail", "config", "detective_standalone", "guardduty", "kms", "vpc"}
	var preview strings.Builder
	preview.WriteString(`{"evidence_kinds":["TERRAFORM_MODULE_SOURCE"],"evidence_preview":[`)
	for i, sub := range subdirs {
		if i > 0 {
			preview.WriteString(",")
		}
		preview.WriteString(`{"kind":"TERRAFORM_MODULE_SOURCE","confidence":0.98,"details":{"source_ref":"git@github.com:acme/net-modules.git//` + sub + `?ref=v1.0.0"}}`)
	}
	preview.WriteString(`]}`)

	q := &fixedRowsQueryer{rows: [][]any{{"repo-consumer", "repo-net", []byte(preview.String())}}}
	reader := NewReader(q)
	edges, err := reader.ListActiveUsesModuleRelationships(context.Background(), []string{"repo-consumer"})
	if err != nil {
		t.Fatalf("ListActiveUsesModuleRelationships() error = %v", err)
	}
	if len(edges) != 1 || edges[0].SourceRepoID != "repo-consumer" || edges[0].TargetRepoID != "repo-net" {
		t.Fatalf("edges = %+v, want one repo-consumer -> repo-net edge", edges)
	}
	for _, sub := range subdirs {
		if !strings.Contains(string(edges[0].DetailsJSON), "//"+sub) {
			t.Fatalf("DetailsJSON missing source_ref subdir //%s: %s", sub, edges[0].DetailsJSON)
		}
	}
	if len(q.queries) != 1 || !strings.Contains(q.queries[0], "rg.status = 'active'") {
		t.Fatalf("queries = %q, want one active-generation USES_MODULE query", q.queries)
	}
}
