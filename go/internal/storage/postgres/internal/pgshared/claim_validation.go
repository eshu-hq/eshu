// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// ValidateClaimSelector checks the claim selector preconditions shared by
// the workflow control store and its root callers.
func ValidateClaimSelector(selector workflow.ClaimSelector) error {
	if strings.TrimSpace(string(selector.CollectorKind)) == "" {
		return fmt.Errorf("collector kind is required")
	}
	if strings.TrimSpace(selector.CollectorInstanceID) == "" {
		return fmt.Errorf("collector instance id is required")
	}
	if strings.TrimSpace(selector.OwnerID) == "" {
		return fmt.Errorf("owner id is required")
	}
	if strings.TrimSpace(selector.ClaimID) == "" {
		return fmt.Errorf("claim id is required")
	}
	return nil
}

// ValidateClaimMutation checks the claim mutation preconditions shared by
// the workflow control store and the ingestion claim paths.
func ValidateClaimMutation(mutation workflow.ClaimMutation) error {
	if strings.TrimSpace(mutation.WorkItemID) == "" {
		return fmt.Errorf("work item id is required")
	}
	if strings.TrimSpace(mutation.ClaimID) == "" {
		return fmt.Errorf("claim id is required")
	}
	if mutation.FencingToken <= 0 {
		return fmt.Errorf("fencing token must be positive")
	}
	if strings.TrimSpace(mutation.OwnerID) == "" {
		return fmt.Errorf("owner id is required")
	}
	if mutation.ObservedAt.IsZero() {
		return fmt.Errorf("observed at is required")
	}
	if _, err := ValidateClaimMutationTenantBoundary(mutation); err != nil {
		return err
	}
	if err := claimplane.ValidateClaimFailureOperation(mutation.FailureOperation); err != nil {
		return err
	}
	return nil
}

// ValidateClaimMutationTenantBoundary reports whether the mutation carries
// a complete tenant boundary, failing on a partial one.
func ValidateClaimMutationTenantBoundary(mutation workflow.ClaimMutation) (bool, error) {
	values := []string{
		mutation.TenantID,
		mutation.WorkspaceID,
		mutation.SubjectClass,
		mutation.PolicyRevisionHash,
	}
	present := 0
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			present++
		}
	}
	if present == 0 {
		return false, nil
	}
	if present != len(values) {
		return false, fmt.Errorf("claim tenant boundary requires tenant_id, workspace_id, subject_class, and policy_revision_hash")
	}
	return true, nil
}

// ValidateCompleteClaimMutation checks the resolved-identity completeness
// rule on top of ValidateClaimMutation.
func ValidateCompleteClaimMutation(mutation workflow.ClaimMutation) error {
	if err := ValidateClaimMutation(mutation); err != nil {
		return err
	}
	resolved := []string{
		mutation.ResolvedScopeID,
		mutation.ResolvedAcceptanceUnitID,
		mutation.ResolvedSourceRunID,
		mutation.ResolvedGenerationID,
	}
	anyResolved := false
	for _, value := range resolved {
		if strings.TrimSpace(value) != "" {
			anyResolved = true
			break
		}
	}
	if !anyResolved {
		return nil
	}
	for _, value := range []struct {
		field string
		raw   string
	}{
		{field: "resolved_scope_id", raw: mutation.ResolvedScopeID},
		{field: "resolved_acceptance_unit_id", raw: mutation.ResolvedAcceptanceUnitID},
		{field: "resolved_source_run_id", raw: mutation.ResolvedSourceRunID},
		{field: "resolved_generation_id", raw: mutation.ResolvedGenerationID},
	} {
		if strings.TrimSpace(value.raw) == "" {
			return fmt.Errorf("%s is required when resolving claim identity", value.field)
		}
	}
	return nil
}
