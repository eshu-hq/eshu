// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const eshuInternalImportPrefix = "github.com/eshu-hq/eshu/go/internal/"

// contractAllowedInternalPrefixes lists the only go/internal/* packages that
// Layer 0 packages under go/internal/contract/** may import in production code.
var contractAllowedInternalPrefixes = []string{
	"github.com/eshu-hq/eshu/go/internal/contract",
	"github.com/eshu-hq/eshu/go/internal/scope",
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype",
	// go/internal/facts is the Layer 0 durable fact model (see go/internal/README.md);
	// contract/aws/ssmhost decodes those envelopes, so it may import it.
	"github.com/eshu-hq/eshu/go/internal/facts",
}

func isAllowedContractImport(imp string) bool {
	if !strings.HasPrefix(imp, eshuInternalImportPrefix) {
		return true
	}
	for _, prefix := range contractAllowedInternalPrefixes {
		if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
			return true
		}
	}
	return false
}

func contractLayeringProblems(root string) ([]string, error) {
	files, err := goFiles(root, "go/internal/contract", true)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, file := range files {
		if file.isTest() {
			continue
		}
		for _, spec := range file.ast.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", file.name, err)
			}
			if !isAllowedContractImport(imp) {
				problems = append(problems, fmt.Sprintf("%s imports non-Layer-0 internal package %s", file.at(spec), imp))
			}
		}
	}
	slices.Sort(problems)
	return problems, nil
}

// TestContractPackagesStayDependencyNeutral enforces that Layer 0 packages
// under go/internal/contract/** remain dependency-neutral leaves with zero
// imports into storage, reducer, projector, collector, coordinator, or runtime.
func TestContractPackagesStayDependencyNeutral(t *testing.T) {
	t.Parallel()
	problems, err := contractLayeringProblems(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range problems {
		t.Error(problem)
	}
}
