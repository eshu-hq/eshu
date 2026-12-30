// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	// TestRecordBackstopClaimsProbesOnlyRowsPastTheirReopen pins the #11228
	// candidate filter on a recording database: a parked-class row whose
	// visible_at equals its reopened_at (every wake that stamps both columns with
	// the wake time) sends no probe, and a row whose visible_at is past its
	// reopened_at (a backstop release, or the winners wake, which stamps
	// reopened_at with the covering watermark) sends exactly one primary-key
	// probe on reducer_waiting_items.
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
)

func TestRecordBackstopClaimsProbesOnlyRowsPastTheirReopen(t *testing.T) {
	t.Parallel()

	wakeTime := time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC)
	parked := &reducercontract.FailureRecord{FailureClass: reducercontract.GenerationActivationNotReadyFailureClass}

	cases := []struct {
		name       string
		intent     reducercontract.Intent
		wantProbes int
	}{
		{
			name: "woken row with both stamps at the wake time sends no statement",
			intent: reducercontract.Intent{
				IntentID: "woken", Failure: parked,
				AvailableAt: wakeTime, CycleStartedAt: wakeTime,
			},
			wantProbes: 0,
		},
		{
			name: "winners-shaped row with visible_at past the covering watermark sends one probe",
			intent: reducercontract.Intent{
				IntentID: "winners", Failure: parked,
				AvailableAt: wakeTime, CycleStartedAt: wakeTime.Add(-time.Minute),
			},
			wantProbes: 1,
		},
		{
			name: "backstop-released row sends one probe",
			intent: reducercontract.Intent{
				IntentID: "backstop", Failure: parked,
				AvailableAt: wakeTime.Add(WaitingBackstopDelay), CycleStartedAt: wakeTime,
			},
			wantProbes: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			instruments, err := telemetry.NewInstruments(
				sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader())).Meter("backstop-candidates"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}
			database := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
			queue := ReducerQueue{database: database, Instruments: instruments}

			queue.recordBackstopClaims(context.Background(), []reducercontract.Intent{tc.intent})

			if got := len(database.queries); got != tc.wantProbes {
				t.Fatalf("probe statements = %d, want %d: %+v", got, tc.wantProbes, database.queries)
			}
			if tc.wantProbes == 1 {
				if got := database.queries[0].query; got != selectBackstopClaimWaitRowsQuery {
					t.Fatalf("probe query = %q, want the reducer_waiting_items primary-key probe", got)
				}
			}
		})
	}
}

// TestRecordBackstopClaimsAuditBackoffFilter pins the #11104 boundary on
// backstopClaimCandidates and recordBackstopClaims:
//   - WaitingWakeSiteAudit intents on early escalating deferrals (deferrals
//     1..9, base delay < WaitingBackstopDelay) are NOT backstop candidates:
//     0 SQL probes and outcome="backstop" == 0.
//   - WaitingWakeSiteAudit intents at or past the 10-minute cap (deferrals >=
//     10) and legacy pre-upgrade markerless audit intents (deferrals == 0) ARE
//     backstop candidates: 1 SQL probe and outcome="backstop" == 1.
//   - Non-audit wake sites (in_tx, completion_event) remain unchanged.
func TestRecordBackstopClaimsAuditBackoffFilter(t *testing.T) {
	t.Parallel()

	cycleStart := time.Date(2026, time.November, 29, 15, 0, 0, 0, time.UTC)
	cycleStamp := cycleStart.UTC().Format(time.RFC3339Nano)
	marker := func(deferrals int) string {
		return fmt.Sprintf("missing target\n%s%d cycle-started-at=%s",
			auditWaitDeferralMarkerPrefix, deferrals, cycleStamp)
	}

	type testCase struct {
		name         string
		intent       reducercontract.Intent
		wantWakeSite string
		wantProbes   int
		wantBackstop int64
	}

	cases := make([]testCase, 0, 18)
	// Steps 1..9: base delay is 2s..512s (< 10m WaitingBackstopDelay).
	for deferrals := 1; deferrals <= 9; deferrals++ {
		delay := queuestore.ComputeRetryDelay(WaitingAuditInitialBackoff, WaitingBackstopDelay, 0, deferrals-1, nil)
		cases = append(cases, testCase{
			name: fmt.Sprintf("audit_early_deferral_%d_delay_%s", deferrals, delay),
			intent: reducercontract.Intent{
				IntentID:       fmt.Sprintf("audit-early-%d", deferrals),
				AvailableAt:    cycleStart.Add(delay),
				CycleStartedAt: cycleStart,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      marker(deferrals),
				},
			},
			wantWakeSite: WaitingWakeSiteAudit,
			wantProbes:   0,
			wantBackstop: 0,
		})
	}
	// Steps >= 10: base delay reached WaitingBackstopDelay (10m).
	for _, deferrals := range []int{10, 11, 15} {
		cases = append(cases, testCase{
			name: fmt.Sprintf("audit_capped_deferral_%d", deferrals),
			intent: reducercontract.Intent{
				IntentID:       fmt.Sprintf("audit-capped-%d", deferrals),
				AvailableAt:    cycleStart.Add(WaitingBackstopDelay),
				CycleStartedAt: cycleStart,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      marker(deferrals),
				},
			},
			wantWakeSite: WaitingWakeSiteAudit,
			wantProbes:   1,
			wantBackstop: 1,
		})
	}
	// Legacy pre-upgrade markerless audit intent (deferrals == 0).
	cases = append(cases,
		testCase{
			name: "audit_legacy_markerless_is_backstop_candidate",
			intent: reducercontract.Intent{
				IntentID:       "audit-legacy",
				AvailableAt:    cycleStart.Add(WaitingBackstopDelay),
				CycleStartedAt: cycleStart,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      "legacy pre-upgrade failure details without marker",
				},
			},
			wantWakeSite: WaitingWakeSiteAudit,
			wantProbes:   1,
			wantBackstop: 1,
		},
		testCase{
			name: "audit_woken_equal_stamps_sends_no_probe",
			intent: reducercontract.Intent{
				IntentID:       "audit-woken",
				AvailableAt:    cycleStart,
				CycleStartedAt: cycleStart,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      marker(10),
				},
			},
			wantWakeSite: WaitingWakeSiteAudit,
			wantProbes:   0,
			wantBackstop: 0,
		},
		// Non-audit wake sites stay unchanged.
		testCase{
			name: "in_tx_wake_site_backstop_unchanged",
			intent: reducercontract.Intent{
				IntentID:       "in-tx-backstop",
				AvailableAt:    cycleStart.Add(WaitingBackstopDelay),
				CycleStartedAt: cycleStart,
				Failure: &reducercontract.FailureRecord{
					FailureClass: reducercontract.GenerationActivationNotReadyFailureClass,
					Details:      marker(1),
				},
			},
			wantWakeSite: WaitingWakeSiteInTx,
			wantProbes:   1,
			wantBackstop: 1,
		},
		testCase{
			name: "completion_event_wake_site_backstop_unchanged",
			intent: reducercontract.Intent{
				IntentID:       "completion-backstop",
				AvailableAt:    cycleStart.Add(WaitingBackstopDelay),
				CycleStartedAt: cycleStart,
				Failure: &reducercontract.FailureRecord{
					FailureClass: cloud.CloudAdmissionNotReadyFailureClass,
					Details:      marker(1),
				},
			},
			wantWakeSite: WaitingWakeSiteCompletion,
			wantProbes:   1,
			wantBackstop: 1,
		},
		testCase{
			name: "completion_event_woken_unchanged",
			intent: reducercontract.Intent{
				IntentID:       "completion-woken",
				AvailableAt:    cycleStart,
				CycleStartedAt: cycleStart,
				Failure: &reducercontract.FailureRecord{
					FailureClass: cloud.CloudAdmissionNotReadyFailureClass,
				},
			},
			wantWakeSite: WaitingWakeSiteCompletion,
			wantProbes:   0,
			wantBackstop: 0,
		},
	)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			candidates := backstopClaimCandidates([]reducercontract.Intent{tc.intent})
			if len(candidates) != tc.wantProbes {
				t.Fatalf("backstopClaimCandidates() len = %d, want %d", len(candidates), tc.wantProbes)
			}

			instruments, reader := newEnqueueInstruments(t)
			database := &fakeExecQueryer{
				queryResponses: []queueFakeRows{{rows: [][]any{{tc.intent.IntentID}}}},
			}
			queue := ReducerQueue{database: database, Instruments: instruments}
			queue.recordBackstopClaims(context.Background(), []reducercontract.Intent{tc.intent})

			if got := len(database.queries); got != tc.wantProbes {
				t.Fatalf("probe statements = %d, want %d", got, tc.wantProbes)
			}
			if tc.wantProbes == 1 && database.queries[0].query != selectBackstopClaimWaitRowsQuery {
				t.Fatalf("probe query = %q, want selectBackstopClaimWaitRowsQuery", database.queries[0].query)
			}
			rm := collectAckParkMetrics(t, reader)
			gotBackstop := counterWithLabels(rm, fallbackResolvedMetric, map[string]string{
				"failure_class":                          tc.intent.Failure.FailureClass,
				telemetry.MetricDimensionWaitingWakeSite: tc.wantWakeSite,
				"outcome":                                telemetry.WaitingResolvedOutcomeBackstop,
			})
			if gotBackstop != tc.wantBackstop {
				t.Fatalf("outcome=backstop count = %d, want %d", gotBackstop, tc.wantBackstop)
			}
		})
	}
}
