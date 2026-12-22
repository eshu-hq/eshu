// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"path"
	"strings"
	"testing"
)

// TestRelationshipGenerationsActiveIdxMigrationShape pins migration 546
// (#10825): one sole CREATE INDEX CONCURRENTLY statement on
// relationship_generations over (generation_id, scope) WHERE status = 'active'.
func TestRelationshipGenerationsActiveIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "relationship_generations_active_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no relationship_generations_active_idx migration")
	}
	if got, want := path.Base(found.Path), "546_relationship_generations_active_idx.sql"; got != want {
		t.Fatalf("migration path basename = %q, want %q", got, want)
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	want := "CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_generations_active_generation_idx" +
		" ON relationship_generations (generation_id, scope) WHERE status = 'active';"
	if code != want {
		t.Fatalf("migration SQL drifted:\ngot:  %s\nwant: %s", code, want)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
