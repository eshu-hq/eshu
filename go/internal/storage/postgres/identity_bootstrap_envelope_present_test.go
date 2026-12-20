// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// wildcardColumnReadPattern matches wildcard column projections (SELECT *,
// SELECT DISTINCT *, SELECT alias.*, RETURNING *, RETURNING alias.*) that
// would implicitly read sealed_credential without naming the column.
var wildcardColumnReadPattern = regexp.MustCompile(`(?i)\b(?:select(?:\s+distinct)?|returning)\s+(?:[a-z_][a-z0-9_]*\.)?\*`)

// commaWildcardColumnReadPattern matches comma-star projections in a longer
// column list (SELECT tenant_id, *, SELECT tenant_id, alias.*,
// RETURNING consumed_at, *), which the SELECT/RETURNING-anchored pattern
// above misses. It requires the star (optionally alias-qualified) directly
// after the comma, so COUNT(*) and multiplication (a * b) do not match.
var commaWildcardColumnReadPattern = regexp.MustCompile(`(?i),\s*(?:[a-z_][a-z0-9_]*\.)?\*`)

func hasWildcardColumnRead(query string) bool {
	return wildcardColumnReadPattern.MatchString(query) || commaWildcardColumnReadPattern.MatchString(query)
}

// parseBootstrapCredentialSQLConstants parses
// identity_bootstrap_credential_sql.go directly with go/parser so any new SQL
// constant added to that file is automatically covered by the #12822
// ciphertext-read invariant without maintaining a manual list.
func parseBootstrapCredentialSQLConstants(t *testing.T) map[string]string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve caller path for identity_bootstrap_credential_sql.go")
	}
	sqlFile := filepath.Join(filepath.Dir(thisFile), "identity_bootstrap_credential_sql.go")
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, sqlFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", sqlFile, err)
	}
	out := make(map[string]string)
	for _, decl := range parsed.Decls {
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
					t.Fatalf("unquote const %s: %v", name.Name, err)
				}
				out[name.Name] = val
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("parsed 0 string constants from %s", sqlFile)
	}
	return out
}

// stripAllowedSealedCredentialWriteTargets removes only the exact write-only
// column targets (UPDATE SET assignments and generateBootstrapCredentialQuery's
// INSERT column-list entry) that require UPDATE/INSERT privilege rather than
// SELECT privilege. Any remaining mention of sealed_credential anywhere in the
// statement (SELECT list, SET RHS expression, CASE, WHERE, RETURNING) is a
// ciphertext read that fails the invariant.
func stripAllowedSealedCredentialWriteTargets(constName, query string) string {
	stripped := strings.ReplaceAll(query, "SET sealed_credential = ''", "SET <cleared>")
	stripped = strings.ReplaceAll(stripped, "SET sealed_credential = $3", "SET <sealed>")
	if constName == "generateBootstrapCredentialQuery" {
		// Only the INSERT target column list (before VALUES) is write-only;
		// any mention in VALUES/ON CONFLICT/RETURNING stays unstripped.
		if before, after, ok := strings.Cut(stripped, "VALUES"); ok {
			before = strings.Replace(before, "sealed_credential,", "<insert_col>,", 1)
			stripped = before + "VALUES" + after
		}
	}
	return stripped
}

// TestOnlySelectBootstrapCredentialReadsSealedCredential is the hermetic half
// of #12822: across every SQL constant parsed from
// identity_bootstrap_credential_sql.go, only selectBootstrapCredentialQuery
// (the operator retrieval path) may read sealed_credential. Write-only targets
// (SET sealed_credential = ” / $3 and the INSERT column list) require only
// UPDATE / INSERT privilege; any other mention anywhere in a statement (WHERE,
// SET RHS, CASE, SELECT, RETURNING, regardless of casing) fails this test. The
// live half (TestIdentityBootstrapEnvelopePresentLeastPrivilegeLive) proves
// the same contract against PostgreSQL 18 column privileges.
func TestOnlySelectBootstrapCredentialReadsSealedCredential(t *testing.T) {
	t.Parallel()

	constants := parseBootstrapCredentialSQLConstants(t)
	for _, required := range []string{
		"selectBootstrapCredentialQuery",
		"consumeBootstrapCredentialQuery",
		"reopenSetupQuery",
		"generateBootstrapCredentialQuery",
	} {
		if _, ok := constants[required]; !ok {
			t.Fatalf("expected constant %s in identity_bootstrap_credential_sql.go", required)
		}
	}

	// Positive control: the retrieval query really does read the ciphertext,
	// so a renamed column cannot turn every assertion below vacuous.
	if !strings.Contains(strings.ToLower(constants["selectBootstrapCredentialQuery"]), "sealed_credential") {
		t.Fatalf("selectBootstrapCredentialQuery must read sealed_credential:\n%s", constants["selectBootstrapCredentialQuery"])
	}

	for name, query := range constants {
		if name == "selectBootstrapCredentialQuery" {
			continue
		}
		if hasWildcardColumnRead(query) {
			t.Errorf("%s uses wildcard column projection (SELECT */RETURNING *), which would implicitly read sealed_credential:\n%s", name, query)
		}
		remaining := stripAllowedSealedCredentialWriteTargets(name, query)
		if strings.Contains(strings.ToLower(remaining), "sealed_credential") {
			t.Errorf("%s reads sealed_credential outside allowed write targets; only selectBootstrapCredentialQuery may read it:\n%s", name, query)
		}
	}

	if !strings.Contains(reopenSetupQuery, "NOT envelope_present") {
		t.Errorf("reopenSetupQuery must gate on NOT envelope_present:\n%s", reopenSetupQuery)
	}
	if !strings.Contains(consumeBootstrapCredentialQuery, "envelope_present = TRUE") {
		t.Errorf("consumeBootstrapCredentialQuery must gate on envelope_present = TRUE:\n%s", consumeBootstrapCredentialQuery)
	}
}

func TestHasWildcardColumnRead(t *testing.T) {
	t.Parallel()

	for _, query := range []string{
		`SELECT * FROM identity_bootstrap_credentials WHERE tenant_id = $1`,
		`select   * from identity_bootstrap_credentials`,
		`SELECT DISTINCT * FROM identity_bootstrap_credentials`,
		`SELECT b.* FROM identity_bootstrap_credentials b`,
		`UPDATE identity_bootstrap_credentials SET consumed_at = NOW() RETURNING *`,
		`UPDATE identity_bootstrap_credentials b SET consumed_at = NOW() RETURNING b.*`,
		`SELECT tenant_id, * FROM identity_bootstrap_credentials`,
		`SELECT tenant_id, b.* FROM identity_bootstrap_credentials b`,
		`UPDATE identity_bootstrap_credentials SET consumed_at = NOW() RETURNING consumed_at, *`,
		`UPDATE identity_bootstrap_credentials SET consumed_at = NOW() RETURNING b.consumed_at, b.*`,
		`SELECT tenant_id,* FROM identity_bootstrap_credentials`,
	} {
		if !hasWildcardColumnRead(query) {
			t.Errorf("hasWildcardColumnRead(%q) = false, want true", query)
		}
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM identity_bootstrap_credentials`,
		`SELECT tenant_id, COUNT(*) FROM identity_bootstrap_credentials`,
		`SELECT a * b, tenant_id FROM identity_bootstrap_credentials`,
		consumeBootstrapCredentialQuery,
		reopenSetupQuery,
	} {
		if hasWildcardColumnRead(query) {
			t.Errorf("hasWildcardColumnRead(%q) = true, want false", query)
		}
	}
}
