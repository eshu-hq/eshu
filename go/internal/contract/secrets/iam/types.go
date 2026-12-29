// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import "context"

// SecretsIAMEndpointNotReadyFailureClass identifies a cross-scope endpoint
// readiness miss that should defer without consuming the reducer retry budget.
const SecretsIAMEndpointNotReadyFailureClass = "secrets_iam_endpoint_not_ready"

// GraphProjectionFollowUpWriter enqueues the secrets/IAM graph-projection
// follow-up intent after the trust-chain stage commits a generation's
// read-model facts.
type GraphProjectionFollowUpWriter interface {
	EnqueueGraphProjectionFollowUp(
		ctx context.Context,
		scopeID string,
		generationID string,
		sourceSystem string,
	) error
}

// SecretsIAMTrustChainLoadStats summarizes the bounded evidence load.
type SecretsIAMTrustChainLoadStats struct {
	SeedFactCount   int
	LoadedFactCount int
	ExpansionPasses int
	Truncated       bool
}
