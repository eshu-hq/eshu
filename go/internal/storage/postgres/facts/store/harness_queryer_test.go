// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"strings"
)

// This file keeps the shared fake query harness the root package tests
// script store reads through. The status store leaf carries its own copy
// for its package tests; the query-routing branches here reference the
// shared query constants from internal/pgshared so no shipped SQL is
// copied.

// args records each call's bind arguments so a test can prove the store
// actually passes a value through to the query, not merely that a caller
// set a struct field (#5167 review).

// The source-pacing status reads (#10882) are additive snapshot
// sections scripted by their own tests through a dedicated fake; here
// they must never consume another test's scripted response queue.

// isInfraInventoryStatusQuery matches the infra read model fence-state read
// (inventory.ReadFenceState) that the status snapshot issues.
func isInfraInventoryStatusQuery(query string) bool {
	return strings.Contains(query, "FROM infra_resource_entity_dirty_repos")
}
