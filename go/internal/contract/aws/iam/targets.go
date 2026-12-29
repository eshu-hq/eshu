// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import "context"

// CrossScopeTarget is one exact identity-policy target ARN the CAN_PERFORM
// handler asks sibling scopes for.
type CrossScopeTarget struct {
	ServiceKind string
	Region      string
	ARN         string
}

// CrossScopeTargetRequest bounds one cross-scope lookup: one AWS account, the
// scope to exclude, and the exact target ARNs.
type CrossScopeTargetRequest struct {
	AccountID      string
	ExcludeScopeID string
	Targets        []CrossScopeTarget
}

// CrossScopeTargetScope is the readiness state of one candidate target scope,
// sampled before its facts were loaded.
type CrossScopeTargetScope struct {
	ScopeID            string
	ActiveGenerationID string
	GenerationActive   bool
	NodesCommitted     bool
	GenerationPending  bool
}

// CrossScopeTargetSnapshot is a loader's answer: every candidate scope's state
// plus, per scope, the aws_resource facts from its pinned active generation.
type CrossScopeTargetSnapshot[E any] struct {
	Scopes    []CrossScopeTargetScope
	Resources map[string][]E
}

// CrossScopeTargetLoader resolves exact CAN_PERFORM target ARNs from sibling
// AWS scopes of the same account.
type CrossScopeTargetLoader[E any] interface {
	LoadCrossScopeTargets(ctx context.Context, request CrossScopeTargetRequest) (CrossScopeTargetSnapshot[E], error)
}
