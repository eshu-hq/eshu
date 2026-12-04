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

	t.Run("419_markers_table", func(t *testing.T) {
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
				t.Fatalf("419 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})

	t.Run("420_v0_concurrent_index", func(t *testing.T) {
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
				t.Fatalf("420 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})

	t.Run("421_unconditional_markers_concurrent_index", func(t *testing.T) {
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
				t.Fatalf("421 missing %q", want)
			}
		}
		assertSoleStatement(t, def.Name, def.SQL)
	})
}
