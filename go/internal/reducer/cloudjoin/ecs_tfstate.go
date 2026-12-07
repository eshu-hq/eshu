// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import "context"

// DefaultECSTfstateLookupCap bounds the active terraform_state_resource scan
// when reading applied ECS service state rows across scopes.
const DefaultECSTfstateLookupCap = 5000

// ECSTfstateClaim is one applied-state claim for an aws_ecs_service read from
// an active terraform_state_resource fact generation.
type ECSTfstateClaim struct {
	ScopeID       string
	Name          string
	Cluster       string
	RepoID        string
	Path          string
	Address       string
	ServiceARN    string
	RepoAmbiguous bool
}

// ECSTfstateResult is a bounded active terraform_state_resource lookup result.
// Complete is true when all matching rows fit below the safety limit; an
// incomplete result fails closed rather than binding on a truncated prefix.
type ECSTfstateResult struct {
	Claims   []ECSTfstateClaim
	Complete bool
}

// ECSTfstateLookup lists active-generation terraform_state_resource claims
// matching the requested aws_ecs_service names.
type ECSTfstateLookup interface {
	ListECSTfstateClaims(ctx context.Context, serviceNames []string) (ECSTfstateResult, error)
}
