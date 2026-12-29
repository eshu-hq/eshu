// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// baselineIndexDefinitionForTest extracts one CREATE INDEX statement for
// indexName from the v1 baseline SQL and wraps it as a synthetic
// Definition, so index-lifecycle proofs re-apply the shipped statement
// bytes instead of a retired per-file migration definition.
func baselineIndexDefinitionForTest(t *testing.T, indexName string) Definition {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		for _, head := range []string{
			"CREATE INDEX IF NOT EXISTS " + indexName,
			"CREATE UNIQUE INDEX IF NOT EXISTS " + indexName,
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + indexName,
			"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS " + indexName,
		} {
			start := strings.Index(def.SQL, head)
			if start < 0 {
				continue
			}
			end := strings.Index(def.SQL[start:], ";\n")
			if end < 0 {
				t.Fatalf("baseline index statement for %s is unterminated", indexName)
			}
			stmt := def.SQL[start : start+end+1]
			// pg_dump emits plain CREATE INDEX; the retired migration
			// definitions built concurrently, and the tracked applier's
			// invalid-index cleanup keys on the CONCURRENTLY form.
			stmt = strings.Replace(stmt, "CREATE UNIQUE INDEX IF NOT EXISTS",
				"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS", 1)
			stmt = strings.Replace(stmt, "CREATE INDEX IF NOT EXISTS",
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS", 1)
			return Definition{
				Name: indexName,
				Path: "test/" + indexName + ".sql",
				SQL:  stmt + "\n",
			}
		}
	}
	t.Fatalf("001 baseline has no CREATE INDEX for %s", indexName)
	return Definition{}
}

// baselineTableDefinitionForTest extracts one CREATE TABLE statement plus
// every idempotent pg_constraint DO block for that table (primary key and
// foreign keys) from the v1 baseline SQL and wraps them as a synthetic
// Definition, so isolated-schema proofs can install the shipped table shape
// instead of a retired per-file migration definition.
func baselineTableDefinitionForTest(t *testing.T, tableName string) Definition {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		head := "CREATE TABLE IF NOT EXISTS " + tableName + " ("
		start := strings.Index(def.SQL, head)
		if start < 0 {
			continue
		}
		end := strings.Index(def.SQL[start:], "\n);\n")
		if end < 0 {
			t.Fatalf("baseline table statement for %s is unterminated", tableName)
		}
		stmt := def.SQL[start:start+end+len("\n);")] + "\n"
		needle := "AND conrelid = '" + tableName + "'::regclass"
		rest := def.SQL
		for {
			idx := strings.Index(rest, needle)
			if idx < 0 {
				break
			}
			blockStart := strings.LastIndex(rest[:idx], "DO $baseline_guard$")
			relEnd := strings.Index(rest[idx:], "$baseline_guard$;")
			if blockStart < 0 || relEnd < 0 {
				t.Fatalf("baseline constraint block for %s is malformed", tableName)
			}
			stmt += rest[blockStart:idx+relEnd+len("$baseline_guard$;")] + "\n"
			rest = rest[idx+len(needle):]
		}
		return Definition{Name: tableName, Path: "test/" + tableName + ".sql", SQL: stmt}
	}
	t.Fatalf("001 baseline has no CREATE TABLE for %s", tableName)
	return Definition{}
}

// TestFactRecordsKeysetIndexLifecycleAndSeekLive proves migration 099
// (fact_records_scope_generation_keyset_idx) on a live Postgres against the
// shape that made pagination quadratic: one generation whose facts all share a
// single observed_at.
//
// It covers what the fake-based tests structurally cannot. Those pin statement
// shape; they cannot see a planner decision. The assertion that matters here is
// the last one: that the cursor statement takes an index seek under a GENERIC
// plan. That is the exact regression #6154 was about — the folded predicate
// planned fine with literal parameters and collapsed to a filter scan under the
// generic plan the services actually get through database/sql, so an EXPLAIN
// with literals reported 4.7ms for a shape that cost 580ms per page in
// production.
