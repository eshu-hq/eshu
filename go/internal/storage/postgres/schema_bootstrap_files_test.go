// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestApplyBootstrapExecutesDefinitionsInOrder(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	if err := ApplyBootstrap(context.Background(), exec); err != nil {
		t.Fatalf("ApplyBootstrap() error = %v, want nil", err)
	}

	got := exec.statements
	defs := BootstrapDefinitions()
	want := make([]string, 0, len(defs)+2)
	for _, def := range defs {
		if def.Name == "content_files_generation_id" {
			update := strings.Index(def.SQL, contentGenerationUpdateStart)
			analyze := strings.Index(def.SQL, contentGenerationAnalyzeStart)
			if update < 0 || analyze <= update {
				t.Fatal("migration 169 phase boundaries changed")
			}
			want = append(want, def.SQL[:update], def.SQL[update:analyze], def.SQL[analyze:])
			continue
		}
		want = append(want, def.SQL)
	}
	if len(got) != len(want) {
		t.Fatalf("ApplyBootstrap() executed %d statements, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("statement[%d] mismatch\n got: %q\nwant: %q", i, got[i], want[i])
		}
	}
}

func TestBootstrapSQLFilesMirrorDefinitions(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Clean(filepath.Join("..", "..", "..", ".."))
	for _, def := range BootstrapDefinitions() {
		path := filepath.Join(repoRoot, def.Path)
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%q) error = %v", path, err)
		}
		if strings.TrimSpace(string(got)) != strings.TrimSpace(def.SQL) {
			t.Fatalf("file %q does not match bootstrap definition %q", path, def.Name)
		}
	}
}

func TestValidateDefinitionsRejectsBlankValues(t *testing.T) {
	t.Parallel()

	err := ValidateDefinitions([]Definition{{Name: " ", Path: "x.sql", SQL: "SELECT 1;"}})
	if err == nil {
		t.Fatal("ValidateDefinitions() error = nil, want non-nil")
	}
}

func TestApplyDefinitionsUsesSessionLockTimeoutWhenSupported(t *testing.T) {
	t.Parallel()

	exec := &recordingLockTimeoutExecutor{}
	defs := []Definition{
		{Name: "alpha", Path: "001_alpha.sql", SQL: "CREATE TABLE IF NOT EXISTS alpha(id TEXT);"},
		{Name: "beta", Path: "002_beta.sql", SQL: "CREATE TABLE IF NOT EXISTS beta(id TEXT);"},
	}
	if err := ApplyDefinitionsWithLockTimeout(context.Background(), exec, defs, 750*time.Millisecond); err != nil {
		t.Fatalf("ApplyDefinitionsWithLockTimeout() error = %v, want nil", err)
	}
	if len(exec.statements) != len(defs) {
		t.Fatalf("statements = %d, want %d", len(exec.statements), len(defs))
	}
	for i, statement := range exec.statements {
		if statement != defs[i].SQL {
			t.Fatalf("statement %d = %q, want %q", i, statement, defs[i].SQL)
		}
		if exec.lockTimeouts[i] != 750*time.Millisecond {
			t.Fatalf("lock timeout %d = %s, want 750ms", i, exec.lockTimeouts[i])
		}
	}
}

func TestConcurrentIndexNamesForInvalidCleanup(t *testing.T) {
	t.Parallel()

	sql := `
CREATE TABLE IF NOT EXISTS example(id INTEGER);
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS example_value_idx
ON example (id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS "example_id_idx"
ON example (id);
`
	got := concurrentIndexNamesForInvalidCleanup(sql)
	want := []string{"example_value_idx", "example_id_idx"}
	if len(got) != len(want) {
		t.Fatalf("index names = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("index name %d = %q, want %q", i, got[i], want[i])
		}
	}
}

type recordingExecutor struct {
	statements []string
}

func (e *recordingExecutor) ExecContext(_ context.Context, statement string, _ ...any) (sql.Result, error) {
	e.statements = append(e.statements, statement)
	return result{}, nil
}

type result struct{}

func (result) LastInsertId() (int64, error) { return 0, nil }

func (result) RowsAffected() (int64, error) { return 0, nil }

type recordingLockTimeoutExecutor struct {
	statements   []string
	lockTimeouts []time.Duration
}

func (e *recordingLockTimeoutExecutor) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	panic("ApplyDefinitionsWithLockTimeout should use lock-timeout execution when available")
}

func (e *recordingLockTimeoutExecutor) execContextWithLockTimeout(
	_ context.Context,
	statement string,
	lockTimeout time.Duration,
) (sql.Result, error) {
	e.statements = append(e.statements, statement)
	e.lockTimeouts = append(e.lockTimeouts, lockTimeout)
	return result{}, nil
}

// statusReadinessKeysAtOrAfterCutover reports whether /readyz keys on a
// migration at or after the 524 cutover in bootstrap order with no
// deferred migration from the cutover onward, so a green readiness still
// proves 524 committed (partitioned fact_records, NOT NULL domain_family)
// even after later migrations such as 525/526 (#12975) ship.
func statusReadinessKeysAtOrAfterCutover(defs []Definition) bool {
	cutover, latest := -1, -1
	for i, def := range defs {
		if def.Path == factRecordsPartitionCutoverMigrationPath {
			cutover = i
		}
		if def.Path == latestStatusReadinessMigration.path {
			latest = i
		}
	}
	if cutover < 0 || latest < cutover {
		return false
	}
	for _, def := range defs[cutover : latest+1] {
		if isDomainFamilyNotNullDependentMigration(def.Path) {
			return false
		}
	}
	return true
}

func TestIsDomainFamilyNotNullDependentMigration(t *testing.T) {
	t.Parallel()

	defs := BootstrapDefinitions()
	deferred := map[string]bool{}
	for _, def := range defs {
		if isDomainFamilyNotNullDependentMigration(def.Path) {
			deferred[def.Path] = true
		}
	}
	if len(deferred) != 4 ||
		!deferred[domainFamilyNotNullNotValidMigrationPath] ||
		!deferred[domainFamilyNotNullValidateMigrationPath] ||
		!deferred[factRecordsPartitionShadowMigrationPath] ||
		!deferred[factRecordsPartitionDeltaTriggerMigrationPath] ||
		deferred[factRecordsPartitionCutoverMigrationPath] {
		t.Fatalf("deferred migrations = %v, want exact set {515, 516, 517, 517b} with 522 never deferred", deferred)
	}
	// 523b (#12940) must apply on a mid-backfill database before 524
	// refuses, and /readyz must key on a receipt at or after 524 in
	// bootstrap order (524 itself, or a later never-deferred migration
	// such as 525/526, #12975): a 523b receipt alone never proves the
	// cutover committed, and an ordered later receipt proves it because
	// 524 can only commit on partitioned, NOT NULL fact_records.
	if !statusReadinessKeysAtOrAfterCutover(defs) {
		t.Fatalf("/readyz migration = %q, want a never-deferred migration at or after the 524 cutover %q in bootstrap order", latestStatusReadinessMigration.path, factRecordsPartitionCutoverMigrationPath)
	}
	for _, mustApply := range []string{
		"go/internal/storage/postgres/migrations/514_drop_fact_records_domain_family_fact_id_uniq.sql",
		"go/internal/storage/postgres/migrations/523b_fact_records_stop_write_triggers_allow_domain_family_backfill.sql",
	} {
		if isDomainFamilyNotNullDependentMigration(mustApply) {
			t.Fatalf("migration %q must not be deferred when domain_family NULL rows exist", mustApply)
		}
	}
	// Semantic RED/GREEN guard on statusReadinessSchemaQuery: parse the exact
	// SQL connective (OR), the $1 IN (...) deferred path set, and the fallback
	// receipt predicate (path, variant, checksum), then evaluate positive and
	// negative states without relying on substring checks alone.
	type receipt struct{ path, variant, checksum string }
	parseReadinessSQL := func(sqlText string) (func(p1, p2 string, rows []receipt) bool, error) {
		re := regexp.MustCompile(`(?s)EXISTS\s*\(\s*SELECT 1 FROM eshu_schema_migrations\s+WHERE path = \$1\s+AND variant = 'full'\s+AND checksum_sha256 = \$2\s*\)\s+(OR|AND)\s+\(\s*\$1 IN \(\s*([^)]+)\s*\)\s+AND EXISTS \(\s*SELECT 1 FROM eshu_schema_migrations\s+WHERE path = '([^']+)'\s+AND variant = '([^']+)'\s+AND checksum_sha256 = '([^']+)'\s*\)\s*\)`)
		m := re.FindStringSubmatch(sqlText)
		if len(m) != 6 {
			return nil, os.ErrInvalid
		}
		connective, inRaw, fbPath, fbVariant, fbChecksum := m[1], m[2], m[3], m[4], m[5]
		inSet := map[string]bool{}
		for _, tok := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(inRaw, -1) {
			inSet[tok[1]] = true
		}
		return func(p1, p2 string, rows []receipt) bool {
			has := func(path, variant, checksum string) bool {
				for _, r := range rows {
					if r.path == path && r.variant == variant && r.checksum == checksum {
						return true
					}
				}
				return false
			}
			primary := has(p1, "full", p2)
			fallback := inSet[p1] && has(fbPath, fbVariant, fbChecksum)
			if connective == "AND" {
				return primary && fallback
			}
			return primary || fallback
		}, nil
	}

	eval, err := parseReadinessSQL(statusReadinessSchemaQuery)
	if err != nil {
		t.Fatalf("statusReadinessSchemaQuery failed strict SQL grammar check: %v\n%s", err, statusReadinessSchemaQuery)
	}
	const path514 = "go/internal/storage/postgres/migrations/514_drop_fact_records_domain_family_fact_id_uniq.sql"
	checksum514 := migrationChecksum(MigrationSQL("drop_fact_records_domain_family_fact_id_uniq"))
	valid514 := []receipt{{path: path514, variant: "full", checksum: checksum514}}

	for _, p := range []string{
		domainFamilyNotNullNotValidMigrationPath,
		domainFamilyNotNullValidateMigrationPath,
		factRecordsPartitionShadowMigrationPath,
		factRecordsPartitionDeltaTriggerMigrationPath,
	} {
		if !eval(p, "latest-sha", valid514) {
			t.Fatalf("readiness SQL rejected deferred migration %q with valid 514 full receipt", p)
		}
	}
	if !eval("go/internal/storage/postgres/migrations/524_future.sql", "sha524", []receipt{{path: "go/internal/storage/postgres/migrations/524_future.sql", variant: "full", checksum: "sha524"}}) {
		t.Fatal("readiness SQL rejected exact latest receipt")
	}
	for _, neg := range []struct {
		name string
		p1   string
		rows []receipt
	}{
		{"missing_514", factRecordsPartitionDeltaTriggerMigrationPath, nil},
		{"partial_514", factRecordsPartitionDeltaTriggerMigrationPath, []receipt{{path: path514, variant: "deferred", checksum: checksum514}}},
		{"corrupt_514_checksum", factRecordsPartitionDeltaTriggerMigrationPath, []receipt{{path: path514, variant: "full", checksum: "deadbeef"}}},
		// PR4b fail-closed: a 524 binary serves ON CONFLICT
		// (domain_family, fact_id), which fails 42P10 until 524 commits,
		// so /readyz must never bypass 519-523 via the 514 fallback once
		// 524 is the latest migration.
		{"pr4b_524_fails_closed_without_receipt", factRecordsPartitionCutoverMigrationPath, valid514},
		{"post_524_disables_fallback", "go/internal/storage/postgres/migrations/525_future.sql", valid514},
	} {
		if eval(neg.p1, "latest-sha", neg.rows) {
			t.Fatalf("readiness SQL case %s = true, want false", neg.name)
		}
	}
	// RED self-checks: mutating OR->AND or corrupting the 514 checksum literal must fail the guard.
	if mutatedEval, err := parseReadinessSQL(strings.Replace(statusReadinessSchemaQuery, ") OR (", ") AND (", 1)); err != nil || mutatedEval(factRecordsPartitionDeltaTriggerMigrationPath, "latest-sha", valid514) {
		t.Fatal("OR->AND mutant was not caught by readiness SQL guard")
	}
	if mutatedEval, err := parseReadinessSQL(strings.Replace(statusReadinessSchemaQuery, checksum514, "000000", 1)); err != nil || mutatedEval(factRecordsPartitionDeltaTriggerMigrationPath, "latest-sha", valid514) {
		t.Fatal("checksum514 drift mutant was not caught by readiness SQL guard")
	}
}
