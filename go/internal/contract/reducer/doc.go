// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reducer holds the Layer 0 reducer work-source, batch-ack error,
// ECS binding census, repo-dependency projection gate, workload replay, and
// readiness failure-class contracts shared by storage adapters and
// go/internal/reducer, plus the reducer-plugin grant contract (ReducerGrant,
// ReducerSurfaceQuery, GrantReason, and the pure ClassifyReducerSurface
// classifier) that the extension host evaluates without importing workflow
// state.
package reducer
