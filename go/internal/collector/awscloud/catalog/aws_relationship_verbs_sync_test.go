// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestAWSRelationshipVerbsQueryCatalogInSync verifies that the query-side
// mirror (go/internal/query/cloud/catalog/aws_relationship_verbs_{a,b}.go)
// matches every Relationship* constant declared in this collector catalog
// byte-for-byte, without introducing a query -> collector import.
func TestAWSRelationshipVerbsQueryCatalogInSync(t *testing.T) {
	t.Parallel()

	want := collectCollectorRelationshipVerbs(t)
	rawA, err := os.ReadFile("../../../query/cloud/catalog/aws_relationship_verbs_a.go")
	if err != nil {
		t.Fatalf("read aws_relationship_verbs_a.go: %v", err)
	}
	rawB, err := os.ReadFile("../../../query/cloud/catalog/aws_relationship_verbs_b.go")
	if err != nil {
		t.Fatalf("read aws_relationship_verbs_b.go: %v", err)
	}

	gotA := parseStringSliceVar(t, "aws_relationship_verbs_a.go", rawA, "awsRelationshipVerbsA")
	gotB := parseStringSliceVar(t, "aws_relationship_verbs_b.go", rawB, "awsRelationshipVerbsB")
	got := slices.Concat(gotA, gotB)

	if !slices.IsSorted(got) {
		t.Fatal("query/cloud/catalog AWS relationship verbs must be sorted across _a.go and _b.go")
	}
	if !slices.Equal(got, want) {
		t.Fatalf("query/cloud/catalog AWS relationship verb mirror drifted from collector catalog (got %d, want %d)", len(got), len(want))
	}

	mid := (len(want) + 1) / 2
	wantA := renderAWSRelationshipVerbsFile("awsRelationshipVerbsA", want[:mid])
	wantB := renderAWSRelationshipVerbsFile("awsRelationshipVerbsB", want[mid:])
	if string(rawA) != wantA {
		t.Fatal("aws_relationship_verbs_a.go is not byte-exact with canonical sorted split")
	}
	if string(rawB) != wantB {
		t.Fatal("aws_relationship_verbs_b.go is not byte-exact with canonical sorted split")
	}
}

func collectCollectorRelationshipVerbs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read collector catalog dir: %v", err)
	}
	fset := token.NewFileSet()
	seen := make(map[string]struct{})
	var out []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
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
				for i, ident := range vs.Names {
					if !strings.HasPrefix(ident.Name, "Relationship") {
						continue
					}
					if i >= len(vs.Values) {
						t.Fatalf("constant %s has no explicit value", ident.Name)
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("constant %s must be a string literal", ident.Name)
					}
					val, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("unquote %s: %v", ident.Name, err)
					}
					verb := "AWS_" + val
					if _, dup := seen[verb]; !dup {
						seen[verb] = struct{}{}
						out = append(out, verb)
					}
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func parseStringSliceVar(t *testing.T, filename string, src []byte, varName string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", filename, err)
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name != varName {
					continue
				}
				cl, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					t.Fatalf("%s.%s must be a composite literal", filename, varName)
				}
				out := make([]string, 0, len(cl.Elts))
				for _, elt := range cl.Elts {
					lit, ok := elt.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s.%s contains non-string element", filename, varName)
					}
					val, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("unquote %s.%s: %v", filename, varName, err)
					}
					out = append(out, val)
				}
				return out
			}
		}
	}
	t.Fatalf("%s missing var %s", filename, varName)
	return nil
}

func renderAWSRelationshipVerbsFile(varName string, items []string) string {
	var b strings.Builder
	b.WriteString("// SPDX-License-Identifier: MIT\n")
	b.WriteString("// Copyright (c) 2025-2026 eshu-hq\n\n")
	b.WriteString("package catalog\n\n")
	b.WriteString("var ")
	b.WriteString(varName)
	b.WriteString(" = []string{\n")
	for _, item := range items {
		b.WriteString("\t\"")
		b.WriteString(item)
		b.WriteString("\",\n")
	}
	b.WriteString("}\n")
	return b.String()
}
