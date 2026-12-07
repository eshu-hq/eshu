// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package catalog owns the PostgreSQL write and read stores for
// Terraform provider and module catalog declarations (migration 452, #12225).
//
// Writer replaces one (scope_id, generation_id) slice of
// terraform_provider_declarations and terraform_module_declarations atomically
// inside a single transaction so reducer replays are idempotent. Both tables
// reference ingestion_scopes(scope_id) and scope_generations(generation_id)
// ON DELETE CASCADE with generation-leading indexes so callers must target an
// existing scope generation and generation pruning cascades without seq scans.
//
// Reader serves bounded, deterministically ordered, keyset-paginated active
// generation reads (joining ingestion_scopes and scope_generations with
// status = 'active'), version-skew comparisons with exclusion counts, grouped
// rollups, active USES_MODULE relationship lookups, and strict tenant
// repository/scope grant enforcement.
package catalog
