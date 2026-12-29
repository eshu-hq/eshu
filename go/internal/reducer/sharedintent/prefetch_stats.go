// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"

// PrefetchKind identifies which shared-projection prefetch recorded one
// observation. The values are the closed "kind" label set on the
// eshu_dp_shared_projection_prefetch_* instruments (#7724).
type PrefetchKind = contractintent.PrefetchKind

const (
	// PrefetchKindAcceptance is the accepted-generation prefetch over
	// shared_projection_acceptance.
	PrefetchKindAcceptance = contractintent.PrefetchKindAcceptance
	// PrefetchKindReadiness is the graph-projection-phase readiness
	// prefetch over graph_projection_phase_state, including the #7121
	// drain re-read, which is a readiness read served fresh.
	PrefetchKindReadiness = contractintent.PrefetchKindReadiness
)

// PrefetchKindStats accumulates one prefetch kind's query behavior over a
// single SelectPartitionBatch call: every widen round, plus the #7121
// drain re-read for readiness.
type PrefetchKindStats = contractintent.PrefetchKindStats

// PrefetchStats accumulates one SelectPartitionBatch call's prefetch
// behavior for operator telemetry (#7724).
//
// Single-goroutine ownership: the selection call that creates the instance
// is its only writer. Prefetch closures run synchronously inside that
// selection, and concurrent runner workers each own a separate selection,
// so no mutex guards these counters. Do not share one instance across
// goroutines.
type PrefetchStats = contractintent.PrefetchStats

// ContextWithPrefetchStats returns a context that carries stats for
// RecordPrefetch. A nil stats is stored as-is and records as a no-op.
var ContextWithPrefetchStats = contractintent.ContextWithPrefetchStats

// PrefetchStatsFrom returns the *PrefetchStats carried by ctx, or nil when
// the caller attached none (for example direct prefetch users outside
// SelectPartitionBatch).
var PrefetchStatsFrom = contractintent.PrefetchStatsFrom

// RecordPrefetch adds one prefetch call's observation to the stats carried
// by ctx. It is a no-op when ctx carries none, so storage prefetches keep
// their behavior for direct callers that attach no recorder.
var RecordPrefetch = contractintent.RecordPrefetch
