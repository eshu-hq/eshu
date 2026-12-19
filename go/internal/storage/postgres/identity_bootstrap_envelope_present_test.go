// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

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
