// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/tools/internal/goldengate"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
	"github.com/eshu-hq/eshu/go/tools/internal/replaycoverage"
)

// TestMaterializedEdgeWaiverRequiresProofGate proves the granularity contract
// at load time: the waiver key is (surface, proof_gate), so a waiver written at
// the old per-family granularity — a surface with no proof_gate — must fail to
// load, not silently soften both the baseline and fault rows of that family.
func TestMaterializedEdgeWaiverRequiresProofGate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	content := `version: "1"
waivers:
  - surface: "materialized_edges:code_calls"
    issue: "#5543"
    waived: "2026-07-20"
    reason: "per-family granularity, no proof_gate"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp manifest: %v", err)
	}
	if _, err := LoadMaterializedEdgeWaivers(path); err == nil {
		t.Fatal("a waiver with no proof_gate (per-family granularity) must fail to load: the waiver key is (surface, proof_gate)")
	}
}

// TestMaterializedEdgeWaiverRejectsUnknownProofGate proves a waiver may only
// name one of the two proof gates a required scenario-type pair maps to; an
// arbitrary gate string must fail loudly rather than waive a row no gate proves.
func TestMaterializedEdgeWaiverRejectsUnknownProofGate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	content := `version: "1"
waivers:
  - surface: "materialized_edges:code_calls"
    proof_gate: "not-a-real-gate"
    issue: "#5543"
    waived: "2026-07-20"
    reason: "bogus gate"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp manifest: %v", err)
	}
	if _, err := LoadMaterializedEdgeWaivers(path); err == nil {
		t.Fatal("a waiver naming an unknown proof_gate must fail to load")
	}
}

// TestMaterializedEdgeWaiverRejectsDuplicateKeyNotSurface proves uniqueness is
// enforced at (surface, proof_gate) granularity: the SAME surface may carry a
// baseline waiver AND a fault waiver (distinct keys), but two waivers with the
// same (surface, proof_gate) are a duplicate and must fail.
func TestMaterializedEdgeWaiverRejectsDuplicateKeyNotSurface(t *testing.T) {
	t.Parallel()

	// Same surface, two DIFFERENT proof gates: allowed.
	okPath := filepath.Join(t.TempDir(), "ok.yaml")
	okContent := `version: "1"
waivers:
  - surface: "materialized_edges:code_calls"
    proof_gate: "ifa-determinism"
    issue: "#5543"
    waived: "2026-07-20"
    reason: "baseline waiver"
  - surface: "materialized_edges:code_calls"
    proof_gate: "ifa-fault-injection"
    issue: "#5543"
    waived: "2026-07-20"
    reason: "fault waiver"
`
	if err := os.WriteFile(okPath, []byte(okContent), 0o600); err != nil {
		t.Fatalf("write ok manifest: %v", err)
	}
	if _, err := LoadMaterializedEdgeWaivers(okPath); err != nil {
		t.Fatalf("same surface with two distinct proof gates must load: %v", err)
	}

	// Same surface, same proof gate twice: duplicate key.
	dupPath := filepath.Join(t.TempDir(), "dup.yaml")
	dupContent := `version: "1"
waivers:
  - surface: "materialized_edges:code_calls"
    proof_gate: "ifa-determinism"
    issue: "#5543"
    waived: "2026-07-20"
    reason: "first"
  - surface: "materialized_edges:code_calls"
    proof_gate: "ifa-determinism"
    issue: "#5543"
    waived: "2026-07-20"
    reason: "duplicate"
`
	if err := os.WriteFile(dupPath, []byte(dupContent), 0o600); err != nil {
		t.Fatalf("write dup manifest: %v", err)
	}
	if _, err := LoadMaterializedEdgeWaivers(dupPath); err == nil {
		t.Fatal("two waivers with the same (surface, proof_gate) must fail as a duplicate")
	}
}

// TestMaterializedEdgeFaultWaiverDoesNotGreenBaseline is the core granularity
// falsegreen: a family with NO coverage that carries only a fault-injection
// waiver must still fail the blocking gate on its unwaived baseline row. A
// per-family waiver would have greened both; a per-(surface, proof_gate) waiver
// greens only the fault row.
func TestMaterializedEdgeFaultWaiverDoesNotGreenBaseline(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootDir(t)

	_, gate, _ := RunMaterializedEdgeCoverage(MaterializedEdgeCoverageInputs{
		Families: reducer.MaterializedEdgeFamilies(),
		Manifest: replaycoverage.Manifest{},
		Waivers: []MaterializedEdgeWaiver{{
			Surface: MaterializedEdgeSurfacePrefix + "code_calls", ProofGate: materializedEdgeProofGateFault,
			Issue: "#5543", Waived: "2026-07-20", Reason: "fault only",
		}},
		Catalog:  ifa.CatalogByName(),
		RepoRoot: repoRoot,
		Blocking: true,
	})

	if !gate.Failed() {
		t.Fatal("a fault-only waiver must leave the baseline row an unwaived required failure")
	}
	baseline := findFinding(t, gate, MaterializedEdgeSurfacePrefix+"code_calls")
	if baseline.OK {
		t.Fatal("fault-only waiver greened the code_calls baseline row: waiver granularity is not per-(surface, proof_gate)")
	}
	if !baseline.Required {
		t.Error("the unwaived code_calls baseline row must be a required (blocking) failure")
	}
	fault := findFinding(t, gate, MaterializedEdgeSurfacePrefix+"code_calls|fault")
	if !fault.OK {
		t.Errorf("the fault row carries a matching waiver and must be softened to advisory OK, got %+v", fault)
	}
}

// TestMaterializedEdgeBaselineWaiverDoesNotGreenFault is the inverse: a
// baseline-only waiver must leave the fault row unwaived.
func TestMaterializedEdgeBaselineWaiverDoesNotGreenFault(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootDir(t)

	_, gate, _ := RunMaterializedEdgeCoverage(MaterializedEdgeCoverageInputs{
		Families: reducer.MaterializedEdgeFamilies(),
		Manifest: replaycoverage.Manifest{},
		Waivers: []MaterializedEdgeWaiver{{
			Surface: MaterializedEdgeSurfacePrefix + "code_calls", ProofGate: materializedEdgeProofGateBaseline,
			Issue: "#5543", Waived: "2026-07-20", Reason: "baseline only",
		}},
		Catalog:  ifa.CatalogByName(),
		RepoRoot: repoRoot,
		Blocking: true,
	})

	baseline := findFinding(t, gate, MaterializedEdgeSurfacePrefix+"code_calls")
	if !baseline.OK {
		t.Errorf("the baseline row carries a matching waiver and must be softened to advisory OK, got %+v", baseline)
	}
	fault := findFinding(t, gate, MaterializedEdgeSurfacePrefix+"code_calls|fault")
	if fault.OK {
		t.Fatal("baseline-only waiver greened the code_calls fault row: waiver granularity is not per-(surface, proof_gate)")
	}
}

// TestMaterializedEdgeSQLFaultHonestlyCovered pins the honest landing shape
// against the REAL committed manifest and waivers: the SQL baseline and fault
// rows are both genuinely covered, and neither is standing on a waiver.
//
// #5555 fixed a real defect -- the fired-fault assertion had been two
// independent whole-file greps that both matched when the fault landed on
// CloudResource -- and cell_killworker_sql was proven live first.
// cell_failgraphwrite_sql then spent months looking inert in CI, and the
// dimension was waived on that reading. It was wrong: the fault fired, and the
// assertion that read its marker called `rg`, which the fault-injection runner
// does not have, so "command not found" was indistinguishable from a negative
// match (#5974).
//
// The test now guards the opposite direction. Going green early was the old
// risk; the new one is a proven dimension being quietly re-waived, so this
// fails if a waiver reappears or if the coverage stops resolving through its
// Odù.
func TestMaterializedEdgeSQLFaultHonestlyCovered(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootDir(t)
	specsDir := filepath.Join(repoRoot, "specs")

	manifest, err := replaycoverage.LoadManifest(filepath.Join(specsDir, MaterializedEdgeManifestFileName))
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	// Shared manifest alone, not LoadMaterializedEdgeLedger, for the same
	// reason as the false-green fixture: Families below is the shared half, so
	// the direct half's waivers would name families this run cannot see
	// (#6181).
	waivers, err := LoadMaterializedEdgeWaivers(filepath.Join(specsDir, MaterializedEdgeManifestFileName))
	if err != nil {
		t.Fatalf("LoadMaterializedEdgeWaivers: %v", err)
	}

	cov, gate, _ := RunMaterializedEdgeCoverage(MaterializedEdgeCoverageInputs{
		Families: reducer.MaterializedEdgeFamilies(),
		Manifest: manifest,
		Waivers:  waivers,
		Catalog:  ifa.CatalogByName(),
		RepoRoot: repoRoot,
		Blocking: true,
	})
	if gate.Failed() {
		t.Fatalf("real manifest must keep the gate green: %+v", gate.Findings)
	}

	// Baseline: genuinely covered, not merely waived.
	baseline := findMaterializedEdgeCoverage(t, cov, MaterializedEdgeSurfacePrefix+"sql_relationships", replaycoverage.ScenarioTypeBaseline)
	if baseline.Status != replaycoverage.StatusCovered {
		t.Errorf("sql_relationships baseline status = %q, want covered", baseline.Status)
	}

	// Fault: covered by real proof, not by a waiver. It was waived until #5974 on
	// the belief that cell_failgraphwrite_sql did not fire in CI. It did fire;
	// the assertion reading its marker shelled out to a binary the runner does
	// not have, so a working fault read as an inert one.
	fault := findMaterializedEdgeCoverage(t, cov, MaterializedEdgeSurfacePrefix+"sql_relationships", replaycoverage.ScenarioTypeFault)
	if fault.Status != replaycoverage.StatusCovered {
		t.Errorf("sql_relationships fault status = %q, detail=%q, want covered", fault.Status, fault.Detail)
	}
	// Covered must mean resolved-through-the-Odù, not merely present. A row that
	// resolves to an empty or vacuous detail would satisfy the status check while
	// proving nothing -- the exact false-green this file exists to catch.
	if !strings.Contains(fault.Detail, "odu:ifa-sql-family") {
		t.Errorf("sql fault coverage must resolve through its Odù, got detail %q", fault.Detail)
	}

	faultFinding := findFinding(t, gate, MaterializedEdgeSurfacePrefix+"sql_relationships|fault")
	if !faultFinding.OK {
		t.Errorf("covered sql fault row must not fail the gate, got %+v", faultFinding)
	}

	byKey := materializedEdgeWaiversByKey(waivers)
	if _, ok := byKey[materializedEdgeWaiverKey{Surface: MaterializedEdgeSurfacePrefix + "sql_relationships", ProofGate: materializedEdgeProofGateFault}]; ok {
		t.Error("sql_relationships fault is proven live since #5974; a waiver here would silently downgrade a proven dimension")
	}
}

// findFinding returns the goldengate finding whose Check equals check.
func findFinding(t *testing.T, gate *goldengate.Report, check string) goldengate.Finding {
	t.Helper()
	for _, f := range gate.Findings {
		if f.Check == check {
			return f
		}
	}
	t.Fatalf("no finding with check %q in %+v", check, gate.Findings)
	return goldengate.Finding{}
}

// TestMaterializedEdgeLedgerRejectsCoverageDeclaredInBothHalves holds the
// coverage rows to the same cross-file rule LoadMaterializedEdgeLedger already
// applies to waivers (#6181, #6228).
//
// LoadManifest rejects a (surface, scenario_type) declared twice inside one
// file. Across the two halves nothing did: LoadMaterializedEdgeLedger appended
// the direct half's coverage to the shared half's unchecked, so the same
// dimension claimed in both would resolve covered twice and inflate every
// covered total a maintainer reads — the exact reason the waiver merge rejects
// its own cross-file duplicate.
//
// Unreachable while the direct half has zero coverage rows, and reachable the
// day #6228 converts its first waiver into one, which is the file's whole
// purpose.
func TestMaterializedEdgeLedgerRejectsCoverageDeclaredInBothHalves(t *testing.T) {
	t.Parallel()

	const row = `version: "1"
coverage:
  - surface: "materialized_edges:assumes_iam_role"
    scenario: odu
    scenario_type: %s
    ref: "odu:ifa-review-probe"
    proof_gate: ifa-determinism
`
	writeHalves := func(t *testing.T, sharedType, directType string) string {
		t.Helper()
		dir := t.TempDir()
		for name, scenarioType := range map[string]string{
			MaterializedEdgeManifestFileName:       sharedType,
			MaterializedEdgeDirectManifestFileName: directType,
		} {
			content := strings.Replace(row, "%s", scenarioType, 1)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
		return dir
	}

	t.Run("same dimension in both halves is rejected", func(t *testing.T) {
		t.Parallel()
		_, _, err := LoadMaterializedEdgeLedger(writeHalves(t, "baseline", "baseline"))
		if err == nil {
			t.Fatal("a (surface, scenario_type) coverage row declared in BOTH ledger halves must fail to load; appended blindly it double-counts as covered")
		}
		for _, want := range []string{
			MaterializedEdgeManifestFileName,
			MaterializedEdgeDirectManifestFileName,
			"assumes_iam_role",
			"baseline",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error does not name %q, so the operator cannot find the duplicate: %v", want, err)
			}
		}
	})

	t.Run("different dimensions of one surface still load", func(t *testing.T) {
		t.Parallel()
		manifest, _, err := LoadMaterializedEdgeLedger(writeHalves(t, "baseline", "fault"))
		if err != nil {
			t.Fatalf("a surface split across halves by scenario_type is not a duplicate and must load: %v", err)
		}
		if len(manifest.Coverage) != 2 {
			t.Errorf("merged coverage has %d row(s), want 2; the halves stopped merging", len(manifest.Coverage))
		}
	})
}
