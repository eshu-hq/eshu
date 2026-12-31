// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fenced defines the Layer 0 generation-aware write [Fence] contract
// shared across read-model and graph-projection contracts (#12769).
//
// A [Fence] orders competing writes for one entity or row key when lease
// fencing tokens restart at 1 in each new scope generation:
//
//   - Same GenerationID: the higher Token wins, then the later ObservedAt.
//   - Different GenerationID: the later ObservedAt wins, then the higher
//     Token, then the bytewise greater GenerationID (matching SQL COLLATE "C").
//
// Callers must compare fences with [Fence.After] and [Fence.Equal] rather than
// Go's == operator, which includes time.Time location and monotonic readings.
// An empty GenerationID means the write's own generation and is resolved via
// [Fence.OrGeneration] before binding or serializing with [Fence.Cells].
package fenced
