// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package securityfinding owns the shared normalized row types and deterministic
// cross-source contribution coalescing rules for CloudSecurityFinding records.
// Both the reducer domain (reducer/security/finding) and the Cypher writer
// (storage/cypher/cloud/security/finding) depend on this leaf package without
// forming an import cycle with storage/cypher or reducer.
package securityfinding
