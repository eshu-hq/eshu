// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package artifacts

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// migrationName is the definition name of the read-model migration: the file
// name without its number and extension.
const migrationName = "config_artifact_read_model"

// migrationSQL returns the shipped read-model migration with SQL comments
// removed and whitespace collapsed, so the shape assertions compare statements
// and not layout.
// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
// Wave 2A squash: tests that asserted on a single pre-squash migration
// file now assert on the final baseline shape instead.
func baselineSQLForTest() string {
	var sb strings.Builder
	for _, def := range migrations.BootstrapDefinitions() {
		sb.WriteString(def.SQL)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func migrationSQL(t *testing.T) string {
	t.Helper()
	return normalizeSQL(baselineSQLForTest())
}

var (
	sqlLineComment = regexp.MustCompile(`--[^\n]*`)
	sqlWhitespace  = regexp.MustCompile(`\s+`)
)

func normalizeSQL(sql string) string {
	return strings.TrimSpace(sqlWhitespace.ReplaceAllString(sqlLineComment.ReplaceAllString(sql, " "), " "))
}

// baselineSegmentForTest extracts one CREATE TABLE statement (through the
// next section header) from the v1 baseline.
func baselineSegmentForTest(t *testing.T, baseline, marker string) string {
	t.Helper()
	start := strings.Index(baseline, marker)
	if start < 0 {
		t.Fatalf("baseline missing %q", marker)
	}
	segment := baseline[start:]
	if next := strings.Index(segment[1:], "\n-- Name:"); next >= 0 {
		segment = segment[:next+1]
	}
	return segment
}

// TestMigrationCreatesTheReadModelTables pins the #7126 PR3b-1a schema in
// the v1 baseline's pg_dump form: the read-model tables, the IMMUTABLE
// UTF8 wrapper, the generated digest key, and the autovacuum setting.
func TestMigrationCreatesTheReadModelTables(t *testing.T) {
	t.Parallel()

	sql := migrationSQL(t)
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS config_artifact_content_versions ( repo_id text NOT NULL, version bigint NOT NULL, bumped_xid xid8 NOT NULL, bumped_at timestamp with time zone NOT NULL )",
		"config_artifact_content_versions_pkey PRIMARY KEY (repo_id)",
		"CREATE TABLE IF NOT EXISTS config_artifact_repo_state ( repo_id text NOT NULL, content_version bigint, extractor_version integer NOT NULL, row_count integer, files_listed integer DEFAULT 0 NOT NULL, candidate_count integer DEFAULT 0 NOT NULL, candidates_read integer DEFAULT 0 NOT NULL, list_truncated boolean DEFAULT false NOT NULL, scope_id text DEFAULT ''::text NOT NULL, generation_id text DEFAULT ''::text NOT NULL, derived_at timestamp with time zone, failure_count integer DEFAULT 0 NOT NULL, last_error_class text, last_failure_at timestamp with time zone, last_failure_extractor_version integer )",
		"CREATE OR REPLACE FUNCTION config_artifact_utf8(t text) RETURNS bytea LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE RETURN convert_to(t, 'UTF8'::name)",
		"CREATE TABLE IF NOT EXISTS config_artifact_paths ( repo_id text NOT NULL, raw_path text NOT NULL, relative_path text NOT NULL, evidence_kind text NOT NULL, name_scoped boolean NOT NULL, row_digest bytea GENERATED ALWAYS AS (sha256(config_artifact_utf8(",
		"WITH (autovacuum_vacuum_scale_factor='0.02')",
		"config_artifact_paths_pkey PRIMARY KEY (repo_id, row_digest)",
		"CREATE TABLE IF NOT EXISTS config_artifact_backfill_markers ( marker_name text NOT NULL, completed_at timestamp with time zone NOT NULL )",
		"CREATE TABLE IF NOT EXISTS config_artifact_reconcile_cursor ( walk_name text NOT NULL, cursor text NOT NULL, updated_at timestamp with time zone NOT NULL )",
	} {
		if !containsSQLForTest(sql, want) {
			t.Errorf("baseline is missing\n  %s", want)
		}
	}
}

// TestMigrationLeavesContentFilesAlone pins the PR3b-1a boundary (S3 ruling
// 4.1): the read-model table definitions create tables only. Scoped to the
// five table segments plus the utf8 wrapper in the v1 baseline, this file
// segment must not touch content_files, create a trigger, or write a row.
func TestMigrationLeavesContentFilesAlone(t *testing.T) {
	t.Parallel()

	baseline := baselineSQLForTest()
	var segments []string
	for _, table := range []string{
		"config_artifact_content_versions",
		"config_artifact_repo_state",
		"config_artifact_paths",
		"config_artifact_backfill_markers",
		"config_artifact_reconcile_cursor",
	} {
		segments = append(segments, baselineSegmentForTest(t, baseline, "CREATE TABLE IF NOT EXISTS "+table))
	}
	fnStart := strings.Index(baseline, "CREATE OR REPLACE FUNCTION config_artifact_utf8")
	if fnStart < 0 {
		t.Fatal("baseline missing config_artifact_utf8 function")
	}
	fnEnd := strings.Index(baseline[fnStart:], ";")
	segments = append(segments, baseline[fnStart:fnStart+fnEnd+1])
	sql := strings.Join(segments, "\n")
	for _, forbidden := range []string{
		`content_files`,
		`TRIGGER`,
		`INSERT`,
		`UPDATE`,
		`DELETE`,
		`TRUNCATE`,
		`ALTER\s+TABLE`,
		`CREATE\s+INDEX`,
	} {
		if regexp.MustCompile(`(?i)\b` + forbidden + `\b`).MatchString(sql) {
			t.Errorf("read-model segments contain %q; PR3b-1a creates the read-model tables only", forbidden)
		}
	}
}

// containsSQLForTest is strings.Contains over case/whitespace-normalized SQL.
func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}
