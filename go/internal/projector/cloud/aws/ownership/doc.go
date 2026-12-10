// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ownership builds scope-generation reducer intents for
// DomainCloudResourceOwnershipCorrelation (#12462).
//
// It triggers persistently on aws_resource fact presence (mirroring the #5450
// retract-safety contract) so generations where ECR repositories or Lambda
// functions disappear still enqueue and retract stale DERIVED_OWNED_BY edges.
package ownership
