// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

func TestBootstrapDefinitionsAreOrderedAndComplete(t *testing.T) {
	t.Parallel()

	defs := BootstrapDefinitions()
	if len(defs) != len(orderedBootstrapDefinitionNames) {
		t.Fatalf("BootstrapDefinitions() len = %d, want %d", len(defs), len(orderedBootstrapDefinitionNames))
	}

	for i, want := range orderedBootstrapDefinitionNames {
		if defs[i].Name != want {
			t.Fatalf("BootstrapDefinitions()[%d].Name = %q, want %q", i, defs[i].Name, want)
		}
	}

	for _, def := range defs {
		if strings.TrimSpace(def.Path) == "" {
			t.Fatalf("definition %q has empty path", def.Name)
		}
		if strings.TrimSpace(def.SQL) == "" {
			t.Fatalf("definition %q has empty SQL", def.Name)
		}
	}
}

// TestFactRecordActiveFactKindIndexSQLMatchesAllDomainFamiliesPredicate pins
// factRecordActiveFactKindIndexSQL against pgshared.AllDomainFamiliesPredicateLiteral
// so adding a domain family cannot silently drift the Go schema mirror from the
// closed-enum partial predicate in migrations 019-027.
func TestFactRecordActiveFactKindIndexSQLMatchesAllDomainFamiliesPredicate(t *testing.T) {
	t.Parallel()

	if !containsSQLForTest(factRecordActiveFactKindIndexSQL, "ON fact_records (fact_kind, scope_id, generation_id, observed_at, fact_id)") {
		t.Fatal("factRecordActiveFactKindIndexSQL must lead on (fact_kind, scope_id, generation_id, observed_at, fact_id)")
	}
	want := "whereis_tombstone=falseanddomain_familyin(" + pgshared.AllDomainFamiliesPredicateLiteral + ")"
	compact := strings.ToLower(strings.Join(strings.Fields(factRecordActiveFactKindIndexSQL), ""))
	if !strings.Contains(compact, want) {
		t.Fatalf("factRecordActiveFactKindIndexSQL partial predicate does not match pgshared.AllDomainFamiliesPredicateLiteral (%s)", pgshared.AllDomainFamiliesPredicateLiteral)
	}
	mutated := strings.ToLower(strings.Join(strings.Fields(strings.Replace(factRecordActiveFactKindIndexSQL, "'operations', ", "", 1)), ""))
	if strings.Contains(mutated, want) {
		t.Fatal("seeded-RED: dropping a family from factRecordActiveFactKindIndexSQL must fail the predicate parity check")
	}
}

// TestContentSubstringIndexCatalogValidationRequiresFullExactIndexes pins
// that eshu_content_substring_indexes_valid() in the v1 baseline validates
// every trigram index with the full exact-index conditions (natts = 1, no
// predicate, no expressions). Restored against 001_baseline.sql after the
// Wave 2A squash retired the content_substring_index_state migration file;
// the baseline function body carries one exact check per trigram index.
func TestContentSubstringIndexCatalogValidationRequiresFullExactIndexes(t *testing.T) {
	t.Parallel()

	var baselineSQL string
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "001_baseline.sql") {
			baselineSQL = def.SQL
		}
	}
	if baselineSQL == "" {
		t.Fatal("001 baseline missing from BootstrapDefinitions()")
	}
	start := strings.Index(baselineSQL, "CREATE OR REPLACE FUNCTION eshu_content_substring_indexes_valid()")
	if start < 0 {
		t.Fatal("eshu_content_substring_indexes_valid() missing from 001 baseline")
	}
	body := baselineSQL[start:]
	if end := strings.Index(body, "$$;"); end >= 0 {
		body = body[:end]
	}
	for _, required := range []string{
		"index_state.indnatts = 1",
		"index_state.indpred IS NULL",
		"index_state.indexprs IS NULL",
	} {
		if got := strings.Count(body, required); got != 4 {
			t.Fatalf("catalog validation count for %q = %d, want 4 exact indexes", required, got)
		}
	}
}

func TestEnsureContentSearchIndexesAppliesOnlyTrigramIndexes(t *testing.T) {
	t.Parallel()

	exec := &contentSearchIndexScriptExecutor{rowsAffected: []int64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1}}
	if err := EnsureContentSearchIndexes(context.Background(), exec); err != nil {
		t.Fatalf("EnsureContentSearchIndexes() error = %v, want nil", err)
	}
	statement := strings.Join(exec.statements, "\n")
	if !strings.Contains(statement, "content_files_content_trgm_idx") {
		t.Fatal("content search index SQL missing file trigram index")
	}
	if !strings.Contains(statement, "content_entities_source_trgm_idx") {
		t.Fatal("content search index SQL missing entity trigram index")
	}
	if !strings.Contains(statement, "content_entities_name_trgm_idx") {
		t.Fatal("content search index SQL missing entity name trigram index")
	}
	if !strings.Contains(statement, "content_files_relative_path_trgm_idx") {
		t.Fatal("content search index SQL missing relative-path trigram index")
	}
	if strings.Contains(statement, "CREATE TABLE") {
		t.Fatal("content search index SQL unexpectedly creates tables")
	}
}

func TestContentStoreSearchIndexSchemaSQLKeepsExactTrigramGINs(t *testing.T) {
	t.Parallel()

	const dropDisproven = "dropping or replacing content pg_trgm GIN indexes is inaccurate (issues #4862/#4980/#7033): " +
		"the exact indexes are load-bearing for all-repo substring and code-topic reads"

	sql := contentStoreSearchIndexSchemaSQL

	if !containsSQLForTest(sql, "content_files_content_trgm_idx") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing content_files_content_trgm_idx: %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "gin (content gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing gin (content gin_trgm_ops): %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "content_entities_source_trgm_idx") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing content_entities_source_trgm_idx: %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "gin (source_cache gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing gin (source_cache gin_trgm_ops): %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "content_entities_name_trgm_idx") || !containsSQLForTest(sql, "gin (entity_name gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing entity-name GIN: %s", dropDisproven)
	}
	if !containsSQLForTest(sql, "content_files_relative_path_trgm_idx") || !containsSQLForTest(sql, "gin (relative_path gin_trgm_ops)") {
		t.Fatalf("contentStoreSearchIndexSchemaSQL missing relative-path GIN: %s", dropDisproven)
	}
}

// mutationLockTimeoutExec is a schemaLockTimeoutExecutor that fails every
// lock-timeout execution with a staged sentinel, so the apply path's error
// wrap can be proven to carry the cause.
type mutationLockTimeoutExec struct {
	err   error
	calls int
}

func (f *mutationLockTimeoutExec) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return result{}, errors.New("plain execution must not run when lock-timeout execution is supported")
}

func (f *mutationLockTimeoutExec) execContextWithLockTimeout(_ context.Context, _ string, _ time.Duration) (sql.Result, error) {
	f.calls++
	return result{}, f.err
}

// mutationPlainExec fails every plain execution with a staged sentinel.
type mutationPlainExec struct {
	err   error
	calls int
}

func (f *mutationPlainExec) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	f.calls++
	return result{}, f.err
}

// TestApplyDefinitionsWithLockTimeoutWrapsLockExecCause proves the
// lock-timeout apply path wraps the executor's failure, so operators see
// which definition failed and why (errors.Is over the cause).
func TestApplyDefinitionsWithLockTimeoutWrapsLockExecCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("lock exec boom")
	exec := &mutationLockTimeoutExec{err: sentinel}
	defs := []Definition{{Name: "alpha", Path: "001_alpha.sql", SQL: "SELECT 1;"}}

	err := ApplyDefinitionsWithLockTimeout(context.Background(), exec, defs, 5*time.Second)
	if err == nil {
		t.Fatal("ApplyDefinitionsWithLockTimeout() error = nil, want the lock-exec failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("ApplyDefinitionsWithLockTimeout() error = %v, want it to wrap %v", err, sentinel)
	}
	if !strings.Contains(err.Error(), "alpha") {
		t.Fatalf("ApplyDefinitionsWithLockTimeout() error = %v, want it to name the definition", err)
	}
	if exec.calls != 1 {
		t.Fatalf("lock-timeout executions = %d, want 1", exec.calls)
	}
}

// TestApplyDefinitionsWithLockTimeoutWrapsPlainExecCause proves the plain
// apply path (an executor without lock-timeout support) wraps the
// executor's failure the same way.
func TestApplyDefinitionsWithLockTimeoutWrapsPlainExecCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("plain exec boom")
	exec := &mutationPlainExec{err: sentinel}
	defs := []Definition{{Name: "beta", Path: "002_beta.sql", SQL: "SELECT 1;"}}

	err := ApplyDefinitionsWithLockTimeout(context.Background(), exec, defs, 5*time.Second)
	if err == nil {
		t.Fatal("ApplyDefinitionsWithLockTimeout() error = nil, want the plain-exec failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("ApplyDefinitionsWithLockTimeout() error = %v, want it to wrap %v", err, sentinel)
	}
	if !strings.Contains(err.Error(), "beta") {
		t.Fatalf("ApplyDefinitionsWithLockTimeout() error = %v, want it to name the definition", err)
	}
	if exec.calls != 1 {
		t.Fatalf("plain executions = %d, want 1", exec.calls)
	}
}

// TestBootstrapDefinitionsWithoutContentSearchIndexesDefersBaseline proves
// the deferred variant rewrites exactly the 001 baseline definition (full
// checksum pinned before the SQL swap, deferred variant marker, deferred
// SQL body) and leaves every other definition untouched.
func TestBootstrapDefinitionsWithoutContentSearchIndexesDefersBaseline(t *testing.T) {
	t.Parallel()

	defs := BootstrapDefinitionsWithoutContentSearchIndexes()

	var baseline Definition
	for _, def := range defs {
		if def.Path == migrations.BaselinePath {
			baseline = def
			continue
		}
		if def.Variant != "" {
			t.Fatalf("definition %q variant = %q, want empty", def.Path, def.Variant)
		}
		if def.FullChecksum != "" {
			t.Fatalf("definition %q carries FullChecksum %q, want empty", def.Path, def.FullChecksum)
		}
	}
	if baseline.Path == "" {
		t.Fatal("001 baseline missing from deferred bootstrap definitions")
	}
	if baseline.Variant != "deferred" {
		t.Fatalf("baseline variant = %q, want deferred", baseline.Variant)
	}
	if baseline.SQL != migrations.DeferredBaselineSQL() {
		t.Fatal("baseline SQL is not the deferred baseline body")
	}
	var fullSQL string
	for _, def := range BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			fullSQL = def.SQL
		}
	}
	if want := migrationChecksum(fullSQL); baseline.FullChecksum != want {
		t.Fatalf("baseline FullChecksum = %q, want the full-body checksum %q", baseline.FullChecksum, want)
	}
}
