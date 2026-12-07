// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate materializes and retracts canonical APPLIED_AS graph edges
// linking (:TerraformStateResource) nodes to the (:CloudResource) nodes they
// applied via exact ARN matches.
package tfstate
