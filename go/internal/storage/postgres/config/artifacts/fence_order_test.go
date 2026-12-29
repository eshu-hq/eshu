// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package artifacts_test

import (
	"fmt"
	"strings"
	"testing"
)

// fenceOrderError reports whether names applies the fence triggers before
// the version-0 seed, and both after the migration 170 tables. The seed
// must follow the triggers: every write after the trigger commit bumps, so a
// row the seed skips (ON CONFLICT DO NOTHING) is already fenced. A seed that
// ran first would leave a window where a write changes content without a
// bump.
func fenceOrderError(names []string) error {
	index := map[string]int{}
	for i, name := range names {
		index[name] = i
	}
	tables, okTables := index["config_artifact_read_model"]
	triggers, okTriggers := index["content_files_version_fence"]
	seed, okSeed := index["config_artifact_content_versions_seed"]
	switch {
	case !okTables || !okTriggers || !okSeed:
		return fmt.Errorf("missing a PR3b migration: tables %v, triggers %v, seed %v", okTables, okTriggers, okSeed)
	case tables > triggers:
		return fmt.Errorf("fence triggers (position %d) apply before the migration 170 tables (position %d)", triggers, tables)
	case triggers > seed:
		return fmt.Errorf("version-0 seed (position %d) applies before the fence triggers (position %d)", seed, triggers)
	}
	return nil
}

// TestFenceMigrationsApplyTriggersBeforeSeed pins the PR3b-1b order inside
// the v1 baseline: read-model tables, then the fence triggers, then any
// version-0 seed rows. Fresh installs carry no seed rows for repositories
// that do not exist yet, so the seed check fires only if a VALUES seed is
// present; the appended seed section sits after the trigger section by
// construction.
func TestFenceMigrationsApplyTriggersBeforeSeed(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	tables := strings.Index(sql, "CREATE TABLE IF NOT EXISTS config_artifact_content_versions")
	triggers := strings.Index(sql, "CREATE OR REPLACE TRIGGER content_files_version_fence")
	if triggers < 0 {
		triggers = strings.Index(sql, "content_files_version_fence")
	}
	seed := strings.LastIndex(sql, "INSERT INTO config_artifact_content_versions VALUES")
	switch {
	case tables < 0 || triggers < 0:
		t.Fatalf("missing a PR3b baseline section: tables %v, triggers %v", tables >= 0, triggers >= 0)
	case tables > triggers:
		t.Fatalf("fence triggers (position %d) apply before the read-model tables (position %d)", triggers, tables)
	case seed >= 0 && triggers > seed:
		t.Fatalf("version-0 seed (position %d) applies before the fence triggers (position %d)", seed, triggers)
	}
}
