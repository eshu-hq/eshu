// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11228 backstop exit signal: a parked wait claimed at the 10-minute backstop with its wait row still present counts outcome=backstop by failure_class and the class's registered wake_site, through Claim and ClaimBatch; a row woken on one key with a sibling wait row left, and a row whose wait row is gone, do not; disposable database per subtest; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// fallbackResolvedMetric is the #11228 counter of waits a fallback (the
// audit or the backstop) resolved instead of a wake.
const fallbackResolvedMetric = "eshu_dp_reducer_waiting_fallback_resolved_total"

// backstopClaimFixture is one parked generation_active waiter on its own
// disposable database.
type backstopClaimFixture struct {
	base  *sql.DB
	clock time.Time
	id    string
	queue ReducerQueue
}

// newParkedWaiter seeds a pending generation, claims one reducer row on it,
// and parks it through the production Fail.
func newParkedWaiter(t *testing.T, ctx context.Context, scopeID string) *backstopClaimFixture {
	t.Helper()
	base, _ := openWaitingDB(t, ctx)
	f := &backstopClaimFixture{base: base, clock: time.Now().UTC().Truncate(time.Second), id: scopeID + "-waiter"}
	seedWaitingScope(t, ctx, base, scopeID, scopeID+"-g0", scopeID+"-g1", f.clock)
	addOwnGateItem(t, ctx, base, f.id, scopeID, scopeID+"-g1", reducer.DomainDeployableUnitCorrelation, f.clock)
	f.queue = newOwnGateQueue(base, &f.clock, reducer.DomainDeployableUnitCorrelation)
	intent, ok, err := f.queue.Claim(ctx)
	if err != nil || !ok || intent.IntentID != f.id {
		t.Fatalf("claim waiter: intent=%q ok=%v err=%v", intent.IntentID, ok, err)
	}
	if err := f.queue.Fail(ctx, intent, notYetActive(scopeID, scopeID+"-g1")); err != nil {
		t.Fatalf("park waiter: %v", err)
	}
	if got := readWaitingRow(t, ctx, base, f.id); got.waitRows != 1 || got.status != "retrying" {
		t.Fatalf("parked waiter = %+v, want retrying with one wait row", got)
	}
	return f
}

// claimWith claims through Claim or ClaimBatch on a queue wired to
// instruments, and returns the claimed ids.
func (f *backstopClaimFixture) claimWith(t *testing.T, ctx context.Context, batch bool, instruments *telemetry.Instruments) []string {
	t.Helper()
	queue := f.queue
	queue.Instruments = instruments
	if batch {
		intents, err := queue.ClaimBatch(ctx, 4)
		if err != nil {
			t.Fatalf("ClaimBatch() error = %v", err)
		}
		ids := make([]string, 0, len(intents))
		for _, intent := range intents {
			ids = append(ids, intent.IntentID)
		}
		return ids
	}
	intent, ok, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if !ok {
		return nil
	}
	return []string{intent.IntentID}
}

// backstopCountFor reads the backstop outcome for one failure_class and
// wake_site pair.
func backstopCountFor(t *testing.T, reader interface {
	Collect(context.Context, *metricdata.ResourceMetrics) error
}, failureClass, wakeSite string,
) int64 {
	t.Helper()
	rm := collectAckParkMetrics(t, reader)
	return counterWithLabels(rm, fallbackResolvedMetric, map[string]string{
		"failure_class":                          failureClass,
		telemetry.MetricDimensionWaitingWakeSite: wakeSite,
		"outcome":                                "backstop",
	})
}

// backstopCount reads the backstop outcome for the generation_active class
// on its registered in_tx wake site.
func backstopCount(t *testing.T, reader interface {
	Collect(context.Context, *metricdata.ResourceMetrics) error
},
) int64 {
	t.Helper()
	return backstopCountFor(t, reader,
		reducercontract.GenerationActivationNotReadyFailureClass, WaitingWakeSiteInTx)
}

// newParkedAuditWaiter seeds a scope and parks one shared_edge_target_not_ready
// (WaitingWakeSiteAudit) waiter through production Claim/Fail.
func newParkedAuditWaiter(t *testing.T, ctx context.Context, scopeID string) *backstopClaimFixture {
	t.Helper()
	base, _ := openWaitingDB(t, ctx)
	f := &backstopClaimFixture{base: base, clock: time.Now().UTC().Truncate(time.Second), id: scopeID + "-waiter"}
	seedWaitingScope(t, ctx, base, scopeID, scopeID+"-g0", scopeID+"-g1", f.clock)
	addOwnGateItem(t, ctx, base, f.id, scopeID, scopeID+"-g1", reducer.DomainDeployableUnitCorrelation, f.clock)
	f.queue = newOwnGateQueue(base, &f.clock, reducer.DomainDeployableUnitCorrelation)
	f.queue.JitterFraction = 0
	return f
}

// TestWaitingBackstopClaimCounterLive pins the second exit of ruling
// decision 4: a wait the backstop released (claimed with its wait row still
// present, never woken) is counted outcome=backstop, distinct from the
// audit's reopened and reconciled exits. A row reopened by a wake on one key
// while a sibling wait row survives is not a backstop exit, nor is a row
// whose wait row is already gone.
func TestWaitingBackstopClaimCounterLive(t *testing.T) {
	ctx := context.Background()
	for _, batch := range []bool{false, true} {
		name := "claim"
		if batch {
			name = "claim_batch"
		}
		t.Run(name+"/backstop_with_wait_row", func(t *testing.T) {
			f := newParkedWaiter(t, ctx, "backstop-hit-"+name)
			f.clock = f.clock.Add(WaitingBackstopDelay + time.Second)
			instruments, reader := newEnqueueInstruments(t)
			if ids := f.claimWith(t, ctx, batch, instruments); len(ids) != 1 || ids[0] != f.id {
				t.Fatalf("claimed %v at the backstop, want [%s]", ids, f.id)
			}
			if got := backstopCount(t, reader); got != 1 {
				t.Fatalf("backstop count = %d, want 1: the row was claimed at the backstop with its wait row present", got)
			}
		})
		t.Run(name+"/woken_sibling_wait_row_left", func(t *testing.T) {
			f := newParkedWaiter(t, ctx, "backstop-sib-"+name)
			// A second wait row on another key, as a multi-key wait leaves
			// behind when one key's provider wakes it.
			if _, err := f.base.ExecContext(ctx, `
INSERT INTO reducer_waiting_items (work_item_id, waits_for_kind, waits_for_key, scope_id, generation_id,
    domain, failure_class, first_deferred_at, updated_at)
SELECT work_item_id, waits_for_kind, $2::jsonb, scope_id, generation_id, domain, failure_class,
    first_deferred_at, updated_at
FROM reducer_waiting_items WHERE work_item_id = $1`,
				f.id, WaitingScopeGenerationKey("backstop-sib-"+name, "other")); err != nil {
				t.Fatalf("plant sibling wait row: %v", err)
			}
			key := WaitingScopeGenerationKey("backstop-sib-"+name, "backstop-sib-"+name+"-g1")
			if _, _, err := WakeWaitingByKey(ctx, pgshared.SQLDB{DB: f.base}, nil, WaitingWakeSiteInTx,
				WaitingKindGenerationActive, key, f.clock); err != nil {
				t.Fatalf("wake one key: %v", err)
			}
			if got := readWaitingRow(t, ctx, f.base, f.id); got.waitRows != 1 {
				t.Fatalf("wait rows after one key's wake = %d, want the sibling left", got.waitRows)
			}
			instruments, reader := newEnqueueInstruments(t)
			if ids := f.claimWith(t, ctx, batch, instruments); len(ids) != 1 || ids[0] != f.id {
				t.Fatalf("claimed %v after the wake, want [%s]", ids, f.id)
			}
			if got := backstopCount(t, reader); got != 0 {
				t.Fatalf("backstop count = %d, want 0: a wake reopened the row", got)
			}
		})
		t.Run(name+"/backstop_without_wait_row", func(t *testing.T) {
			f := newParkedWaiter(t, ctx, "backstop-gone-"+name)
			if _, err := f.base.ExecContext(ctx,
				`DELETE FROM reducer_waiting_items WHERE work_item_id = $1`, f.id); err != nil {
				t.Fatalf("drop wait row: %v", err)
			}
			f.clock = f.clock.Add(WaitingBackstopDelay + time.Second)
			instruments, reader := newEnqueueInstruments(t)
			if ids := f.claimWith(t, ctx, batch, instruments); len(ids) != 1 || ids[0] != f.id {
				t.Fatalf("claimed %v at the backstop, want [%s]", ids, f.id)
			}
			if got := backstopCount(t, reader); got != 0 {
				t.Fatalf("backstop count = %d, want 0: no wait row was present at the claim", got)
			}
		})
		t.Run(name+"/audit_early_backoff_not_counted_until_10m_cap", func(t *testing.T) {
			f := newParkedAuditWaiter(t, ctx, "backstop-audit-"+name)
			cause := sharedEdgeTargetMissCause(t)
			instruments, reader := newEnqueueInstruments(t)
			earlyDelays := []time.Duration{
				2 * time.Second, 4 * time.Second, 8 * time.Second,
				16 * time.Second, 32 * time.Second, 64 * time.Second,
				128 * time.Second, 256 * time.Second, 512 * time.Second,
			}
			claimIntent := func(step string) reducercontract.Intent {
				t.Helper()
				q := f.queue
				q.Instruments = instruments
				if batch {
					intents, err := q.ClaimBatch(ctx, 4)
					if err != nil || len(intents) != 1 || intents[0].IntentID != f.id {
						t.Fatalf("%s ClaimBatch: intents=%v err=%v", step, intents, err)
					}
					return intents[0]
				}
				intent, ok, err := q.Claim(ctx)
				if err != nil || !ok || intent.IntentID != f.id {
					t.Fatalf("%s Claim: intent=%q ok=%v err=%v", step, intent.IntentID, ok, err)
				}
				return intent
			}
			// Initial claim + 9 early escalating deferrals (2s..512s) and their
			// subsequent re-claims must NEVER increment outcome="backstop".
			intent := claimIntent("initial")
			for i, delay := range earlyDelays {
				if err := f.queue.Fail(ctx, intent, cause); err != nil {
					t.Fatalf("deferral %d Fail() error = %v", i+1, err)
				}
				if got := readWaitingRow(t, ctx, f.base, f.id); got.waitRows != 1 {
					t.Fatalf("deferral %d wait rows = %d, want 1", i+1, got.waitRows)
				}
				f.clock = f.clock.Add(delay + time.Second)
				intent = claimIntent("early-reclaim")
				if got := backstopCountFor(t, reader, workload.SharedEdgeTargetNotReadyFailureClass, WaitingWakeSiteAudit); got != 0 {
					t.Fatalf("after early deferral %d (%v): backstop count = %d, want 0", i+1, delay, got)
				}
			}
			// 10th deferral reaches WaitingBackstopDelay (10m); claiming it with
			// its wait row intact MUST count outcome="backstop" == 1.
			if err := f.queue.Fail(ctx, intent, cause); err != nil {
				t.Fatalf("10th deferral Fail() error = %v", err)
			}
			f.clock = f.clock.Add(WaitingBackstopDelay + time.Second)
			_ = claimIntent("capped-reclaim")
			if got := backstopCountFor(t, reader, workload.SharedEdgeTargetNotReadyFailureClass, WaitingWakeSiteAudit); got != 1 {
				t.Fatalf("after 10m-capped deferral: backstop count = %d, want 1", got)
			}
		})
		t.Run(name+"/audit_legacy_markerless_counts_backstop", func(t *testing.T) {
			f := newParkedAuditWaiter(t, ctx, "backstop-audit-legacy-"+name)
			intent, ok, err := f.queue.Claim(ctx)
			if err != nil || !ok || intent.IntentID != f.id {
				t.Fatalf("initial claim: intent=%q ok=%v err=%v", intent.IntentID, ok, err)
			}
			if err := f.queue.Fail(ctx, intent, sharedEdgeTargetMissCause(t)); err != nil {
				t.Fatalf("park audit waiter: %v", err)
			}
			// Simulate a pre-upgrade binary that parked on the 10m backstop
			// without writing an audit-wait-deferral marker.
			if _, err := f.base.ExecContext(ctx, `
UPDATE fact_work_items
SET failure_details = 'legacy pre-upgrade missing target',
    visible_at = $2
WHERE work_item_id = $1`, f.id, f.clock.Add(WaitingBackstopDelay)); err != nil {
				t.Fatalf("rewrite legacy audit row: %v", err)
			}
			f.clock = f.clock.Add(WaitingBackstopDelay + time.Second)
			instruments, reader := newEnqueueInstruments(t)
			if ids := f.claimWith(t, ctx, batch, instruments); len(ids) != 1 || ids[0] != f.id {
				t.Fatalf("claimed %v for legacy audit waiter, want [%s]", ids, f.id)
			}
			if got := backstopCountFor(t, reader, workload.SharedEdgeTargetNotReadyFailureClass, WaitingWakeSiteAudit); got != 1 {
				t.Fatalf("legacy markerless audit backstop count = %d, want 1", got)
			}
		})
	}
}
