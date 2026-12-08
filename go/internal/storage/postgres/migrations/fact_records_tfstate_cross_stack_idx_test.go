// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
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

	tagObsSQL := normSQL("fact_records_tfstate_tag_observation_keyset_idx")
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_tfstate_tag_observation_keyset_idx ON fact_records (scope_id, generation_id, fact_id)",
		"fact_kind = 'terraform_state_tag_observation'",
		"is_tombstone = FALSE",
	} {
		if !strings.Contains(tagObsSQL, want) {
			t.Fatalf("migration 457 SQL missing %q:\n%s", want, tagObsSQL)
		}
	}
}

// TestFactRecordsTfstateCrossStackIndexesMatchSQLProbes couples the partial
// index predicates and expressions in migrations 180, 454, 455, 456, and 457 to
// the shipped SQL probes in go/internal/storage/postgres/tfstate/cross_stack_lookup_sql.go
// via AST constant extraction (avoiding a migrations<->tfstate test cycle) so
// neither side can drift silently without breaking hermetic CI.
func TestFactRecordsTfstateCrossStackIndexesMatchSQLProbes(t *testing.T) {
	t.Parallel()

	sqlConsts := parseCrossStackSQLConstants(t, filepath.Join("..", "tfstate", "cross_stack_lookup_sql.go"))
	defs := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		defs[def.Name] = def
	}

	normalizeCode := func(raw string) string {
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(raw, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		code = strings.ReplaceAll(code, " )", ")")
		return strings.TrimSuffix(code, ";")
	}

	extractWhereClause := func(name string) (string, string) {
		t.Helper()
		def, ok := defs[name]
		if !ok {
			t.Fatalf("BootstrapDefinitions() missing %q", name)
		}
		norm := normalizeCode(def.SQL)
		before, where, found := strings.Cut(norm, " WHERE ")
		if !found || strings.TrimSpace(where) == "" {
			t.Fatalf("%s missing WHERE predicate:\n%s", name, norm)
		}
		return before, strings.TrimSpace(where)
	}

	stripFactAlias := func(sqlText string) string {
		compact := strings.Join(strings.Fields(sqlText), " ")
		return strings.ReplaceAll(compact, "fact.", "")
	}

	// Migration 180 partial ARN expression index -> crossStackARNProbeSQL.
	arnHeader, arnWhere := extractWhereClause("fact_records_terraform_state_resource_arn_idx")
	if !strings.Contains(arnHeader, "ON fact_records((payload->'attributes'->>'arn'))") &&
		!strings.Contains(arnHeader, "ON fact_records ((payload->'attributes'->>'arn'))") {
		t.Fatalf("migration 180 expression changed:\n%s", arnHeader)
	}
	arnProbe := stripFactAlias(sqlConsts["crossStackARNProbeSQL"])
	if !strings.Contains(arnProbe, arnWhere) {
		t.Fatalf("crossStackARNProbeSQL drifted from migration 180 WHERE clause %q:\n%s", arnWhere, arnProbe)
	}
	if !strings.Contains(arnProbe, "payload->'attributes'->>'arn' = aws_arn.arn") {
		t.Fatalf("crossStackARNProbeSQL missing ARN equality on indexed expression:\n%s", arnProbe)
	}

	// Migrations 454 & 455 partial GIN anchor index -> crossStackIDAndAnchorSQL.
	fnDef, ok := defs["eshu_tfstate_resource_anchor_keys_v1"]
	if !ok {
		t.Fatal("BootstrapDefinitions() missing eshu_tfstate_resource_anchor_keys_v1")
	}
	fnSQL := normalizeCode(fnDef.SQL)
	anchorProbe := stripFactAlias(sqlConsts["crossStackIDAndAnchorSQL"])
	for _, fnFragment := range []string{
		"'v:' || btrim(",
		"'a:' || btrim(",
		"octet_length(k) <= 2048",
	} {
		if !strings.Contains(fnSQL, fnFragment) || !strings.Contains(anchorProbe, fnFragment) {
			t.Fatalf("crossStackIDAndAnchorSQL or migration 454 drifted on anchor-key fragment %q", fnFragment)
		}
	}
	ginHeader, ginWhere := extractWhereClause("fact_records_tfstate_resource_anchor_keys_v1_idx")
	if !strings.Contains(ginHeader, "USING GIN (eshu_tfstate_resource_anchor_keys_v1(payload))") &&
		!strings.Contains(ginHeader, "USING GIN(eshu_tfstate_resource_anchor_keys_v1(payload))") {
		t.Fatalf("migration 455 GIN expression changed:\n%s", ginHeader)
	}
	if !strings.Contains(anchorProbe, ginWhere) {
		t.Fatalf("crossStackIDAndAnchorSQL drifted from migration 455 WHERE clause %q:\n%s", ginWhere, anchorProbe)
	}
	if !strings.Contains(anchorProbe, "eshu_tfstate_resource_anchor_keys_v1(payload) && p.keys") {
		t.Fatalf("crossStackIDAndAnchorSQL missing GIN overlap operator on indexed expression:\n%s", anchorProbe)
	}

	// Migration 456 partial managed resource-type B-tree index -> crossStackTagStateResourcesSQL.
	typeHeader, typeWhere := extractWhereClause("fact_records_terraform_state_managed_type_idx")
	if !strings.Contains(typeHeader, "((lower(btrim(COALESCE(payload->>'type', '')))), scope_id, fact_id ASC)") {
		t.Fatalf("migration 456 B-tree key columns changed:\n%s", typeHeader)
	}
	tagProbe := stripFactAlias(sqlConsts["crossStackTagStateResourcesSQL"])
	if !strings.Contains(tagProbe, typeWhere) {
		t.Fatalf("crossStackTagStateResourcesSQL drifted from migration 456 WHERE clause %q:\n%s", typeWhere, tagProbe)
	}
	if !strings.Contains(tagProbe, "lower(btrim(COALESCE(payload->>'type', ''))) = req.resource_type") {
		t.Fatalf("crossStackTagStateResourcesSQL missing type equality matching migration 456:\n%s", tagProbe)
	}

	// Migration 457 partial tag-observation keyset B-tree index -> crossStackTagObservationsSQL.
	obsHeader, obsWhere := extractWhereClause("fact_records_tfstate_tag_observation_keyset_idx")
	if !strings.Contains(obsHeader, "ON fact_records(scope_id, generation_id, fact_id)") &&
		!strings.Contains(obsHeader, "ON fact_records (scope_id, generation_id, fact_id)") {
		t.Fatalf("migration 457 B-tree key columns changed:\n%s", obsHeader)
	}
	obsProbe := stripFactAlias(sqlConsts["crossStackTagObservationsSQL"])
	if !strings.Contains(obsProbe, obsWhere) {
		t.Fatalf("crossStackTagObservationsSQL drifted from migration 457 WHERE clause %q:\n%s", obsWhere, obsProbe)
	}
	for _, want := range []string{
		"scope_id = req.scope_id",
		"generation_id = req.generation_id",
		"fact_id > CASE WHEN req.scope_id = $5::text AND $5::text <> '' THEN $6::text ELSE '' END",
	} {
		if !strings.Contains(obsProbe, want) {
			t.Fatalf("crossStackTagObservationsSQL missing keyset seek predicate %q matching migration 457:\n%s", want, obsProbe)
		}
	}
}

func parseCrossStackSQLConstants(t *testing.T, path string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := make(map[string]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("unquote %s.%s: %v", path, name.Name, err)
				}
				out[name.Name] = val
			}
		}
	}
	for _, required := range []string{
		"crossStackARNProbeSQL",
		"crossStackIDAndAnchorSQL",
		"crossStackTagStateResourcesSQL",
		"crossStackTagObservationsSQL",
	} {
		if strings.TrimSpace(out[required]) == "" {
			t.Fatalf("%s missing string constant %q", path, required)
		}
	}
	return out
}
