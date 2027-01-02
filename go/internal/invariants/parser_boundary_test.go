// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func isHashicorpHCLImport(imp string) bool {
	return imp == "github.com/hashicorp/hcl/v2" ||
		strings.HasPrefix(imp, "github.com/hashicorp/hcl/v2/")
}

func isRelationshipsYAMLParserImport(imp string) bool {
	return imp == "gopkg.in/yaml.v3" ||
		imp == "gopkg.in/yaml.v2" ||
		imp == "go.yaml.in/yaml/v3" ||
		imp == "sigs.k8s.io/yaml"
}

func parserBoundaryProblems(root string) ([]string, error) {
	files, err := goFiles(root, "go", true)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, file := range files {
		for _, spec := range file.ast.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, err
			}
			if isHashicorpHCLImport(imp) {
				problems = append(problems, file.at(spec)+": "+imp+" is forbidden in eshu/go; HCL parsing belongs in eshu-parser")
			}
			if strings.HasPrefix(file.name, "go/internal/relationships/") && isRelationshipsYAMLParserImport(imp) {
				problems = append(problems, file.at(spec)+": "+imp+" is forbidden under go/internal/relationships/")
			}
		}
	}
	return problems, nil
}

// TestCoreForbidsHCLAndRelationshipsYAMLParsers keeps format parsers out of
// core after the structured-only relationships cutover: hashicorp/hcl/v2 may
// not be imported anywhere under eshu/go, and YAML parsers may not be imported
// under go/internal/relationships/.
func TestCoreForbidsHCLAndRelationshipsYAMLParsers(t *testing.T) {
	t.Parallel()

	problems, err := parserBoundaryProblems(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range problems {
		t.Error(problem)
	}
}

// TestParserBoundaryProblemsReportsPlantedImports is the seeded-violation
// proof for parserBoundaryProblems: a planted hashicorp/hcl/v2 import
// anywhere under go/, and planted YAML parser imports under
// go/internal/relationships/, must each appear in the reported problems.
// YAML parsers outside relationships stay allowed.
func TestParserBoundaryProblemsReportsPlantedImports(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeGo := func(rel, src string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeGo("go/internal/relationships/planted_yaml.go", `package relationships
import (
	_ "sigs.k8s.io/yaml"
	_ "gopkg.in/yaml.v3"
	_ "gopkg.in/yaml.v2"
	_ "go.yaml.in/yaml/v3"
)
`)
	writeGo("go/internal/collector/planted_hcl.go", `package collector
import (
	_ "github.com/hashicorp/hcl/v2"
	_ "github.com/hashicorp/hcl/v2/hclsyntax"
)
`)
	writeGo("go/internal/collector/allowed_yaml.go", `package collector
import _ "sigs.k8s.io/yaml"
`)
	writeGo("go/internal/relationships/clean.go", `package relationships
import _ "fmt"
`)

	problems, err := parserBoundaryProblems(root)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		"go/internal/relationships/planted_yaml.go",
		"sigs.k8s.io/yaml is forbidden",
		"gopkg.in/yaml.v3 is forbidden",
		"gopkg.in/yaml.v2 is forbidden",
		"go.yaml.in/yaml/v3 is forbidden",
		"go/internal/collector/planted_hcl.go",
		"github.com/hashicorp/hcl/v2 is forbidden",
		"github.com/hashicorp/hcl/v2/hclsyntax is forbidden",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("parserBoundaryProblems missed planted violation %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "go/internal/collector/allowed_yaml.go") {
		t.Errorf("YAML parser outside relationships was reported:\n%s", joined)
	}
	if strings.Contains(joined, "go/internal/relationships/clean.go") {
		t.Errorf("clean relationships file was reported:\n%s", joined)
	}
}

// TestParserBoundaryProblemsAcceptsCleanPlantedTree proves the guard stays
// silent when a temporary module tree has no forbidden parser imports.
func TestParserBoundaryProblemsAcceptsCleanPlantedTree(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "go", "internal", "relationships", "clean.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("package relationships\nimport _ \"fmt\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	problems, err := parserBoundaryProblems(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Fatalf("parserBoundaryProblems(clean tree) = %v, want none", problems)
	}
}
