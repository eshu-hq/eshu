// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fields adapts the shared sparse-fieldset projection
// (internal/query/fields) to MCP tools: it advertises the fields argument on
// every tool input schema and splits it from a call's arguments before the
// arguments become an HTTP route.
//
// The package also owns the narrowing hint that truncated and budget-paged
// responses carry.
package fields
