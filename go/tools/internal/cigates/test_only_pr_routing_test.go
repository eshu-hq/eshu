// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplan/manifest"
)

func loadAllCallableFragments(t *testing.T, root string) []manifest.PRWorkflowDefinition {
	t.Helper()
	dir := filepath.Join(root, "specs", "ci", "pr-workflows.d")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var defs []manifest.PRWorkflowDefinition
	for _, entry := range entries {
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".yml") && !strings.HasSuffix(entry.Name(), ".yaml")) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		parsed, err := manifest.ParsePRPlanFragment(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		defs = append(defs, parsed...)
	}
	return defs
}

func TestTestOnlyPRsSkipProductionOnlyWorkflowFragments(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	defs := loadAllCallableFragments(t, root)

	// PR #11464: single Postgres live test under go/internal/query/supply/chain/impact/.
	pr11464 := []string{"go/internal/query/supply/chain/impact/multi_support_parity_live_test.go"}
	planned11464, err := PlanPRWorkflows(defs, pr11464, false, "main", "full", nil)
	if err != nil {
		t.Fatalf("PlanPRWorkflows(PR #11464): %v", err)
	}
	for _, skipped := range []string{
		"build.yml",
		"golden-corpus-gate.yml",
	} {
		if _, ok := planned11464[skipped]; ok {
			t.Errorf("PR #11464 test-only path unexpectedly selected %s", skipped)
		}
	}

	// PR #11465: three *_test.go files under go/internal/storage/postgres/.
	pr11465 := []string{
		"go/internal/storage/postgres/supply/winners/keyed_export_test.go",
		"go/internal/storage/postgres/supply/winners/keyed_fanout_live_test.go",
		"go/internal/storage/postgres/supply/winners/narrow_write_proof_live_test.go",
	}
	planned11465, err := PlanPRWorkflows(defs, pr11465, false, "main", "full", nil)
	if err != nil {
		t.Fatalf("PlanPRWorkflows(PR #11465): %v", err)
	}
	for _, skipped := range []string{
		"build.yml",
		"golden-corpus-gate.yml",
	} {
		if _, ok := planned11465[skipped]; ok {
			t.Errorf("PR #11465 test-only paths unexpectedly selected %s", skipped)
		}
	}

	// Production Go edits must still select all production PR gates.
	prodCore := []string{"go/cmd/ingester/main.go", "go/internal/reducer/intent.go"}
	plannedProd, err := PlanPRWorkflows(defs, prodCore, false, "main", "full", nil)
	if err != nil {
		t.Fatalf("PlanPRWorkflows(prod core): %v", err)
	}
	for _, want := range []string{
		"build.yml",
		"contracts.yml",
	} {
		if _, ok := plannedProd[want]; !ok {
			t.Errorf("production Go edit failed to select %s", want)
		}
	}
	if !slices.Contains(plannedProd["contracts.yml"], "payload-gate") {
		t.Error("production Go edit failed to plan the payload-gate job in contracts.yml")
	}

	// Re-included test files for the payload-usage jobs (now in contracts.yml)
	// and test-running workflows (e2e-tests.yml, replay.yml) must stay selected.
	for _, tc := range []struct {
		name     string
		path     string
		workflow string
	}{
		{
			name:     "e2e conformance live test",
			path:     "go/internal/storage/cypher/nornic_conformance_test.go",
			workflow: "e2e-tests.yml",
		},
		{
			name:     "replay tier offlinetier test",
			path:     "go/tools/internal/replay/offlinetier/postgres_test.go",
			workflow: "replay.yml",
		},
		{
			name:     "payload usage package test",
			path:     "go/tools/internal/payloadusage/manifest_test.go",
			workflow: "contracts.yml",
		},
		{
			name:     "payload usage reducer drift test",
			path:     "go/tools/cmd/payload-usage-manifest/payload_usage_manifest_test.go",
			workflow: "contracts.yml",
		},
	} {
		got, err := PlanPRWorkflows(defs, []string{tc.path}, false, "main", "full", nil)
		if err != nil {
			t.Fatalf("PlanPRWorkflows(%s): %v", tc.name, err)
		}
		if _, ok := got[tc.workflow]; !ok {
			t.Errorf("%s (%s) must still select %s", tc.name, tc.path, tc.workflow)
		}
	}
}

func TestTestOnlyPRsSkipGoSecurityAndUnrelatedMCPFilters(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")

	secRaw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "security-scan.yml"))
	if err != nil {
		t.Fatal(err)
	}
	secSteps, err := dorny.DornyFilterStepsResolved(root, secRaw)
	if err != nil {
		t.Fatalf("resolve security-scan.yml filters: %v", err)
	}
	goSec, ok := dorny.DornyFilterStepWithKey(secSteps, "go_security")
	if !ok || goSec.Every {
		t.Fatal("security-scan.yml missing some-quantifier go_security filter")
	}
	secNonTest, ok := dorny.DornyFilterStepWithKey(secSteps, "non_test")
	if !ok || !secNonTest.Every {
		t.Fatal("security-scan.yml missing every-quantifier non_test filter")
	}
	gosecSelected := func(paths []string) bool {
		return dorny.DornySomeMatch(goSec.Filters["go_security"], paths) &&
			dorny.DornyEveryMatch(secNonTest.Filters["non_test"], paths)
	}
	if gosecSelected([]string{"go/internal/query/supply/chain/impact/multi_support_parity_live_test.go"}) {
		t.Error("security-scan go_gosec unexpectedly selected go/**/*_test.go-only PR")
	}
	if !dorny.DornySomeMatch(goSec.Filters["go_security"], []string{"go/internal/query/saml_verifier_go20266909_test.go"}) {
		t.Error("security-scan go_security must keep selecting govulncheck advisory regression _test.go")
	}
	if !gosecSelected([]string{"go/internal/query/supply/chain/impact/store.go"}) {
		t.Error("security-scan go_gosec failed to select production Go PR")
	}
	if !gosecSelected([]string{"go/internal/query/a_test.go", "go/internal/query/a.go"}) {
		t.Error("security-scan go_gosec failed to select mixed test+prod PR")
	}
	secText := string(secRaw)
	if !strings.Contains(secText, "go_gosec: ${{ steps.go_security.outputs.go_security == 'true' && steps.non_test.outputs.non_test == 'true' }}") {
		t.Error("security-scan.yml missing go_gosec combined output")
	}
	if !strings.Contains(secText, "needs.changes.outputs.go_gosec == 'true'") {
		t.Error("security-scan.yml gosec job must gate on go_gosec")
	}

	mcpRaw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "contracts.yml"))
	if err != nil {
		t.Fatal(err)
	}
	mcpSteps, err := dorny.DornyFilterStepsResolved(root, mcpRaw)
	if err != nil {
		t.Fatalf("resolve contracts.yml filters: %v", err)
	}
	goMCP, ok := dorny.DornyFilterStepWithKey(mcpSteps, "go_mcp")
	if !ok || goMCP.Every {
		t.Fatal("contracts.yml missing some-quantifier go_mcp filter")
	}
	mcpNonTest, ok := dorny.DornyFilterStepWithKey(mcpSteps, "non_test")
	if !ok || !mcpNonTest.Every {
		t.Fatal("contracts.yml missing every-quantifier non_test filter")
	}
	mcpTree, ok := dorny.DornyFilterStepWithKey(mcpSteps, "mcp_tree")
	if !ok || mcpTree.Every {
		t.Fatal("contracts.yml missing some-quantifier mcp_tree filter")
	}
	mcpSelected := func(paths []string) bool {
		return dorny.DornySomeMatch(goMCP.Filters["go_mcp"], paths) &&
			(dorny.DornyEveryMatch(mcpNonTest.Filters["non_test"], paths) ||
				dorny.DornySomeMatch(mcpTree.Filters["mcp_tree"], paths))
	}
	if mcpSelected([]string{"go/internal/query/supply/chain/impact/multi_support_parity_live_test.go"}) {
		t.Error("contracts go_mcp unexpectedly selected unrelated _test.go-only PR")
	}
	if !mcpSelected([]string{"go/internal/runtime/apicontract/toolcatalog/catalog_test.go"}) {
		t.Error("contracts go_mcp must still select go/internal/runtime/apicontract/toolcatalog/*_test.go")
	}
	if !mcpSelected([]string{"go/internal/runtime/apicontract/resultshape/shape_test.go"}) {
		t.Error("contracts go_mcp must still select go/internal/runtime/apicontract/resultshape/*_test.go")
	}
	if !mcpSelected([]string{"go/internal/query/store.go"}) {
		t.Error("contracts go_mcp must still select production Go PR")
	}
	mcpText := string(mcpRaw)
	if !strings.Contains(mcpText, "go_mcp: ${{ steps.go_mcp.outputs.go_mcp == 'true' && (steps.non_test.outputs.non_test == 'true' || steps.mcp_tree.outputs.mcp_tree == 'true') }}") {
		t.Error("contracts.yml missing go_mcp combined output expression")
	}
	if strings.Count(mcpText, "needs.changes.outputs.go_mcp == 'true'") < 2 {
		t.Error("contracts.yml Go MCP jobs must gate on needs.changes.outputs.go_mcp == 'true'")
	}

	// The payload-usage jobs ride the unfiltered contracts.yml caller, so
	// their test-only routing is the changes job's payload output: positive
	// payload paths AND (a non-test file OR the payload-usage tree itself).
	payloadFilter, ok := dorny.DornyFilterStepWithKey(mcpSteps, "payload")
	if !ok || payloadFilter.Every {
		t.Fatal("contracts.yml missing some-quantifier payload filter")
	}
	payloadTree, ok := dorny.DornyFilterStepWithKey(mcpSteps, "payload_tree")
	if !ok || payloadTree.Every {
		t.Fatal("contracts.yml missing some-quantifier payload_tree filter")
	}
	payloadSelected := func(paths []string) bool {
		return dorny.DornySomeMatch(payloadFilter.Filters["payload"], paths) &&
			(dorny.DornyEveryMatch(mcpNonTest.Filters["non_test"], paths) ||
				dorny.DornySomeMatch(payloadTree.Filters["payload_tree"], paths))
	}
	if payloadSelected([]string{"go/internal/storage/postgres/supply/winners/keyed_export_test.go"}) {
		t.Error("contracts payload output unexpectedly selected unrelated _test.go-only PR")
	}
	if !payloadSelected([]string{"go/tools/internal/payloadusage/manifest_test.go"}) {
		t.Error("contracts payload output must still select payloadusage package tests")
	}
	if !payloadSelected([]string{"go/tools/cmd/payload-usage-manifest/payload_usage_manifest_test.go"}) {
		t.Error("contracts payload output must still select payload-usage-manifest command tests")
	}
	if !payloadSelected([]string{"go/internal/reducer/intent.go"}) {
		t.Error("contracts payload output must still select production Go PR")
	}
	if !strings.Contains(mcpText, "payload: ${{ steps.filter.outputs.payload == 'true' && (steps.non_test.outputs.non_test == 'true' || steps.payload_tree.outputs.payload_tree == 'true') }}") {
		t.Error("contracts.yml missing payload combined output expression")
	}
	if strings.Count(mcpText, "needs.changes.outputs.payload == 'true'") < 2 {
		t.Error("contracts.yml payload jobs must gate on needs.changes.outputs.payload == 'true'")
	}
}

func TestTestWorkflowWiresScopedGoRaceHelpers(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"go_race_scope: ${{ steps.go_race_scope.outputs.scope }}",
		"go_race_shards: ${{ steps.go_race_scope.outputs.shards }}",
		"go_race_packages: ${{ steps.go_race_scope.outputs.packages }}",
		"run: bash scripts/tests/test-resolve-go-race-scope.sh",
		"run: bash scripts/ci/resolve-go-race-scope.sh >> \"$GITHUB_OUTPUT\"",
		"run: bash scripts/tests/test-run-go-race-shard-module.sh",
		"run: bash scripts/tests/test-verify-go-race-weights.sh",
		"name: go-race (${{ matrix.cell }})",
		`include: ${{ fromJSON(needs.changes.outputs.go_race_shards || '[{"cell":1,"module":"main","shard":1,"total":6},{"cell":2,"module":"main","shard":2,"total":6},{"cell":3,"module":"main","shard":3,"total":6},{"cell":4,"module":"main","shard":4,"total":6},{"cell":5,"module":"main","shard":5,"total":6},{"cell":6,"module":"main","shard":6,"total":6},{"cell":7,"module":"tools","shard":1,"total":2},{"cell":8,"module":"tools","shard":2,"total":2}]') }}`,
		"SHARD_INDEX: ${{ matrix.shard }}",
		"SHARD_TOTAL: ${{ matrix.total }}",
		"SHARD_MODULE: ${{ matrix.module }}",
		"run: bash ../scripts/ci/run-go-race-shard.sh",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("test.yml missing scoped go-race wiring %q", want)
		}
	}
	// Each module is its own LPT space with an explicit total. strategy.job-total
	// counts the cells of both modules (8), so deriving a shard total from it
	// would silently split the main module eight ways.
	if strings.Contains(text, "strategy.job-total") {
		t.Error("test.yml must not derive go-race SHARD_TOTAL from strategy.job-total; use matrix.total")
	}
}
