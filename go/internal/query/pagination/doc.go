// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pagination defines the canonical pagination metadata block emitted
// across Eshu's security and inventory list HTTP APIs.
//
// Every list response that adopts this contract carries a top-level
// `pagination` object built from Metadata alongside its existing pagination
// fields (limit, offset, truncated, next_cursor, next_offset) so existing
// callers remain wire-compatible while clients and agents get a uniform
// pagination shape.
//
// Invariants enforced by all constructors:
//   - total_count is always an integer >= returned (never negative, and never
//     reporting page length as exact when the result is truncated).
//   - total_count_accuracy is one of exact, lower_bound, or estimate.
//   - total_pages is ceil(total_count / limit) when limit > 0 and
//     total_count > 0, and 0 when empty (total_count == 0) or limit <= 0.
//   - current_page is offset/limit + 1 for offset pagination (when limit > 0),
//     1 for the first page of cursor pagination (no cursor supplied), and 0
//     when a cursor was supplied and the page index is unknown.
//   - next_args is emitted if and only if has_more is true and non-empty,
//     advancing continuation arguments are available (offset constructors omit
//     next_args when returned == 0).
//   - OffsetPageLowerBound serves routes whose offset counts a different
//     unit than the returned items; its total_count never adds the offset.
//   - Metadata.WithMinTotalCount raises total_count to a caller-known floor
//     while recomputing total_pages so page counts never go stale after budget
//     trimming or capped in-memory merges.
//   - RelationshipEdgeCursor, EncodeRelationshipEdgeCursor, and
//     DecodeRelationshipEdgeCursor encode and strictly validate opaque
//     base64url JSON keyset tokens for POST /api/v0/relationships/edges.
package pagination
