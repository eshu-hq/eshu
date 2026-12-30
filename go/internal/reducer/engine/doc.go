// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package engine owns the reducer execution loop, runtime dispatch, work-queue
// claiming, lease heartbeating, handler timeout bounding, batch prefetch/ack
// orchestration, side-runner supervision, cross-scope completion coordination,
// and reducer observability contracts.
//
// Callers wire domain handlers into [Runtime] via [NewRuntime] or
// [NewDefaultRuntime] and run the claim/execute/ack worker loop through
// [Service]. Domain-family materializers and shared leaves never import this
// package; dependencies point strictly downward from engine into contract,
// registry, facts, intents, maintenance, and domain packages.
package engine
