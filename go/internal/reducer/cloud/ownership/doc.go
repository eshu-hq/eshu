// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ownership implements DomainCloudResourceOwnershipCorrelation (#12462),
// bridging AWS ECR repositories and Lambda functions (plus mirrored
// OciRegistryRepository nodes) to owning Repository nodes via derived
// DERIVED_OWNED_BY provenance edges. Lambda Tier 2b (#12978) admits
// zip-packaged Lambdas from static GitHub Actions `aws lambda
// update-function-code` deploy targets read through WorkflowDeployTargetLookup.
//
// Exact BUILT_FROM provenance remains strictly separate (see
// internal/reducer/containerimage and docs/internal/design/5472-graph-projection-policy.md).
// Every edge emitted by this domain stamps source_confidence='derived' and
// provenance_tier='derived_ownership', fails closed on ambiguity and negative
// guards (third-party/cross-account images and shared GitOps control repos),
// and retracts unconditionally per scope before reprojecting.
package ownership
