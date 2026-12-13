// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package conformance gates the published OpenAPI read surface against the
// universal list-pagination contract.
//
// The package holds tests only. They walk openapi.Spec(), read the route
// channel column of cmd/eshu-local-api/CUTOVER_OWNERSHIP.md to skip mutation
// routes, and require every read operation to be in exactly one bucket:
// compliant (a bounded integer limit with minimum >= 1 and maximum > 0, a
// continuation input, and a 200 response whose top-level pagination property
// references PaginationMetadata), the scalar allowlist in
// testdata/scalar_routes.json, or the pending ledger in
// testdata/pending_routes.json. Ledger rows must match measured facets
// exactly, so fixing a route forces its row to shrink, and the ledger may only
// shrink against the revision named by ESHU_PAGINATION_LEDGER_BASE.
package conformance
