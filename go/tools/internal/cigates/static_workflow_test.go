// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/glob"
)

func TestRepositoryStaticContractWorkflowRunsSerialProductContracts(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repositoryRoot(t), ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read static contract workflow: %v", err)
	}
	root, err := workflowRoot(raw)
	if err != nil {
		t.Fatalf("parse static contract workflow: %v", err)
	}
	jobs, err := mappingValue(root, "jobs")
	if err != nil {
		t.Fatal(err)
	}
	gate, err := mappingValue(jobs, "gate")
	if err != nil {
		t.Fatal(err)
	}
	name, err := mappingValue(gate, "name")
	if err != nil || name.Value != "Product Contract Gates" {
		t.Fatalf("gate job name = %v (err=%v), want Product Contract Gates", name, err)
	}
	timeout, err := mappingValue(gate, "timeout-minutes")
	if err != nil || strings.TrimSpace(timeout.Value) != "25" {
		t.Fatalf("gate job timeout-minutes = %v (err=%v), want 25", timeout, err)
	}
	content := string(raw)
	for _, verifier := range []string{
		"scripts/verify/edge-source-tool-coverage.sh",
		"scripts/verify/evidence-continuity.sh",
		"scripts/generate/contracttest.sh",
		"scripts/generate/fact-kind-registry.sh",
		"cd go/tools && go run ./internal/devcmd/ci-gates parser-relationship-kit --repo-root ../..",
		"cd go/tools && go run ./internal/devcmd/ci-gates telemetry-coverage --repo-root ../..",
		"scripts/generate/operator-dashboard.sh",
		"scripts/verify/env-registry-doc.sh",
		"scripts/verify/cassette-author.sh",
	} {
		if !strings.Contains(content, verifier) {
			t.Errorf("static-contract-gates.yml missing product contract verifier %q", verifier)
		}
	}
	onNode, err := mappingValue(root, "on")
	if err != nil {
		t.Fatalf("parse on: %v", err)
	}
	pushNode, err := mappingValue(onNode, "push")
	if err != nil {
		t.Fatalf("parse on.push: %v", err)
	}
	// ci.yml runs on unfiltered pushes to main (no on.push.paths narrowing),
	// so every product-contract input is covered on push. If paths is ever
	// added back, verify it still covers all sample paths.
	if pathsNode, pathsErr := mappingValue(pushNode, "paths"); pathsErr == nil {
		var pushPaths []string
		for _, item := range pathsNode.Content {
			pushPaths = append(pushPaths, item.Value)
		}
		for _, sample := range []string{
			"go/internal/query/handler.go",
			"go/cmd/eshu/main.go",
			"specs/evidence-continuity.v1.yaml",
			"scripts/verify-openapi.sh",
			"scripts/lib/common/operator-dashboard-metrics.sh",
			"templates/collector/go.mod",
			"examples/demo/main.go",
			"testdata/cassettes/demo.json",
			"docs/public/contributing-language-support.md",
			"docs/dashboards/eshu-operator-overview.json",
			"docs/public/reference/env-registry.md",
			"README.md",
			".github/workflows/ci.yml",
		} {
			matched := false
			for _, pattern := range pushPaths {
				if glob.Match(pattern, sample) {
					matched = true
					break
				}
			}
			if !matched {
				t.Errorf("ci.yml on.push.paths does not match %q", sample)
			}
		}
	}
}
