// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package page cuts an over-budget, offset-paged MCP response to the largest
// run of whole rows that fits the response byte budget, and annotates
// truncated responses with narrowing hints.
//
// A cut must never lose a row. Collection therefore accepts a response only
// when its pagination is offset based and exactly one array of objects is
// provably the one the offset addresses. The caller must separately prove that
// the tool forwards offset to its route. Trim never splits a row and never
// mutates its input.
package page
