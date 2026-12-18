// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package page cuts an over-budget, offset- or keyset-paged MCP response to the
// largest run of whole rows that fits the response byte budget, and annotates
// truncated responses with narrowing hints.
//
// A cut must never lose a row. Collection accepts a generic response only when
// its pagination is offset based and exactly one array of objects is provably
// the one the offset addresses, and the caller must separately prove that the
// tool forwards offset to its route. Keyset-paged tools (such as
// list_cloud_resources) pass a KeysetCursor callback that re-mints
// next_cursor and pagination.next_args from the last retained row (failing
// closed when no valid cursor can be minted). Trim never splits a row and never
// mutates its input.
package page
