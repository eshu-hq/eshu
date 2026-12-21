// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"strings"
	"testing"
)

// TestGoEvidenceFencerWiringHasNoSupportsReadinessGate pins the #12921
// retirement at both wiring sites: the Go-modules fence keeps its holder
// reopener and go-evidence lock observer, and no supports-readiness
// binding comes back (supports are unconditionally ready, so a readiness
// gate on the fence would only refuse work the table can already serve).
func TestGoEvidenceFencerWiringHasNoSupportsReadinessGate(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"main.go", "plan_go_reachability_scope.go"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		source := string(raw)
		for _, retired := range []string{"WithSupportsReadiness", "goModulesFenceSupportsReadiness"} {
			if strings.Contains(source, retired) {
				t.Errorf("%s still wires %s: the supports readiness gate retired in #12921", file, retired)
			}
		}
		for _, kept := range []string{
			"WithHolderReopener(postgres.ReopenSupplyChainImpactHolderInTransaction)",
			"WithGoEvidenceLockObserver(goEvidenceLockObserver(instruments))",
		} {
			if !strings.Contains(source, kept) {
				t.Errorf("%s lost the fence wiring %q", file, kept)
			}
		}
	}
}
