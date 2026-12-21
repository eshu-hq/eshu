// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestFactKeyPartitionIndexMigrations pins the #7420 (scope_id,
// generation_id, fact_id) indexes on the two package key sidecars. The
// explicit retention child deletes key on (scope_id, generation_id); without
// a scope-leading index the package key deletes plan as a sequential scan of
// the whole table (measured 67,368 pages at a 5% share). Each build must stay
// a sole CONCURRENTLY statement: the migration coordinator runs such a file
// in autocommit without the bootstrap lock_timeout (#7004), and PostgreSQL
// rejects a concurrent build inside a transaction block.
func TestFactKeyPartitionIndexMigrations(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, index, table string }{
		{"package_manifest_consumption_keys_partition_idx", "package_manifest_consumption_keys_partition_idx", "package_manifest_consumption_keys"},
		{"package_registry_identity_keys_partition_idx", "package_registry_identity_keys_partition_idx", "package_registry_identity_keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			migration := migrationSQLOrEmpty(tc.name)
			if migration == "" {
				t.Fatalf("migration %q is not embedded", tc.name)
			}
			normalized := strings.Join(strings.Fields(migration), " ")
			for _, fragment := range []string{
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + tc.index,
				"ON " + tc.table + " (scope_id, generation_id, fact_id)",
			} {
				if !strings.Contains(normalized, fragment) {
					t.Fatalf("migration %q missing %q", tc.name, fragment)
				}
			}
			_, statement, found := strings.Cut(migration, "CREATE INDEX")
			if !found {
				t.Fatalf("migration %q has no CREATE INDEX statement", tc.name)
			}
			if terminators := strings.Count(statement, ";"); terminators != 1 {
				t.Fatalf("concurrent index migration %q has %d SQL statements, want one", tc.name, terminators)
			}
			if !coordination.IsSoleConcurrentIndexStatement(migration) {
				t.Fatalf("migration %q is not one isolated concurrent-index statement", tc.name)
			}
		})
	}
}

// migrationSQLOrEmpty returns the named migration's SQL, or "" when it is
// not embedded, so a missing file fails the test instead of panicking.
func migrationSQLOrEmpty(name string) string {
	for _, def := range BootstrapDefinitions() {
		if def.Name == name {
			return def.SQL
		}
	}
	return ""
}

// TestRetentionKeyIndexCheckCoversFactKeyPartitionIndexes pins the #7420
// extension of the #7279 refusal: the one key index check statement names
// every key sidecar partition index the explicit deletes probe, with its
// three-column shape, so a missing or INVALID one refuses the cycle.
func TestRetentionKeyIndexCheckCoversFactKeyPartitionIndexes(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"fact_records_content_entity_key_idx",
		"('relationship_reference_candidate_keys_partition_idx', 'relationship_reference_candidate_keys')",
		"('package_manifest_consumption_keys_partition_idx', 'package_manifest_consumption_keys')",
		"('package_registry_identity_keys_partition_idx', 'package_registry_identity_keys')",
		"ARRAY['scope_id', 'generation_id', 'fact_id']",
		"index_state.indisvalid",
		// #10512: the intents generation index arm, exact shape.
		"shared_projection_intents_generation_idx",
		// #10525: the work-items generation index arm (migration 294).
		"fact_work_items_generation_idx",
		"fact_work_items",
		// #10880: the supports generation index arm (migration 338).
		"supply_chain_impact_finding_supports_generation_idx",
		"ARRAY['generation_id']",
		"index_state.indpred IS NULL",
	} {
		if !strings.Contains(generationRetentionKeyIndexesQuery, want) {
			t.Errorf("key index check is missing %q", want)
		}
	}
}

// TestGenerationRetentionPruningAndPartitionSafeProbeSQL pins #12923 / #11944 /
// #13121: the three fixed-kind content prune statements prune post-524
// LIST-partitioned fact_records strictly to fact_records_code while preserving
// pre-524 NULL-family rows via `(alias.domain_family = 'code' OR
// alias.domain_family IS NULL)` (never a bare `domain_family = 'code'` filter
// that would treat retained active NULL-family rows as absent and delete live
// content). The retention key index readiness probe still accepts fact_records
// itself or its attached fact_records_code child partition via pg_inherits.
func TestGenerationRetentionPruningAndPartitionSafeProbeSQL(t *testing.T) {
	t.Parallel()

	const (
		wantFact     = "(fact.domain_family = 'code' OR fact.domain_family IS NULL)"
		wantRetained = "(retained.domain_family = 'code' OR retained.domain_family IS NULL)"
	)

	for _, tc := range []struct {
		name  string
		query string
	}{
		{"prune_content_file_references", pruneContentFileReferencesForGenerationsQuery},
		{"prune_content_entities", pruneContentEntitiesForGenerationsQuery},
		{"prune_content_files", pruneContentFilesForGenerationsQuery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Count(tc.query, wantFact); got != 1 {
				t.Fatalf("%s: count(%q) = %d, want 1", tc.name, wantFact, got)
			}
			if got := strings.Count(tc.query, wantRetained); got != 1 {
				t.Fatalf("%s: count(%q) = %d, want 1", tc.name, wantRetained, got)
			}
			if got := strings.Count(tc.query, "domain_family"); got != 4 {
				t.Fatalf("%s: total domain_family mentions = %d, want 4 (must stay NULL-safe)", tc.name, got)
			}
		})
	}

	for _, want := range []string{
		"index_state.indrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records'))",
		"FROM pg_inherits AS inh",
		"inh.inhparent = to_regclass(format('%I.%I', current_schema(), 'fact_records'))",
		"inh.inhrelid = index_state.indrelid",
		"inh.inhrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records_code'))",
	} {
		if !strings.Contains(generationRetentionKeyIndexesQuery, want) {
			t.Fatalf("generationRetentionKeyIndexesQuery missing %q", want)
		}
	}
}

var (
	domainFamilySetAssignPattern   = regexp.MustCompile(`(?i)\bSET\s+domain_family\s*=`)
	domainFamilyLHSFilterPattern   = regexp.MustCompile(`(?i)\bdomain_family(?:\s*::\s*[a-z0-9_\[\]]+)?\s*(=|<>|!=|\bIN\s*\(|\bIS\s+(?:NOT\s+)?DISTINCT\s+FROM\b)`)
	domainFamilyRHSFilterPattern   = regexp.MustCompile(`(?i)(=|<>|!=|\bDISTINCT\s+FROM)\s*(?:[a-z0-9_]+\.)?domain_family\b`)
	domainFamilyWhitespaceCollapse = regexp.MustCompile(`\s+`)
)

func findPrematureDomainFamilyFilter(src string) (string, bool) {
	var kept []string
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		kept = append(kept, trimmed)
	}
	joined := domainFamilyWhitespaceCollapse.ReplaceAllString(strings.Join(kept, " "), " ")
	sanitized := domainFamilySetAssignPattern.ReplaceAllString(joined, "SET _df_assign_")
	if m := domainFamilyLHSFilterPattern.FindString(sanitized); m != "" {
		return m, true
	}
	if m := domainFamilyRHSFilterPattern.FindString(sanitized); m != "" {
		return m, true
	}
	return "", false
}

// TestNoPrematureDomainFamilyReaderFiltersWhileDeferred is a structural guard
// (#12923): as long as migrations 515/516 (domain_family NOT NULL) can be
// deferred with a green /readyz in ApplyBootstrap, live clusters can contain
// active fact_records rows with domain_family IS NULL. Once migration 522
// (fact_records LIST partition cutover) is the enforced latest migration
// (fail-closed in both ApplyBootstrap and /readyz), live readers only ever
// run against partitioned fact_records where domain_family is NOT NULL, so
// partition-pruning reader predicates are safe and required.
func TestNoPrematureDomainFamilyReaderFiltersWhileDeferred(t *testing.T) {
	t.Parallel()

	if !isDomainFamilyNotNullDependentMigration(domainFamilyNotNullNotValidMigrationPath) ||
		!isDomainFamilyNotNullDependentMigration(domainFamilyNotNullValidateMigrationPath) {
		return
	}
	// Post-cutover binaries fail closed in ApplyBootstrap and /readyz
	// unless the 524 cutover has committed (which requires partitioned
	// fact_records with NOT NULL domain_family), so they can never serve
	// reads over NULL domain_family rows. Keying readiness on a later
	// never-deferred migration (525/526, #12975) preserves the proof
	// because bootstrap receipts are ordered.
	if statusReadinessKeysAtOrAfterCutover(BootstrapDefinitions()) {
		return
	}

	repoRoot := filepath.Join("..", "..", "..", "..")
	if _, err := os.Stat(filepath.Join(repoRoot, "go", "go.mod")); err != nil {
		t.Fatalf("resolve repo root %q: %v", repoRoot, err)
	}

	var violations []string
	for _, sub := range []string{"go", "sdk"} {
		root := filepath.Join(repoRoot, sub)
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				base := filepath.Base(path)
				if base == "migrations" || base == "testdata" || base == "testfixtures" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			slashed := filepath.ToSlash(rel)
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if match, found := findPrematureDomainFamilyFilter(string(raw)); found {
				violations = append(violations, slashed+" ("+strconv.Itoa(len(raw))+"B): matched "+match)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", sub, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("found premature domain_family filter predicates while 515/516 are deferrable (#12923):\n%s", strings.Join(violations, "\n"))
	}
}

func TestDomainFamilyFilterGuardCatchesMutants(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{
		"WHERE fact.domain_family = 'code'",
		"WHERE 'code' = fact.domain_family",
		"AND domain_family = ANY($3::text[])",
		"AND domain_family::text = $1",
		"AND domain_family <> 'code'",
		"AND domain_family IN ('code', 'operations')",
		"AND domain_family IS NOT DISTINCT FROM fact_domain_family(fact_kind)",
		"AND 'code' IS NOT DISTINCT FROM fact.domain_family",
		"WHERE fact.domain_family\n  = 'code'",
	} {
		if _, found := findPrematureDomainFamilyFilter(bad); !found {
			t.Errorf("guard missed mutant %q", bad)
		}
	}
	for _, ok := range []string{
		"UPDATE fact_records SET domain_family = v.domain_family WHERE domain_family IS NULL",
		"SELECT 1 FROM fact_records WHERE domain_family IS NULL LIMIT 1",
		"// comment mentioning domain_family = 'code'",
	} {
		if match, found := findPrematureDomainFamilyFilter(ok); found {
			t.Errorf("guard false-positived on %q (matched %q)", ok, match)
		}
	}
}
