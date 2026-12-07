// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func TestContentEntitiesConfigKindPartialIdxMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "content_entities_config_kind_partial_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no content_entities_config_kind_partial_idx migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	for _, needle := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS content_entities_config_kind_partial_idx ON content_entities",
		"repo_id, relative_path, start_line, entity_id, (metadata->>'config_kind')",
		"entity_type = 'Variable'",
		"'datasource'",
		"'jndi_resource'",
		"'servlet_declaration'",
		"'secret_reference'",
	} {
		if !strings.Contains(code, needle) {
			t.Fatalf("migration SQL missing %q in %s", needle, code)
		}
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
}
