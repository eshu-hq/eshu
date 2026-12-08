// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate implements the additive DomainTerraformStateCloudMaterialization
// reducer handler projecting exact ARN joins between active Terraform state
// resources and AWS CloudResource nodes as (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)
// graph edges (Phase 1), plus isolated additive Phase 2 cross-stack module,
// remote-state, data-source read, and per-cloud-intent-scope 1:1 unambiguous
// normalized tag-candidate edges, verifying endpoint node existence before
// writing or counting outcomes.
package tfstate
