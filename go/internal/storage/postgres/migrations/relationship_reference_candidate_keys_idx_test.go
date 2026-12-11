// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func TestRelationshipReferenceCandidateKeysMigrationsShape(t *testing.T) {
	t.Parallel()

	byName := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		byName[def.Name] = def
	}

	assertSoleStatement := func(t *testing.T, name, sqlText string) {
		t.Helper()
		var code strings.Builder
		for line := range strings.Lines(sqlText) {
			if i := strings.Index(line, "--"); i >= 0 {
				line = line[:i]
			}
			code.WriteString(line + "\n")
		}
		if got := strings.Count(code.String(), ";"); got != 1 {
			t.Fatalf("%s must hold exactly one statement, got %d semicolons", name, got)
		}
	}

	t.Run("421_markers_table", func(t *testing.T) {
		t.Parallel()
		def, ok := byName["relationship_reference_candidate_keys_backfill_markers"]
		if !ok {
			t.Fatal("missing relationship_reference_candidate_keys_backfill_markers migration")
		}
		for _, want := range []string{
			"CREATE TABLE IF NOT EXISTS relationship_reference_candidate_keys_backfill_markers",
			"marker_name TEXT PRIMARY KEY",
			"completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
		} {
			if !strings.Contains(def.SQL, want) {
				t.Fatalf("421 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})

	t.Run("422_v0_concurrent_index", func(t *testing.T) {
		t.Parallel()
		def, ok := byName["relationship_reference_candidate_keys_v0_idx"]
		if !ok {
			t.Fatal("missing relationship_reference_candidate_keys_v0_idx migration")
		}
		for _, want := range []string{
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_v0_idx",
			"ON relationship_reference_candidate_keys (fact_id)",
			"WHERE keys_version < 2;",
		} {
			if !strings.Contains(def.SQL, want) {
				t.Fatalf("422 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})

	t.Run("423_unconditional_markers_concurrent_index", func(t *testing.T) {
		t.Parallel()
		def, ok := byName["relationship_reference_candidate_keys_unconditional_markers_idx"]
		if !ok {
			t.Fatal("missing relationship_reference_candidate_keys_unconditional_markers_idx migration")
		}
		for _, want := range []string{
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_unconditional_markers_idx",
			"ON relationship_reference_candidate_keys (scope_id, generation_id, fact_id)",
			"WHERE keys_version >= 2",
			"um_kind_application",
			"OR um_artifact_argocd",
			"OR um_argocd_applications",
			"OR um_argocd_applicationsets",
			"OR um_flux_git_repositories",
		} {
			if !strings.Contains(def.SQL, want) {
				t.Fatalf("423 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})

	t.Run("489_reference_tokens_column", func(t *testing.T) {
		t.Parallel()
		def, ok := byName["relationship_reference_candidate_keys_reference_tokens"]
		if !ok {
			t.Fatal("missing relationship_reference_candidate_keys_reference_tokens migration")
		}
		for _, want := range []string{
			"ALTER TABLE relationship_reference_candidate_keys",
			"ADD COLUMN IF NOT EXISTS reference_tokens TEXT[] NOT NULL DEFAULT '{}'::text[];",
		} {
			if !strings.Contains(def.SQL, want) {
				t.Fatalf("489 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})

	t.Run("490_pre_v3_concurrent_index", func(t *testing.T) {
		t.Parallel()
		def, ok := byName["relationship_reference_candidate_keys_pre_v3_idx"]
		if !ok {
			t.Fatal("missing relationship_reference_candidate_keys_pre_v3_idx migration")
		}
		for _, want := range []string{
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_pre_v3_idx",
			"ON relationship_reference_candidate_keys (fact_id)",
			"WHERE keys_version < 3;",
		} {
			if !strings.Contains(def.SQL, want) {
				t.Fatalf("490 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})

	t.Run("491_tokens_gin_concurrent_index", func(t *testing.T) {
		t.Parallel()
		def, ok := byName["relationship_reference_candidate_keys_tokens_gin_idx"]
		if !ok {
			t.Fatal("missing relationship_reference_candidate_keys_tokens_gin_idx migration")
		}
		for _, want := range []string{
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_tokens_gin_idx",
			"ON relationship_reference_candidate_keys",
			"USING gin (reference_tokens)",
			"WITH (fastupdate = off)",
			"WHERE keys_version >= 3;",
		} {
			if !strings.Contains(def.SQL, want) {
				t.Fatalf("491 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})
}
