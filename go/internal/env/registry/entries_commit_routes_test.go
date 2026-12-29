// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"strings"
	"testing"
)

func TestDefaultRegistryIncludesCommitRoutesPath(t *testing.T) {
	t.Parallel()

	entry, ok := Default().Lookup("ESHU_COMMIT_ROUTES_PATH")
	if !ok {
		t.Fatal("ESHU_COMMIT_ROUTES_PATH missing from default registry")
	}
	if entry.Type != VarString || entry.Subsystem != "api" {
		t.Fatalf("ESHU_COMMIT_ROUTES_PATH metadata = (%q, %q), want (string, api)", entry.Type, entry.Subsystem)
	}

	grants, ok := Default().Lookup("ESHU_COMMIT_GRANTS_PATH")
	if !ok {
		t.Fatal("ESHU_COMMIT_GRANTS_PATH missing from default registry")
	}
	if !strings.Contains(grants.Description, "ESHU_COMMIT_ROUTES_PATH") {
		t.Fatalf("ESHU_COMMIT_GRANTS_PATH description %q missing routes-mode exclusion", grants.Description)
	}
}

func TestDefaultRegistryWorkflowClaimPlaneStatusWriter(t *testing.T) {
	t.Parallel()

	plane, ok := Default().Lookup("ESHU_WORKFLOW_CLAIM_PLANE_URL")
	if !ok {
		t.Fatal("ESHU_WORKFLOW_CLAIM_PLANE_URL missing from default registry")
	}
	if !strings.Contains(plane.Description, "CoordinatorStatusSnapshot") {
		t.Fatalf("ESHU_WORKFLOW_CLAIM_PLANE_URL description missing CoordinatorStatusSnapshot status-writer wording: %q", plane.Description)
	}
}
