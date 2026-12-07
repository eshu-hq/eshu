// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate implements the additive DomainTerraformStateCloudMaterialization
// reducer handler projecting exact ARN joins between active Terraform state
// resources and AWS CloudResource nodes as (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)
// graph edges, verifying source :TerraformStateResource node existence before
// recording or writing edges so absent cross-scope nodes are reclassified as
// skipped (source_not_materialized) rather than counted as materialized.
package tfstate
