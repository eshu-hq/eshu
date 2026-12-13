// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package paging splits an MCP tools/list result into bounded pages.
//
// A page holds at most MaxTools definitions and its serialized result stays
// within MaxBytes, except that a page always holds at least one definition so
// a walk makes progress. Pages keep the input order, and following NextCursor
// from the first page returns every definition once. The cursor is opaque to
// clients; a cursor this package did not issue for the list fails with
// ErrInvalidCursor. The cursor records a position only, so it is valid for the
// list it was issued from and not across a changed registry or surface.
//
// Trimmed rebuilds the canonical pagination block of a tool reply that the
// MCP response budget cut to a prefix of its rows, so the block's next_args
// resumes at the first dropped row instead of the handler's continuation.
package paging
