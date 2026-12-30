// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

// TestDriftCheckWiresSplitSubpackages proves DriftCheck still invokes the
// split trivy, prewarm, and dorny leaf-filter freshness checks and surfaces
// violations from each one.
func TestDriftCheckWiresSplitSubpackages(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(".pre-commit-config.yaml", "repos: []\n")
	// Seed a trivy skip-dirs parity violation (specs present, helper/script/workflow absent).
	writeFile("specs/baselines/trivy-skip-dirs.txt", "tests/fixtures\n")
	// Seed a setup-go prewarm ordering violation (caches go/go.sum, runs go test with no prewarm).
	writeFile(".github/workflows/fixture.yml", `name: fixture
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/setup-go@v5
        with:
          go-version-file: go/go.mod
          cache-dependency-path: go/go.sum
      - run: cd go && go test ./...
`)
	// Seed a dorny leaf-filter freshness violation (generated filter present without matching specs).
	writeFile(".github/leaf-lockstep-filter.yml", "stale: true\n")

	errs := cigates.DriftCheck(root, &cigates.Registry{})
	var joined []string
	for _, err := range errs {
		if err != nil {
			joined = append(joined, err.Error())
		}
	}
	all := strings.Join(joined, "\n")

	for name, needle := range map[string]string{
		"trivy.CheckSkipDirsParity":           "trivy",
		"prewarm.CheckSetupGoPrewarmOrdering": "actions/setup-go step",
		"dorny.CheckLeafFilterFreshness":      "specs/baselines/ci-docs-set-patterns.txt",
	} {
		if !strings.Contains(all, needle) {
			t.Errorf("DriftCheck() missing %s finding (substring %q); got:\n%s", name, needle, all)
		}
	}
}
