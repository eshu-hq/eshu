// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate materializes and retracts canonical APPLIED_AS graph edges
// linking (:TerraformStateResource) nodes to (:CloudResource) nodes via exact
// ARN matches, as well as Phase 2 cross-stack and tag-candidate edges
// (APPLIED_FROM_MODULE, READS_REMOTE_STATE, READS_CLOUD_RESOURCE,
// TAG_CORRELATED_WITH).
package tfstate
