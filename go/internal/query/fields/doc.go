// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fields implements sparse-fieldset projection for Eshu query
// responses: the ?fields= HTTP query parameter and the MCP fields argument
// share it.
//
// A field is a dot path of at most MaxDepth segments made of letters, digits,
// underscores, and hyphens. Projection applies to each item of a response's
// collections, including lists inside a buckets object, keeps every other
// top-level key, and never removes pagination, truncation, or cursor metadata,
// nor the row markers the MCP response budget reads. A response with no rows,
// or whose requested roots all name present top-level keys and no row field, is
// projected at the top level instead, keeping empty collections, and is
// returned unchanged when nothing there matches. A requested path that matches
// nothing is omitted, not rejected.
//
// The package is pure: it never mutates its input and depends on no other Eshu
// package, so both the HTTP response writer and the MCP dispatcher can import
// it.
package fields
