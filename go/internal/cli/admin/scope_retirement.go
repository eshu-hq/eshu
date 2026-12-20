// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"fmt"
	"net/url"
	"strings"
)

const maxScopeRetireSelectors = 25

// ScopeRetireInput carries operator inputs for standalone collector scope
// retirement (POST /api/v0/admin/scope-retirements). The Go struct zero value
// of DryRun is false (execute); the HTTP API and the `eshu admin scope retire`
// CLI flag both default to true (preview only). Executing (DryRun=false)
// requires Confirm=true, a non-empty Reason, and an IdempotencyKey.
type ScopeRetireInput struct {
	ScopeIDs       []string
	Reason         string
	IdempotencyKey string
	DryRun         bool
	Confirm        bool
}

// RetireScopes validates CLI flags and invokes POST /api/v0/admin/scope-retirements.
func RetireScopes(client Client, in ScopeRetireInput) (any, error) {
	scopes := make([]string, 0, len(in.ScopeIDs))
	for _, s := range in.ScopeIDs {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			scopes = append(scopes, trimmed)
		}
	}
	if len(scopes) == 0 || len(scopes) > maxScopeRetireSelectors {
		return nil, fmt.Errorf("--scope is required (1 to %d scope IDs)", maxScopeRetireSelectors)
	}
	body := map[string]any{
		"scope_ids": scopes,
		"dry_run":   in.DryRun,
	}
	if !in.DryRun {
		if !in.Confirm {
			return nil, fmt.Errorf("--confirm is required when --dry-run=false")
		}
		if strings.TrimSpace(in.Reason) == "" {
			return nil, fmt.Errorf("--reason is required when --dry-run=false")
		}
		idempotencyKey := strings.TrimSpace(in.IdempotencyKey)
		if idempotencyKey == "" {
			generated, err := NewRetireIdempotencyKey()
			if err != nil {
				return nil, err
			}
			idempotencyKey = generated
		}
		body["reason"] = strings.TrimSpace(in.Reason)
		body["idempotency_key"] = idempotencyKey
		body["confirm_scope_ids"] = scopes
	}
	var result any
	if err := client.Post("/api/v0/admin/scope-retirements", body, &result); err != nil {
		return nil, err //nolint:wrapcheck // Client error is already operator-facing (#12770).
	}
	return result, nil
}

// ScopeRetireStatus retrieves progress for one standalone scope retirement
// tombstone (GET /api/v0/admin/scope-retirements/{id}).
func ScopeRetireStatus(client Client, retirementID string) (any, error) {
	id := strings.TrimSpace(retirementID)
	if id == "" {
		return nil, fmt.Errorf("--id is required")
	}
	var result any
	if err := client.Get("/api/v0/admin/scope-retirements/"+url.PathEscape(id), &result); err != nil {
		return nil, err //nolint:wrapcheck // Client error is already operator-facing (#12770).
	}
	return result, nil
}
