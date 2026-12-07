// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package catalog implements the DomainTerraformCatalogProjection reducer
// domain (#12225). It extracts Terraform provider and module declarations from
// active repository file facts (terraform_lock_providers, terraform_blocks,
// terraform_providers, terraform_modules) and active
// terraform_state_provider_binding facts, normalizes sources and semver
// constraints, resolves owning repositories for state snapshots via
// tfstatebackend.Resolver, and replaces the (scope_id, generation_id) slice in
// PostgreSQL atomically.
package catalog
