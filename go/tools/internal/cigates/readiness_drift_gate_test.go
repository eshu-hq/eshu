// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"path/filepath"
	"slices"
	"testing"
)

// TestReadinessDriftGateIsSelectedOnPullRequests pins #11816: the hermetic
// live-postgres-readiness drift gate runs in the static-mirror job of
// live-backend-tests.yml, so the trusted PR plan must select that job and its
// owner row for every input the drift script reads. The same job runs the
// hermetic checkout wiring tests (#12109), so their entry point and test module
// select it too. Unrelated paths must select neither.
func TestReadinessDriftGateIsSelectedOnPullRequests(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	defs := loadAllCallableFragments(t, root)
	reg, err := Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load registry: %v", err)
	}
	const (
		workflow = "postgres-and-concurrency.yml"
		job      = "live-backend-static-mirror"
		gate     = "live-backend-static-mirror"
	)
	selected := func(t *testing.T, path string) (bool, bool) {
		t.Helper()
		planned, err := PlanPRWorkflows(defs, []string{path}, false, "main", "full", nil)
		if err != nil {
			t.Fatalf("PlanPRWorkflows(%s): %v", path, err)
		}
		ids, err := SelectPRGateIDs(reg, defs, []string{path}, false, "full", planned)
		if err != nil {
			t.Fatalf("SelectPRGateIDs(%s): %v", path, err)
		}
		return slices.Contains(planned[workflow], job), slices.Contains(ids, gate)
	}
	for _, path := range []string{
		"go/internal/storage/postgres/queue/reducer/digest_replay_11619_live_test.go",
		"go/internal/storage/postgres/readiness_helper_test.go",
		"specs/live-tests.v1.yaml",
		"specs/ci/live-tests.d/live-tests-07.yaml",
		"specs/ci/live-tests.d/live-tests-readiness-part5b.generated.yaml",
		"scripts/lib/live_postgres_readiness_inventory_generated.py",
		"scripts/lib/live_postgres_readiness_inventory_gen_cmd_ifa.py",
		"scripts/lib/live_postgres_readiness_inventory_helpers.py",
		"scripts/lib/common/live-postgres-readiness-env.sh",
		"scripts/lib/live_postgres_readiness_gen_scan.py",
		"scripts/lib/live_postgres_readiness_records.py",
		"scripts/lib/live_postgres_readiness_events.py",
		"scripts/lib/live_postgres_readiness_results.py",
		"scripts/generate/live-postgres-readiness.py",
		"scripts/verify/live-postgres-readiness-drift.sh",
		"scripts/tests/test-verify-live-postgres-readiness-drift.sh",
		".github/workflows/postgres-and-concurrency.yml",
		"scripts/lib/live_postgres_readiness_weights_delta_cases.py",
		"scripts/tests/test-live-postgres-readiness-shards.py",
		"scripts/lib/live_postgres_readiness_weights_delta.py",
	} {
		jobSelected, gateSelected := selected(t, path)
		if !jobSelected || !gateSelected {
			t.Errorf("%s: job selected=%v gate selected=%v, want both", path, jobSelected, gateSelected)
		}
	}
	for _, path := range []string{
		"docs/public/reference/local-testing.md",
		"README.md",
		"go/internal/storage/postgres/README.md",
		"apps/console/src/main.tsx",
		"scripts/lib/live_postgres_readiness_calibration.py",
	} {
		jobSelected, gateSelected := selected(t, path)
		if jobSelected || gateSelected {
			t.Errorf("%s: job selected=%v gate selected=%v, want neither", path, jobSelected, gateSelected)
		}
	}
}
