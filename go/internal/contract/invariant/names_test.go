// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// declaredNameIdents parses the typed Name constant declarations out of
// every non-test .go file in dir with go/ast: every `Name ValueSpec`
// whose type is the Name identifier and whose value is a string literal.
// It returns identifier name to label value, so both the AllNames registry
// check and the call-site scanner match on declared identifier names, not
// just values. Scanning the whole package directory (not only names.go)
// keeps a constant declared in another file from escaping the closed set.
// An AST parse (not a line-anchored regexp) keeps working when gofmt,
// comments, or alignment change the declaration layout.
func declaredNameIdents(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	declared := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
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
				for i, name := range vs.Names {
					value := vs.Values[0]
					if len(vs.Values) != 1 {
						value = vs.Values[i]
					}
					lit, ok := value.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s: Name constant %q value is not a string literal", path, name.Name)
					}
					unquoted, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("%s: Name constant %q value: %v", path, name.Name, err)
					}
					if prev, dup := declared[name.Name]; dup {
						t.Fatalf("%s: Name constant %q is already declared (value %q)", path, name.Name, prev)
					}
					declared[name.Name] = unquoted
				}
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
	idents := declaredNameIdents(t, ".")
	if len(idents) == 0 {
		t.Fatal("no Name constants found in this package; the AST scan matched nothing")
	}
	declared := map[string]bool{}
	for ident, value := range idents {
		if value == "" {
			t.Errorf("Name constant %q declares an empty label", ident)
		}
		declared[value] = true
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
			t.Errorf("Name constant with value %q is declared in this package but missing from AllNames", value)
		}
	}
	for value := range registered {
		if !declared[value] {
			t.Errorf("AllNames entry %q has no Name constant in this package", value)
		}
	}
}

// TestDeclaredNameIdentsCoversPackageDir proves the declaration scan sees
// every non-test .go file in the package directory: a Name constant in a
// second file is registered, while a _test.go constant and non-Name
// declarations stay invisible.
func TestDeclaredNameIdentsCoversPackageDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"names.go":      "package invariant\n\nconst (\n\tNameAlpha Name = \"alpha\"\n)\n",
		"extra.go":      "package invariant\n\nconst NameBeta Name = \"beta\"\n",
		"ignored.go":    "package invariant\n\nconst NotAName string = \"nope\"\n\nconst untyped = \"nope\"\n",
		"probe_test.go": "package invariant\n\nconst NameProbeTest Name = \"invariant.test_probe\"\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := declaredNameIdents(t, dir)
	want := map[string]string{"NameAlpha": "alpha", "NameBeta": "beta"}
	if len(got) != len(want) {
		t.Fatalf("declaredNameIdents = %v, want %v", got, want)
	}
	for ident, value := range want {
		if got[ident] != value {
			t.Fatalf("declaredNameIdents = %v, want %v", got, want)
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
		"../../../../docs/public/reference/telemetry/metrics.md",
		"../../../../docs/internal/observability/telemetry-coverage-runtime-surfaces.md",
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
