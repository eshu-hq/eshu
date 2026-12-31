// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"path/filepath"
	"testing"
)

// proofListingPlan plans one changed path through the real registry and the
// real PR workflow definitions in full mode, the way the PR trigger does.
func proofListingPlan(t *testing.T, path string) (map[string][]string, []string) {
	t.Helper()
	root := filepath.Join("..", "..", "..", "..")
	reg, err := Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defs, _ := trustedPRWorkflowDefsForTest(t, root)
	plan, err := PlanPRWorkflows(defs, []string{path}, false, "main", "full", nil)
	if err != nil {
		t.Fatalf("plan %s: %v", path, err)
	}
	gates, err := SelectPRGateIDs(reg, defs, []string{path}, false, "full", plan)
	if err != nil {
		t.Fatalf("select %s: %v", path, err)
	}
	return plan, gates
}

// TestEveryProofListedGoFilePlansTheStaticMirror pins #12585: the live-tests
// ledger lists every tracked go/ file plus every *.go anywhere in the repo,
// and classifies proof tests by a case-insensitive suffix. A changed path the
// verifier lists must therefore plan the live-backend workflow and select the
// live-backend-static-mirror gate, including mixed-case proof names and
// non-test Go files outside go/ that the old '**/*_proof_test.go' trigger
// missed. Paths the verifier does not list must not.
func TestEveryProofListedGoFilePlansTheStaticMirror(t *testing.T) {
	positives := []string{
		"sdk/go/x/a_proof_test.go",
		"sdk/go/zz_Proof_test.go",
		"zz_Proof_test.go",
		"tools/x/zz_Proof_test.go",
		"sdk/go/x/zz_PROOF_test.go",
		"sdk/go/x/zz_proof_Test.go",
		"sdk/go/x/zz_PROOF_TEST.go",
		"sdk/go/collector/x.go",
		"templates/collector/x_test.go",
		"examples/x/main.go",
		"tests/fixtures/x.go",
		"x.go",
	}
	for _, path := range positives {
		t.Run("plans/"+path, func(t *testing.T) {
			plan, gates := proofListingPlan(t, path)
			if !containsString(plan["postgres-and-concurrency.yml"], "live-backend-static-mirror") {
				t.Errorf("%s: postgres-and-concurrency.yml plan = %v, want live-backend-static-mirror", path, plan["postgres-and-concurrency.yml"])
			}
			if !containsString(gates, "live-backend-static-mirror") {
				t.Errorf("%s: gate live-backend-static-mirror not selected", path)
			}
		})
	}
	for _, path := range []string{"docs/x.md", "sdk/go/x/notes.txt"} {
		t.Run("ignores/"+path, func(t *testing.T) {
			plan, _ := proofListingPlan(t, path)
			if jobs, ok := plan["postgres-and-concurrency.yml"]; ok {
				t.Errorf("%s: live-backend-tests.yml planned %v, want not planned", path, jobs)
			}
		})
	}
}
