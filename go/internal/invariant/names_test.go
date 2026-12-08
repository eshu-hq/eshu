// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// declaredNameValues parses the typed Name constant declarations out of
// names.go with go/ast: every `Name ValueSpec` whose type is the Name
// identifier and whose value is a string literal. An AST parse (not a
// line-anchored regexp) keeps working when gofmt, comments, or alignment
// change the declaration layout.
func declaredNameValues(t *testing.T, path string) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	declared := map[string]bool{}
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
			typeName, ok := vs.Type.(*ast.Ident)
			if !ok || typeName.Name != "Name" {
				continue
			}
			if len(vs.Names) != len(vs.Values) && len(vs.Values) != 1 {
				t.Fatalf("%s: Name constant %q has %d names and %d values, want paired declarations", path, vs.Names[0].Name, len(vs.Names), len(vs.Values))
			}
			for _, value := range vs.Values {
				lit, ok := value.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("%s: Name constant %q value is not a string literal", path, vs.Names[0].Name)
				}
				unquoted, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("%s: Name constant %q value: %v", path, vs.Names[0].Name, err)
				}
				declared[unquoted] = true
			}
		}
	}
	return declared
}

// TestAllNamesMatchesDeclaredConstants proves AllNames is a complete
// registry: a new Name constant that is not registered (or a stale entry)
// fails here, so the docs parity below always sees the full closed set.
func TestAllNamesMatchesDeclaredConstants(t *testing.T) {
	t.Parallel()
	declared := declaredNameValues(t, "names.go")
	if len(declared) == 0 {
		t.Fatal("no Name constants found in names.go; the AST scan matched nothing")
	}
	registered := map[string]bool{}
	for _, n := range AllNames() {
		if n == "" {
			t.Error("AllNames contains an empty name")
		}
		if registered[n.String()] {
			t.Errorf("AllNames contains duplicate %q", n)
		}
		registered[n.String()] = true
	}
	for value := range declared {
		if !registered[value] {
			t.Errorf("Name constant %q is declared in names.go but missing from AllNames", value)
		}
	}
	for value := range registered {
		if !declared[value] {
			t.Errorf("AllNames entry %q has no Name constant in names.go", value)
		}
	}
}

// TestAllNamesDocumentedInTelemetryDocs proves every registered assertion
// name is documented where operators read the label values: this package's
// README call-site list, the public metrics reference, and the telemetry
// coverage doc. A new or misspelled name without docs fails here.
func TestAllNamesDocumentedInTelemetryDocs(t *testing.T) {
	t.Parallel()
	docs := []string{
		"README.md",
		"../../../docs/public/reference/telemetry/metrics.md",
		"../../../docs/internal/observability/telemetry-coverage-runtime-surfaces.md",
	}
	for _, path := range docs {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, n := range AllNames() {
			if !strings.Contains(string(data), n.String()) {
				t.Errorf("invariant name %q is not documented in %s", n, path)
			}
		}
	}
}
