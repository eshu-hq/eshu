// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/cigates"
)

// TestPrePushFloorVerifiesInventoryForConsoleRouterInputs asserts that the
// pre-push floor runs the capability-inventory verify for each console source
// the surface inventory reads its console pages from
// (go/cmd/capability-inventory/surfaces.go). The only gate that matched these
// paths was outside the floor, so a router change that dropped nine pages from
// the inventory passed `make pre-push` and first failed in CI.
func TestPrePushFloorVerifiesInventoryForConsoleRouterInputs(t *testing.T) {
	t.Parallel()
	reg, err := cigates.Load(filepath.Join(repoRoot(t), "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatal("load registry:", err)
	}

	for _, path := range []string{
		"apps/console/src/App.tsx",
		"apps/console/src/appRoutes.tsx",
		"apps/console/src/appLazyPages.ts",
		"apps/console/src/pages/DashboardPage.tsx",
	} {
		sels := cigates.FilterPrePush(reg.Select([]string{path}, cigates.TierPrePR), true)
		selected := false
		for _, sel := range sels {
			if sel.Gate.ID == "capability-inventory" && sel.Selected {
				selected = true
			}
		}
		if !selected {
			t.Errorf("gate capability-inventory is not in the pre-push selection for %s", path)
		}
	}
}
