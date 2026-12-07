// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package catalog serves GET /api/v0/terraform/providers and
// GET /api/v0/terraform/modules (#12225). Both routes read active-generation
// PostgreSQL catalog rows projected by DomainTerraformCatalogProjection with
// strict tenant repository/scope grant enforcement, keyset pagination,
// version-skew comparisons with exclusion counts, grouped rollups, and
// grant-filtered internal module repository resolution.
package catalog
