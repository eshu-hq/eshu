// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"sync/atomic"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The waiting-wake requeue counter (#11615, #11624) counts rows that left the
// waiting set-aside, and its contract says a rolled-back transaction must not
// count. A wake runs inside several caller-owned transactions (the projector
// Ack, the relationship activation, the winners watermark tick, the backfill
// readiness publish), so the wake itself cannot know when its transaction
// commits. The transaction owner opens a deferral with DeferWakeRequeues,
// runs its wakes on the returned context, and calls Flush only after Commit
// succeeds; a rollback drops the deferral and the counter never moves.
//
// A wake on a context with no deferral is an autocommit statement and emits
// at once. The sibling outcome counter (eshu_dp_reducer_waiting_wake_total)
// is deliberately not deferred: it counts statements, so it still records a
// wake whose transaction later rolled back, and the two counters diverge by
// exactly the rolled-back wakes.
//
// The deferral lives in this leaf (Wave 1A-L3, #13538) because both sides of
// the supply <-> queue boundary use it: the queue-side wakes record into it
// and the root-side transaction owners (winners saves, relationship
// activation, phase-state saves) open and flush it. Keeping it in either
// package would force the other to import it and close the cycle the split
// breaks.

type deferredWakeRequeuesKey struct{}

// DeferredWakeRequeues accumulates the reopened-row count of one
// transaction's wakes until its owner reports the commit. It is safe for
// concurrent use.
type DeferredWakeRequeues struct {
	pending atomic.Int64
}

// DeferWakeRequeues opens a deferral for one transaction and returns the
// context its wakes must run on.
func DeferWakeRequeues(ctx context.Context) (context.Context, *DeferredWakeRequeues) {
	deferred := &DeferredWakeRequeues{}
	return WithDeferredWakeRequeues(ctx, deferred), deferred
}

// WithDeferredWakeRequeues attaches an existing deferral to ctx.
func WithDeferredWakeRequeues(ctx context.Context, deferred *DeferredWakeRequeues) context.Context {
	return context.WithValue(ctx, deferredWakeRequeuesKey{}, deferred)
}

// Flush emits the accumulated count and resets it, so a second flush is a
// no-op. Call it only after the owning transaction committed.
func (d *DeferredWakeRequeues) Flush(ctx context.Context, instruments *telemetry.Instruments) {
	if d == nil {
		return
	}
	EmitWaitingWakeRequeue(ctx, instruments, d.pending.Swap(0))
}

// RecordWaitingWakeRequeue counts the rows one wake statement reopened: it
// joins the transaction's deferral when ctx carries one and emits at once
// otherwise (the statement was its own commit).
func RecordWaitingWakeRequeue(ctx context.Context, instruments *telemetry.Instruments, reopened int64) {
	if reopened <= 0 {
		return
	}
	if deferred, ok := ctx.Value(deferredWakeRequeuesKey{}).(*DeferredWakeRequeues); ok && deferred != nil {
		deferred.pending.Add(reopened)
		return
	}
	EmitWaitingWakeRequeue(ctx, instruments, reopened)
}

// EmitWaitingWakeRequeue records reopened rows on the requeue counter under
// the waiting_wake reason. It is the single writer of that counter for the
// waiting wakes and must run only for committed rows: autocommit wakes call
// it through RecordWaitingWakeRequeue, transaction owners through
// DeferredWakeRequeues.Flush after Commit.
func EmitWaitingWakeRequeue(ctx context.Context, instruments *telemetry.Instruments, reopened int64) {
	telemetry.RecordReducerRequeue(ctx, instruments, telemetry.RequeueReasonWaitingWake, reopened)
}
