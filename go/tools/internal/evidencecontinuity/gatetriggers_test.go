// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidencecontinuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gateTriggerContract returns a contract whose only go-test proof refs name
// ./internal/query, the package the fixtures below cover or uncover.
func gateTriggerContract() Contract {
	return Contract{
		Version: "v1",
		Rows: []Row{{
			ID:         "trigger-coverage-row",
			Domain:     "code_to_cloud",
			Capability: "platform_impact.deployment_chain",
			SourceFact: ProofRef{Ref: "go test ./internal/query -run '^(TestSomething)$' -count=1"},
		}},
	}
}

// writeGateTriggerFixture lays out a minimal repo root: a ci-gates registry
// whose evidence-continuity gate carries registryTriggers, and a
// static-contract-gates workflow whose evidence filter carries filterPaths.
func writeGateTriggerFixture(t *testing.T, registryTriggers, filterPaths []string) string {
	t.Helper()

	root := t.TempDir()
	var registry strings.Builder
	registry.WriteString("version: v1\ngates:\n  - id: evidence-continuity\n    name: Verify Evidence Continuity\n    category: exactness\n    tier: pre-pr\n    blocking: true\n    triggers:\n")
	for _, trigger := range registryTriggers {
		registry.WriteString("      - \"" + trigger + "\"\n")
	}
	registry.WriteString("    local:\n      command: \"bash scripts/verify-evidence-continuity.sh\"\n      test_command: \"bash scripts/tests/test-verify-evidence-continuity.sh\"\n    ci:\n      workflow: static-contract-gates.yml\n      job: \"Verify evidence continuity gate\"\n    requirements:\n      - go\n    ci_only_reason: \"\"\n")
	mustWriteFile(t, filepath.Join(root, "specs", "ci-gates.v1.yaml"), registry.String())

	var workflow strings.Builder
	workflow.WriteString("jobs:\n  changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          filters: |\n            evidence:\n")
	for _, filterPath := range filterPaths {
		workflow.WriteString("              - '" + filterPath + "'\n")
	}
	mustWriteFile(t, filepath.Join(root, ".github", "workflows", "static-contract-gates.yml"), workflow.String())
	return root
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// validatorInputTriggerGlobs are trigger globs that span every entry in
// validatorInputs. They live beside the anchors so adding a validator input
// updates both, and the "fully covered" fixtures below build from them rather
// than each repeating a literal list -- otherwise a new anchor turns every
// clean fixture red and the tempting fix is to trim the anchor list.
var validatorInputTriggerGlobs = []string{
	contractSpecPath,
	capabilityMatrixPath,
	capabilityFragmentDir + "/**",
	"go/internal/conformance/catalog/**",
	gateRegistryPath,
	gateWorkflowPath,
}

// validatorCodeDepTriggerGlobs returns a directory-wide trigger glob for every
// package the validator is built from. It is derived rather than written out so
// a new code dependency cannot leave the clean fixtures describing a repo that
// still has a blind spot.
func validatorCodeDepTriggerGlobs() []string {
	globs := make([]string, 0, len(validatorCodeDeps))
	for _, dep := range validatorCodeDeps {
		globs = append(globs, dep+"/**")
	}
	return globs
}

// anchorTriggerGlobs are the globs a repository needs to cover both anchor
// categories: the validator's data inputs and its code dependencies.
func anchorTriggerGlobs() []string {
	return append(append([]string{}, validatorInputTriggerGlobs...), validatorCodeDepTriggerGlobs()...)
}

// fullyCoveredTriggers returns pkgGlobs plus a glob for every anchor, i.e. the
// trigger set of a repository with no blind spot at all.
func fullyCoveredTriggers(pkgGlobs ...string) []string {
	return append(append([]string{}, pkgGlobs...), anchorTriggerGlobs()...)
}

// TestValidatorInputGlobsCoverEveryAnchor closes the loop between the two
// lists. Without it, adding an anchor and forgetting its glob would make every
// clean fixture fail, and adding a glob for an anchor that does not exist would
// go unnoticed -- either way the fixtures would stop describing a covered repo.
func TestValidatorInputGlobsCoverEveryAnchor(t *testing.T) {
	if len(validatorInputs) == 0 {
		t.Fatal("validatorInputs is empty; the anchor check would evaluate nothing")
	}
	for _, input := range validatorInputs {
		if !oneGlobMatchesAll(validatorInputTriggerGlobs, input.probes) {
			t.Errorf("no glob in validatorInputTriggerGlobs selects %q (probes %v); a clean fixture would report it as a gap", input.display, input.probes)
		}
	}
}

func TestValidatorGateTriggerCoverage_CoveredPackageClean(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		fullyCoveredTriggers("go/internal/query/**"),
		fullyCoveredTriggers("go/internal/query/**"),
	)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got:\n%s", FormatFindings(findings))
	}
}

func TestValidatorGateTriggerCoverage_UncoveredRegistryTriggerReported(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/collector/**"},
		[]string{"go/internal/query/**"},
	)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	mustContainFinding(t, findings, FindingGateTriggerGap, "go/internal/query")
}

// The spec file itself must stay in both trigger sets: it is the anchor that
// guarantees this check runs on the edit that could create a blind spot. The
// needle is the "itself" tail so this cannot pass on a package-gap finding
// that merely mentions the registry path in its label.
func TestValidatorGateTriggerCoverage_MissingSpecAnchorReported(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/query/**"},
		[]string{"go/internal/query/**", "specs/evidence-continuity.v1.yaml"},
	)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	mustContainFinding(t, findings, FindingGateTriggerGap, "selects specs/evidence-continuity.v1.yaml")
}

// TestValidatorGateTriggerCoverage_MissingCapabilityMatrixAnchorReported pins
// the anchors that were missing. ValidateRepository reads the capability matrix
// and its fragments as well as the contract spec, but only the contract was
// anchored, so a trigger set that dropped `specs/capability-matrix/**` passed
// this check green. A capability-id rename would then surface as
// `unknown_capability` on an unrelated pull request instead of here -- the
// blind-spot class this gate exists to close, re-opened one input over.
//
// The fixture covers every other input deliberately, so the capability-matrix
// anchors are the only thing that can produce a finding: a test that left the
// others uncovered would pass on their findings alone and prove nothing about
// these two.
func TestValidatorGateTriggerCoverage_MissingCapabilityMatrixAnchorReported(t *testing.T) {
	covered := coveredExcept("go/internal/query/**", capabilityMatrixPath, capabilityFragmentDir+"/**")
	root := writeGateTriggerFixture(t, covered, covered)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	mustContainFinding(t, findings, FindingGateTriggerGap, "selects "+capabilityMatrixPath)
	mustContainFinding(t, findings, FindingGateTriggerGap, "selects "+capabilityFragmentDir+"/")

	for _, f := range findings {
		if !strings.Contains(f.Message, capabilityFragmentDir) {
			t.Fatalf("every other input is covered by the fixture yet something else was reported: %s", f.Message)
		}
	}
}

// TestValidatorGateTriggerCoverage_AllValidatorInputsAnchored is the totality
// half: every entry in validatorInputs must actually be checked. Asserting two
// named findings would still pass if a third anchor were added to the list and
// never consulted, which is how an anchor list quietly becomes decorative.
func TestValidatorGateTriggerCoverage_AllValidatorInputsAnchored(t *testing.T) {
	root := writeGateTriggerFixture(t, []string{"go/internal/query/**"}, []string{"go/internal/query/**"})

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	if len(validatorInputs) == 0 {
		t.Fatal("validatorInputs is empty; the anchor check would evaluate nothing")
	}
	for _, input := range validatorInputs {
		mustContainFinding(t, findings, FindingGateTriggerGap, "selects "+input.display)
	}
}

// TestValidatorGateTriggerCoverage_SurfaceInventoryAnchorSurvivesPackageNarrowing
// pins the third input family: ValidateRepository reads the generated surface
// inventory under go/internal/conformance/catalog/data/ through LoadSurfaceIndex
// -> loadSurfaces, alongside the contract spec and the capability matrix.
//
// Today the repo covers that file transitively, because the proof refs name
// ./internal/conformance/catalog and the package check demands a trigger spanning
// go/internal/conformance/catalog. But the package check only probes _test.go
// files directly in the package root (packageTestProbes), so a `dir/*_test.go`
// glob satisfies it -- TestValidatorGateTriggerCoverage_TestFileGlobAccepted
// pins that as intended coverage. Narrowing the trigger that way therefore
// keeps the package check green while silently dropping the data/ subdirectory,
// and a regeneration that removes a route or tool would surface as
// unknown_api_route/unknown_mcp_tool on an unrelated pull request -- the exact
// blind-spot class this gate exists to close, re-opened on the one input that
// was not anchored.
//
// The fixture is that narrowing, with every other anchor deliberately covered,
// so the only thing that can produce a finding is the surface inventory.
func TestValidatorGateTriggerCoverage_SurfaceInventoryAnchorSurvivesPackageNarrowing(t *testing.T) {
	contract := Contract{
		Version: "v1",
		Rows: []Row{{
			ID:         "surface-inventory-row",
			Domain:     "code_to_cloud",
			Capability: "platform_impact.deployment_chain",
			SourceFact: ProofRef{Ref: "go test ./internal/conformance/catalog -run '^(TestSomething)$' -count=1"},
		}},
	}
	// The narrowed glob spans the package's root _test.go files but nothing
	// under data/, so the package check passes and only the anchor can fail.
	narrowed := coveredExcept("go/internal/conformance/catalog/*_test.go", "go/internal/conformance/catalog/**")
	root := writeGateTriggerFixture(t, narrowed, narrowed)

	findings, err := validateGateTriggerCoverage(root, contract)
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	mustContainFinding(t, findings, FindingGateTriggerGap, "selects "+surfaceInventoryPath)

	// The narrowing must not be reported as a package gap: if it were, this
	// test would pass for the wrong reason and prove nothing about the anchor.
	for _, f := range findings {
		if strings.Contains(f.Message, "proof refs run tests in") {
			t.Fatalf("package check reported a gap the narrowed glob actually covers, so the anchor is not what this test proves: %s", f.Message)
		}
		if !strings.Contains(f.Message, surfaceInventoryPath) {
			t.Fatalf("every other input is covered by the fixture yet something else was reported: %s", f.Message)
		}
	}
}

func TestValidatorGateTriggerCoverage_UncoveredWorkflowFilterReported(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/query/**"},
		[]string{"go/internal/collector/**"},
	)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	mustContainFinding(t, findings, FindingGateTriggerGap, "static-contract-gates.yml")
}

// A filename-narrowed glob must not count as package coverage: it can match
// one probe name while excluding every other _test.go file in the package,
// which is exactly the shape that would let a test rename slip past the gate.
func TestValidatorGateTriggerCoverage_FilenameNarrowedGlobRejected(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/query/a*_test.go"},
		[]string{"go/internal/query/**"},
	)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	mustContainFinding(t, findings, FindingGateTriggerGap, "go/internal/query")
}

// A `dir/*_test.go` glob spans every test file directly in the package dir,
// which is the exact file set this validator reads, so it counts as coverage.
func TestValidatorGateTriggerCoverage_TestFileGlobAccepted(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		fullyCoveredTriggers("go/internal/query/*_test.go"),
		fullyCoveredTriggers("go/internal/query/**"),
	)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got:\n%s", FormatFindings(findings))
	}
}

func TestValidatorGateTriggerCoverage_MissingGateEntryFailsLoudly(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/query/**"},
		[]string{"go/internal/query/**"},
	)
	registry := "version: v1\ngates:\n  - id: some-other-gate\n    name: Some Other Gate\n    category: exactness\n    tier: pre-pr\n    blocking: true\n    triggers:\n      - \"go/internal/query/**\"\n    local:\n      command: \"bash scripts/x.sh\"\n      test_command: \"bash scripts/test-x.sh\"\n    ci:\n      workflow: static-contract-gates.yml\n      job: \"Some other gate\"\n    requirements:\n      - go\n    ci_only_reason: \"\"\n"
	mustWriteFile(t, filepath.Join(root, "specs", "ci-gates.v1.yaml"), registry)

	if _, err := validateGateTriggerCoverage(root, gateTriggerContract()); err == nil {
		t.Fatal("expected an error for a registry without the evidence-continuity gate")
	}
}

func TestValidatorGateTriggerCoverage_MissingEvidenceFilterFailsLoudly(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/query/**"},
		[]string{"go/internal/query/**"},
	)
	workflow := "jobs:\n  changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          filters: |\n            other:\n              - 'go/internal/query/**'\n"
	mustWriteFile(t, filepath.Join(root, ".github", "workflows", "static-contract-gates.yml"), workflow)

	if _, err := validateGateTriggerCoverage(root, gateTriggerContract()); err == nil {
		t.Fatal("expected an error for a workflow without an evidence filter")
	}
}

// A workflow that sets `predicate-quantifier: 'every'` on the dorny step
// changes the filter semantics from "ANY pattern selects the file" to "ALL
// patterns must match". oneGlobMatchesAll proves coverage under the ANY
// reading only, so the check must refuse to evaluate under `every` rather
// than report coverage it did not prove. Three sibling workflows already set
// `every`, so this is one copy-paste away from static-contract-gates.yml.
func TestValidatorGateTriggerCoverage_EveryQuantifierFailsLoudly(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/query/**", "specs/evidence-continuity.v1.yaml"},
		[]string{"go/internal/query/**", "specs/evidence-continuity.v1.yaml"},
	)
	workflow := "jobs:\n  changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          predicate-quantifier: 'every'\n          filters: |\n            evidence:\n              - 'go/internal/query/**'\n              - 'specs/evidence-continuity.v1.yaml'\n"
	mustWriteFile(t, filepath.Join(root, ".github", "workflows", "static-contract-gates.yml"), workflow)

	if _, err := validateGateTriggerCoverage(root, gateTriggerContract()); err == nil {
		t.Fatal("expected an error for a workflow whose dorny step sets predicate-quantifier: every")
	}
}

// Gate-scope findings describe the gate's trigger wiring, not a matrix row,
// so RowID must stay empty: every other finding uses RowID as a contract row
// id, and a consumer mapping RowID back to a row would otherwise get the gate
// id in a slot that promises a row id.
func TestValidatorGateTriggerCoverage_GateScopeFindingsLeaveRowIDEmpty(t *testing.T) {
	root := writeGateTriggerFixture(
		t,
		[]string{"go/internal/collector/**"},
		[]string{"go/internal/collector/**"},
	)

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	if len(findings) == 0 {
		t.Fatal("expected gate_trigger_gap findings for an uncovered package")
	}
	for _, finding := range findings {
		if finding.RowID != "" {
			t.Fatalf("gate-scope finding carries RowID %q; want empty (the message names the gap, RowID is reserved for matrix row ids)", finding.RowID)
		}
	}
}

// scriptOnlyContract has proof refs but no `go test` ref, so it names no
// package for the package half of the check to examine.
func scriptOnlyContract() Contract {
	return Contract{
		Version: "v1",
		Rows: []Row{{
			ID:         "script-proof-row",
			Domain:     "code_to_cloud",
			Capability: "platform_impact.deployment_chain",
			SourceFact: ProofRef{Ref: "bash scripts/run-remote-e2e-check.sh"},
		}},
	}
}

// A contract with no go-test refs names no package, so the package half has
// nothing to report -- but the inputs are still read and must still be covered.
func TestValidatorGateTriggerCoverage_NoGoTestRefsNoPackageFindings(t *testing.T) {
	root := writeGateTriggerFixture(t, fullyCoveredTriggers(), fullyCoveredTriggers())

	findings, err := validateGateTriggerCoverage(root, scriptOnlyContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got:\n%s", FormatFindings(findings))
	}
}

// TestValidatorGateTriggerCoverage_AnchorsCheckedWithoutGoTestRefs stops the
// anchor half from riding on the package half.
//
// ValidateRepository reads the capability matrix and the surface inventory on
// every run, whether or not the contract carries a `go test` ref -- Validate
// consumes both to report unknown_capability/unknown_api_route. An earlier
// version returned early when the contract named no package, which silently
// took the anchor check with it: strip the go-test refs from the spec and an
// uncovered capability-matrix trigger would pass green again. That is the same
// incidental-coverage shape the surface-inventory anchor exists to remove, so
// the anchors must not depend on the package half having work to do.
func TestValidatorGateTriggerCoverage_AnchorsCheckedWithoutGoTestRefs(t *testing.T) {
	// Nothing is covered, and the contract names no package, so every finding
	// this produces has to come from the anchor half.
	root := writeGateTriggerFixture(t, []string{"docs/**"}, []string{"docs/**"})

	findings, err := validateGateTriggerCoverage(root, scriptOnlyContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	if len(validatorInputs) == 0 {
		t.Fatal("validatorInputs is empty; the anchor check would evaluate nothing")
	}
	for _, input := range validatorInputs {
		mustContainFinding(t, findings, FindingGateTriggerGap, "selects "+input.display)
	}
	for _, f := range findings {
		if strings.Contains(f.Message, "proof refs run tests in") {
			t.Fatalf("contract names no go-test package yet a package finding appeared: %s", f.Message)
		}
	}
}

func TestValidatorGateTriggerCoverage_PushPathsWorkflowCoveredAndUncovered(t *testing.T) {
	root := writeGateTriggerFixture(t, fullyCoveredTriggers("go/internal/query/**"), nil)
	var wf strings.Builder
	wf.WriteString("on:\n  push:\n    branches: [main]\n    paths:\n")
	for _, p := range fullyCoveredTriggers("go/internal/query/**") {
		wf.WriteString("      - '" + p + "'\n")
	}
	wf.WriteString("jobs:\n  gate:\n    steps:\n      - run: scripts/verify-evidence-continuity.sh\n")
	mustWriteFile(t, filepath.Join(root, ".github", "workflows", "static-contract-gates.yml"), wf.String())

	findings, err := validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected no findings for covered on.push.paths workflow, got:\n%s", FormatFindings(findings))
	}

	mustWriteFile(t, filepath.Join(root, ".github", "workflows", "static-contract-gates.yml"),
		"on:\n  push:\n    branches: [main]\n    paths:\n      - 'docs/**'\njobs:\n  gate:\n    steps:\n      - run: echo ok\n")
	findings, err = validateGateTriggerCoverage(root, gateTriggerContract())
	if err != nil {
		t.Fatalf("validateGateTriggerCoverage() error = %v", err)
	}
	mustContainFinding(t, findings, FindingGateTriggerGap, "go/internal/query")

	mustWriteFile(t, filepath.Join(root, ".github", "workflows", "static-contract-gates.yml"),
		"on:\n  workflow_dispatch:\njobs:\n  gate:\n    steps:\n      - run: echo ok\n")
	if _, err := validateGateTriggerCoverage(root, gateTriggerContract()); err == nil {
		t.Fatal("expected error when workflow has neither dorny filters nor on.push.paths")
	}
}
