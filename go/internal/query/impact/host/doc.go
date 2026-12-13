// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package host implements the graph-only host blast-radius triage dossier
// handler for POST /api/v0/impact/host-blast-radius. Every top-level section
// list is paged by the same offset (0..MaxOffset) and limit window, with
// next_offset and the canonical pagination block continuing it.
package host
