// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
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

// TestGenerationRetentionPruningAndPartitionSafeProbeSQL pins #11944 PR4a:
// the three fixed-kind content prune statements carry domain_family = 'code'
// on both candidate_keys and doomed fact_records scans, and the retention key
// index readiness probe accepts fact_records itself or its attached
// fact_records_code child partition via pg_inherits. A same-named index on a
// sibling partition must not satisfy the probe: the statements only ever read
// the code partition.
func TestGenerationRetentionPruningAndPartitionSafeProbeSQL(t *testing.T) {
	t.Parallel()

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
			if !strings.Contains(tc.query, "fact.domain_family = 'code'") {
				t.Fatalf("%s missing fact.domain_family = 'code' partition-pruning predicate", tc.name)
			}
			if !strings.Contains(tc.query, "retained.domain_family = 'code'") {
				t.Fatalf("%s missing retained.domain_family = 'code' partition-pruning predicate", tc.name)
			}
		})
	}

	for _, want := range []string{
		"index_state.indrelid = to_regclass('fact_records')",
		"FROM pg_inherits AS inh",
		"inh.inhparent = to_regclass('fact_records')",
		"inh.inhrelid = index_state.indrelid",
		"inh.inhrelid = to_regclass('fact_records_code')",
	} {
		if !strings.Contains(generationRetentionKeyIndexesQuery, want) {
			t.Fatalf("generationRetentionKeyIndexesQuery missing %q", want)
		}
	}
}
