// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func validClaimMutation() workflow.ClaimMutation {
	return workflow.ClaimMutation{
		WorkItemID:   "item-1",
		ClaimID:      "claim-1",
		FencingToken: 1,
		OwnerID:      "owner-1",
		ObservedAt:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

// TestValidateClaimSelector covers every required-field branch.
func TestValidateClaimSelector(t *testing.T) {
	t.Parallel()
	valid := workflow.ClaimSelector{CollectorKind: "git", CollectorInstanceID: "inst-1", OwnerID: "owner-1", ClaimID: "claim-1"}
	if err := pgshared.ValidateClaimSelector(valid); err != nil {
		t.Fatalf("ValidateClaimSelector(valid) = %v, want nil", err)
	}
	for name, mutate := range map[string]func(*workflow.ClaimSelector){
		"kind":     func(s *workflow.ClaimSelector) { s.CollectorKind = " " },
		"instance": func(s *workflow.ClaimSelector) { s.CollectorInstanceID = "" },
		"owner":    func(s *workflow.ClaimSelector) { s.OwnerID = "" },
		"claim":    func(s *workflow.ClaimSelector) { s.ClaimID = "" },
	} {
		s := valid
		mutate(&s)
		if err := pgshared.ValidateClaimSelector(s); err == nil {
			t.Fatalf("ValidateClaimSelector(missing %s) = nil, want error", name)
		}
	}
}

// TestValidateClaimMutation covers every required-field branch.
func TestValidateClaimMutation(t *testing.T) {
	t.Parallel()
	if err := pgshared.ValidateClaimMutation(validClaimMutation()); err != nil {
		t.Fatalf("ValidateClaimMutation(valid) = %v, want nil", err)
	}
	for name, mutate := range map[string]func(*workflow.ClaimMutation){
		"work item": func(m *workflow.ClaimMutation) { m.WorkItemID = " " },
		"claim":     func(m *workflow.ClaimMutation) { m.ClaimID = "" },
		"fencing":   func(m *workflow.ClaimMutation) { m.FencingToken = 0 },
		"owner":     func(m *workflow.ClaimMutation) { m.OwnerID = "" },
		"observed":  func(m *workflow.ClaimMutation) { m.ObservedAt = time.Time{} },
		"operation": func(m *workflow.ClaimMutation) { m.FailureOperation = strings.Repeat("x", 65) },
		"tenant":    func(m *workflow.ClaimMutation) { m.TenantID = "tenant-1" },
	} {
		m := validClaimMutation()
		mutate(&m)
		if err := pgshared.ValidateClaimMutation(m); err == nil {
			t.Fatalf("ValidateClaimMutation(%s) = nil, want error", name)
		}
	}
}

// TestValidateClaimMutationTenantBoundary covers empty, partial, and full boundaries.
func TestValidateClaimMutationTenantBoundary(t *testing.T) {
	t.Parallel()
	present, err := pgshared.ValidateClaimMutationTenantBoundary(validClaimMutation())
	if err != nil || present {
		t.Fatalf("empty boundary = %v, %v; want false, nil", present, err)
	}
	partial := validClaimMutation()
	partial.TenantID, partial.WorkspaceID = "tenant-1", "ws-1"
	present, err = pgshared.ValidateClaimMutationTenantBoundary(partial)
	if err == nil || present {
		t.Fatalf("partial boundary = %v, %v; want false, error", present, err)
	}
	three := validClaimMutation()
	three.TenantID, three.WorkspaceID, three.SubjectClass = "tenant-1", "ws-1", "class-1"
	present, err = pgshared.ValidateClaimMutationTenantBoundary(three)
	if err == nil || present {
		t.Fatalf("three-of-four boundary = %v, %v; want false, error", present, err)
	}
	blank := validClaimMutation()
	blank.TenantID = "  "
	present, err = pgshared.ValidateClaimMutationTenantBoundary(blank)
	if err != nil || present {
		t.Fatalf("whitespace-only boundary = %v, %v; want false, nil", present, err)
	}
	full := validClaimMutation()
	full.TenantID, full.WorkspaceID, full.SubjectClass, full.PolicyRevisionHash = "tenant-1", "ws-1", "class-1", "hash-1"
	present, err = pgshared.ValidateClaimMutationTenantBoundary(full)
	if err != nil || !present {
		t.Fatalf("full boundary = %v, %v; want true, nil", present, err)
	}
}

// TestValidateCompleteClaimMutation covers the resolved-identity completeness rule.
func TestValidateCompleteClaimMutation(t *testing.T) {
	t.Parallel()
	if err := pgshared.ValidateCompleteClaimMutation(validClaimMutation()); err != nil {
		t.Fatalf("plain mutation = %v, want nil", err)
	}
	resolved := validClaimMutation()
	resolved.ResolvedScopeID = "scope-1"
	if err := pgshared.ValidateCompleteClaimMutation(resolved); err == nil {
		t.Fatal("partial resolved identity = nil, want error")
	}
	resolved.ResolvedAcceptanceUnitID, resolved.ResolvedSourceRunID, resolved.ResolvedGenerationID = "unit-1", "run-1", "gen-1"
	if err := pgshared.ValidateCompleteClaimMutation(resolved); err != nil {
		t.Fatalf("full resolved identity = %v, want nil", err)
	}
	invalid := validClaimMutation()
	invalid.FencingToken = -1
	if err := pgshared.ValidateCompleteClaimMutation(invalid); err == nil {
		t.Fatal("invalid base mutation = nil, want error")
	}
}

// TestValidateClaimMutationRejectsControlCharsInFailureOperation exercises
// claimplane.ValidateClaimFailureOperation through ValidateClaimMutation.
func TestValidateClaimMutationRejectsControlCharsInFailureOperation(t *testing.T) {
	t.Parallel()
	m := validClaimMutation()
	m.FailureOperation = "commit\nspoof"
	if err := pgshared.ValidateClaimMutation(m); err == nil {
		t.Fatal("ValidateClaimMutation(newline in failure_operation) = nil, want error")
	}
}
