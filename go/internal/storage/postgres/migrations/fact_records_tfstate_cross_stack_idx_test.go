// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func TestTfstateCrossStackMigrationsShape(t *testing.T) {
	t.Parallel()

	defs := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		defs[def.Name] = def
	}

	normSQL := func(name string) string {
		t.Helper()
		def, ok := defs[name]
		if !ok {
			t.Fatalf("BootstrapDefinitions() missing %q", name)
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		code = strings.ReplaceAll(code, " )", ")")
		if strings.Count(code, ";") != 1 {
			t.Fatalf("%s must hold exactly one statement, got %d semicolons:\n%s", name, strings.Count(code, ";"), code)
		}
		return code
	}

	fnSQL := normSQL("eshu_tfstate_resource_anchor_keys_v1")
	for _, want := range []string{
		"CREATE OR REPLACE FUNCTION eshu_tfstate_resource_anchor_keys_v1(p_payload jsonb) RETURNS text[] LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE",
		"'v:' || btrim(COALESCE(p_payload->'attributes'->>'id', ''))",
		"'v:' || btrim(COALESCE(p_payload->'attributes'->>'name', ''))",
		"'a:' || btrim(e->>'value_hash')",
		"octet_length(k) <= 2048",
	} {
		if !strings.Contains(fnSQL, want) {
			t.Fatalf("migration 454 SQL missing %q:\n%s", want, fnSQL)
		}
	}

	ginSQL := normSQL("fact_records_tfstate_resource_anchor_keys_v1_idx")
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_tfstate_resource_anchor_keys_v1_idx ON fact_records USING GIN (eshu_tfstate_resource_anchor_keys_v1(payload))",
		"fact_kind = 'terraform_state_resource'",
		"is_tombstone = FALSE",
		"COALESCE(payload->>'type', '') <> 'terraform_remote_state'",
	} {
		if !strings.Contains(ginSQL, want) {
			t.Fatalf("migration 455 SQL missing %q:\n%s", want, ginSQL)
		}
	}

	typeSQL := normSQL("fact_records_terraform_state_managed_type_idx")
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_state_managed_type_idx ON fact_records",
		"lower(btrim(COALESCE(payload->>'type', '')))",
		"fact_kind = 'terraform_state_resource'",
		"is_tombstone = FALSE",
		"COALESCE(payload->>'mode', '') = 'managed'",
	} {
		if !strings.Contains(typeSQL, want) {
			t.Fatalf("migration 456 SQL missing %q:\n%s", want, typeSQL)
		}
	}
}
