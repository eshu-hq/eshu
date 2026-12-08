// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"strings"
	"testing"
)

// TestSplitScopedWorkloadIDSplitsRepositoryAndName pins the scoped-id parse:
// workload:<repo_id>:<name> splits into its repository and name segments.
func TestSplitScopedWorkloadIDSplitsRepositoryAndName(t *testing.T) {
	t.Parallel()

	repo, name, err := splitScopedWorkloadID("workload:scope-9:api-deploy")
	if err != nil {
		t.Fatalf("splitScopedWorkloadID() error = %v", err)
	}
	if repo != "scope-9" || name != "api-deploy" {
		t.Fatalf("splitScopedWorkloadID() = (%q, %q), want (%q, %q)", repo, name, "scope-9", "api-deploy")
	}
}

// TestSplitScopedWorkloadIDRejectsUnscopedHandles pins the rejection contract
// the seed SETs depend on: only repository-scoped ids resolve, so a legacy
// bare handle or an empty segment fails instead of seeding a node the writer
// never MATCHes.
func TestSplitScopedWorkloadIDRejectsUnscopedHandles(t *testing.T) {
	t.Parallel()

	for _, id := range []string{
		"",
		"api-deploy",
		"workload:",
		"workload::api-deploy",
		"workload:scope-9:",
		"workload:scope-9:api:extra",
		"other:scope-9:api-deploy",
	} {
		if _, _, err := splitScopedWorkloadID(id); err == nil {
			t.Errorf("splitScopedWorkloadID(%q) = nil, want a scoping error", id)
		} else if !strings.Contains(err.Error(), "workload:<repo_id>:<name>") {
			t.Errorf("splitScopedWorkloadID(%q) error = %q, want it to name the scoped-id shape", id, err)
		}
	}
}

// TestModeLabelNamesBlockingState pins the coverage report mode label: the
// blocking run and the advisory run render distinct headers.
func TestModeLabelNamesBlockingState(t *testing.T) {
	t.Parallel()

	if got := modeLabel(true); got != "blocking" {
		t.Fatalf("modeLabel(true) = %q, want %q", got, "blocking")
	}
	if got := modeLabel(false); got != "advisory" {
		t.Fatalf("modeLabel(false) = %q, want %q", got, "advisory")
	}
}

// TestNewWorkloadEndpointsBackendErrorWrapsCause pins the backend error
// contract: the stage names the failing step and the cause stays wrapped for
// errors.Is/As callers.
func TestNewWorkloadEndpointsBackendErrorWrapsCause(t *testing.T) {
	t.Parallel()

	cause := errors.New("connection refused")
	err := newWorkloadEndpointsBackendError("count workloads", cause)
	if err == nil {
		t.Fatal("newWorkloadEndpointsBackendError() = nil, want an error")
	}
	if got, want := err.Error(), "count workloads: connection refused"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("errors.Is(%v) = false, want the cause preserved", err)
	}
}
