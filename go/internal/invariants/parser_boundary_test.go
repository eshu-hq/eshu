// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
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
