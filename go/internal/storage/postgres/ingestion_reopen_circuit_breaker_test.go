// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// TestReopenCircuitBreakerParksMassMissPass pins the storm bound under the
// #11728 wave. Storm shape (eshu QA, Nov 27): a 96%-miss pass would reopen
// the whole succeeded floor pool in one pass. The wave admits only half the
// pool (budget = floor(0.5 x 50) - 0 in flight = 25) and defers the other 23
// wanted rows into the durable owed set in the same transaction, with one
// alertable log line. (Before #11728 the breaker parked all 48 and wrote
// nothing durable, which dropped the replay; see
// TestMaintenanceReopenBreakerParkedRowsReopenOnNextPass.)
//
// Not parallel, and neither are its subtests: each subtest captures the
// process-global standard logger to assert the park line. A parallel parent
// ran those captures alongside every other parallel test in the package, whose
// log.Printf calls then raced the capture read (#11754).
func TestReopenCircuitBreakerParksMassMissPass(t *testing.T) {
	// 50 succeeded candidates, one partition each; the skip-set covers 2:
	// a 96% miss.
	items := make([][3]string, 0, 50)
	skipped := map[backfill.ScopeGenerationPartition]struct{}{}
	for i := 0; i < 50; i++ {
		suffix := string(rune('a'+i/26)) + string(rune('0'+i%26))
		items = append(items, [3]string{"wi-mass-" + suffix, "scope-" + suffix, "gen-" + suffix})
		if i < 2 {
			skipped[backfill.ScopeGenerationPartition{ScopeID: "scope-" + suffix, GenerationID: "gen-" + suffix}] = struct{}{}
		}
	}

	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		t.Run(domain, func(t *testing.T) {
			buf := logging.CaptureStandardLogger(t)

			recorder, tracer := recordingTracer()
			tx := &fakeTx{queryResponses: []queueFakeRows{reopenListingRows(items...)}}
			store := NewIngestionStore(tx)
			var err error
			if domain == "deployment_mapping" {
				_, err = store.reopenDeploymentMappingWorkItemsWithSkipSet(context.Background(), tracer, nil, skipped)
			} else {
				_, err = store.reopenCodeImportRepoEdgeWorkItemsWithSkipSet(context.Background(), tracer, nil, skipped)
			}
			if err != nil {
				t.Fatalf("reopen error = %v, want nil", err)
			}
			reopenExecs, reopenedItems, inserts, notifies := 0, 0, 0, 0
			for _, exec := range tx.execs {
				switch {
				case exec.query == insertMaintenanceReopenOwedQuery:
					inserts++
					if got := len(exec.args[1].([]string)); got != 23 {
						t.Fatalf("owed insert partitions = %d, want 23", got)
					}
				case exec.query == deleteMaintenanceReopenOwedQuery:
					t.Fatalf("unexpected owed delete on an empty owed set")
				case strings.Contains(exec.query, "pg_notify"):
					notifies++
				default:
					reopenExecs++
					reopenedItems += len(exec.args[1].(array.StringArray))
				}
			}
			if reopenExecs != 1 || reopenedItems != 25 || inserts != 1 || notifies != 1 {
				t.Fatalf("reopen execs=%d items=%d, owed inserts=%d, notifies=%d, want 1 batch of 25, 1, and 1 coalesced notify", reopenExecs, reopenedItems, inserts, notifies)
			}
			got := singleReopenSpan(t, recorder)
			if got.ints["reopened"] != 25 {
				t.Fatalf("reopen span reopened = %d, want 25", got.ints["reopened"])
			}
			if got.ints["parked_by_breaker"] != 23 {
				t.Fatalf("reopen span parked_by_breaker = %d, want 23", got.ints["parked_by_breaker"])
			}
			output := buf.String()
			if !strings.Contains(output, "maintenance_reopen_circuit_breaker_open") ||
				!strings.Contains(output, "domain="+domain) ||
				!strings.Contains(output, "admitted=25 budget=25 inflight=0 owed_total=23") {
				t.Fatalf("missing storm-bound line for domain %s\noutput:\n%s", domain, output)
			}
		})
	}
}

// TestReopenCircuitBreakerLetsSmallPoolsThrough pins the breaker's floor:
// below the minimum candidate pool a total miss still reopens (tiny corpora
// and one-shot passes must not stall on the breaker).
func TestReopenCircuitBreakerLetsSmallPoolsThrough(t *testing.T) {
	t.Parallel()

	items := reopenListingRows(
		[3]string{"wi-1", "scope-a", "gen-a"},
		[3]string{"wi-2", "scope-b", "gen-b"},
		[3]string{"wi-3", "scope-c", "gen-c"},
	)
	// Empty but non-nil: the gate ran and found zero redundant partitions.
	skipped := map[backfill.ScopeGenerationPartition]struct{}{}

	recorder, tracer := recordingTracer()
	tx := &fakeTx{queryResponses: []queueFakeRows{items}}
	store := NewIngestionStore(tx)
	if _, err := store.reopenDeploymentMappingWorkItemsWithSkipSet(context.Background(), tracer, nil, skipped); err != nil {
		t.Fatalf("reopen error = %v, want nil", err)
	}
	if reopenExecs, reopenedItems, notifies := countReopenAndNotifyExecs(tx.execs); reopenExecs != 1 || reopenedItems != 3 || notifies != 1 {
		t.Fatalf("reopen execs=%d items=%d, notifies=%d, want 1 batch of 3, 1 (small pools bypass the breaker)", reopenExecs, reopenedItems, notifies)
	}
	got := singleReopenSpan(t, recorder)
	if got.ints["reopened"] != 3 {
		t.Fatalf("reopen span reopened = %d, want 3", got.ints["reopened"])
	}
}

// TestReopenCircuitBreakerExemptsStandaloneNilSkipSet pins the bootstrap
// contract: a nil skip-set is an explicit standalone one-shot with no
// periodic loop behind it, so the breaker never applies there, however
// large the pool.
func TestReopenCircuitBreakerExemptsStandaloneNilSkipSet(t *testing.T) {
	t.Parallel()

	items := make([][3]string, 0, 50)
	for i := 0; i < 50; i++ {
		items = append(items, [3]string{"wi-standalone", "scope-s", "gen-s"})
	}
	// Distinct work item ids: the reopen loop issues one exec per row.
	for i := range items {
		items[i][0] = "wi-standalone-" + string(rune('a'+i/26)) + string(rune('0'+i%26))
	}

	tx := &fakeTx{queryResponses: []queueFakeRows{reopenListingRows(items...)}}
	store := NewIngestionStore(tx)
	if _, err := store.reopenDeploymentMappingWorkItemsWithSkipSet(context.Background(), nil, nil, nil); err != nil {
		t.Fatalf("reopen error = %v, want nil", err)
	}
	if reopenExecs, reopenedItems, notifies := countReopenAndNotifyExecs(tx.execs); reopenExecs != 1 || reopenedItems != 50 || notifies != 1 {
		t.Fatalf("reopen execs=%d items=%d, notifies=%d, want 1 batch of 50, 1 (nil skip-set reopens unconditionally)", reopenExecs, reopenedItems, notifies)
	}
}

func countReopenAndNotifyExecs(execs []fakeExecCall) (reopenExecs, reopenedItems, notifies int) {
	for _, exec := range execs {
		switch {
		case strings.Contains(exec.query, "pg_notify"):
			notifies++
		case strings.Contains(exec.query, "UPDATE fact_work_items"):
			reopenExecs++
			switch v := exec.args[1].(type) {
			case array.StringArray:
				reopenedItems += len(v)
			case string:
				reopenedItems++
			}
		}
	}
	return reopenExecs, reopenedItems, notifies
}

// TestPlanMaintenanceReopenWaveBudget pins the wave boundary: below the
// minimum pool everything is admitted; at or above it the budget is
// floor(0.5 x pool) minus reopen-attributable in flight, never negative.
func TestPlanMaintenanceReopenWaveBudget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		listed     int
		inflight   int
		wantBudget int
		wantAdmit  int
	}{
		{"empty_pool", 0, 0, -1, 0},
		{"below_min_pool_total_miss", maintenanceReopenBreakerMinCandidates - 1, 0, -1, maintenanceReopenBreakerMinCandidates - 1},
		{"at_min_pool_total_miss", maintenanceReopenBreakerMinCandidates, 0, 10, 10},
		{"inflight_lifts_pool_over_min", 15, 5, 5, 5},
		{"inflight_exhausts_budget", 30, 20, 5, 5},
		{"inflight_over_half", 10, 40, 0, 0},
		{"large_pool_96pct_miss", 16844, 0, 8422, 8422},
	}
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			listed := wavePartitionItems(tc.listed)
			plan := planMaintenanceReopenWave(listed, listed, nil, tc.inflight, now)
			if plan.Budget != tc.wantBudget || len(plan.Admitted) != tc.wantAdmit {
				t.Fatalf("plan budget=%d admitted=%d, want %d and %d", plan.Budget, len(plan.Admitted), tc.wantBudget, tc.wantAdmit)
			}
			if got := len(plan.Admitted) + plan.Deferred; got != tc.listed {
				t.Fatalf("admitted+deferred = %d, want %d (no wanted item may be dropped)", got, tc.listed)
			}
			if len(plan.InsertOwed) != plan.Deferred {
				t.Fatalf("new owed partitions = %d, want %d", len(plan.InsertOwed), plan.Deferred)
			}
		})
	}
}
