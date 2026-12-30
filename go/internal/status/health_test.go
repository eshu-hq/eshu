// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

func TestBuildReportClassifiesProgressingQueue(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeCounts: []shared.NamedCount{
				{Name: "active", Count: 3},
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 1},
				{Name: "completed", Count: 4},
			},
			Queue: status.QueueSnapshot{
				Total:                8,
				Outstanding:          4,
				Pending:              1,
				InFlight:             2,
				Retrying:             1,
				Succeeded:            4,
				OldestOutstandingAge: 2 * time.Minute,
			},
			StageCounts: []status.StageStatusCount{
				{Stage: "projector", Status: "running", Count: 1},
				{Stage: "projector", Status: "pending", Count: 1},
				{Stage: "reducer", Status: "claimed", Count: 1},
				{Stage: "reducer", Status: "retrying", Count: 1},
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "repository",
					Outstanding: 3,
					Retrying:    1,
					OldestAge:   2 * time.Minute,
				},
			},
			QueueBlockages: []queue.Blockage{
				{
					Stage:          "reducer",
					Domain:         "semantic_entity_materialization",
					ConflictDomain: "code_graph",
					ConflictKey:    "scope-1:gen-1:code",
					Blocked:        2,
					OldestAge:      75 * time.Second,
				},
			},
		},
		status.DefaultOptions(),
	)

	if report.Health.State != "progressing" {
		t.Fatalf("BuildReport().Health.State = %q, want %q", report.Health.State, "progressing")
	}
	if len(report.StageSummaries) != 2 {
		t.Fatalf("BuildReport().StageSummaries len = %d, want 2", len(report.StageSummaries))
	}
	if got := report.StageSummaries[0].Stage; got != "projector" {
		t.Fatalf("BuildReport().StageSummaries[0].Stage = %q, want %q", got, "projector")
	}
	if got := report.StageSummaries[0].Running; got != 1 {
		t.Fatalf("BuildReport().StageSummaries[0].Running = %d, want 1", got)
	}
	if got := report.StageSummaries[1].Claimed; got != 1 {
		t.Fatalf("BuildReport().StageSummaries[1].Claimed = %d, want 1", got)
	}
	if got, want := len(report.QueueBlockages), 1; got != want {
		t.Fatalf("BuildReport().QueueBlockages len = %d, want %d", got, want)
	}
	if got := report.QueueBlockages[0].ConflictKey; got != "scope-1:gen-1:code" {
		t.Fatalf("BuildReport().QueueBlockages[0].ConflictKey = %q, want conflict key", got)
	}
}

func TestBuildReportTreatsActiveAuthoritativeGenerationAsHealthyWhenQueueDrained(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  3,
				Changed: 0,
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 3},
				{Name: "completed", Count: 5},
			},
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
				Retrying:    0,
				Failed:      0,
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "healthy"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	if got, want := strings.Join(report.Health.Reasons, " "), "no outstanding queue backlog"; got != want {
		t.Fatalf("BuildReport().Health.Reasons = %q, want %q", got, want)
	}
}

func TestBuildReportTreatsSharedProjectionBacklogAsProgressing(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  1,
				Changed: 0,
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 1},
				{Name: "completed", Count: 1},
			},
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
				Retrying:    0,
				Failed:      0,
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "code_calls",
					Outstanding: 12,
					OldestAge:   45 * time.Second,
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "progressing"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if !strings.Contains(reasons, "shared projection") || !strings.Contains(reasons, "code_calls") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want shared projection code_calls reason", report.Health.Reasons)
	}
}

func TestBuildReportTreatsOldSharedProjectionBacklogAsStalled(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "code_calls",
					Outstanding: 7,
					OldestAge:   11 * time.Minute,
				},
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if got, want := report.Health.State, "stalled"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if !strings.Contains(reasons, "shared projection") || !strings.Contains(reasons, "11m0s") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want stalled shared projection reason", report.Health.Reasons)
	}
}

func TestBuildReportTreatsActiveOldSharedProjectionBacklogAsProgressing(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "code_calls",
					Outstanding: 622558,
					InFlight:    1,
					OldestAge:   12 * time.Minute,
				},
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if got, want := report.Health.State, "progressing"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if !strings.Contains(reasons, "shared projection") ||
		!strings.Contains(reasons, "code_calls") ||
		!strings.Contains(reasons, "in flight") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want active shared projection reason", report.Health.Reasons)
	}
}

func TestBuildReportTreatsInFlightOnlySharedProjectionAsHealthy(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:   "code_calls",
					InFlight: 1,
				},
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if got, want := report.Health.State, "healthy"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if reasons != "no outstanding queue backlog" {
		t.Fatalf("BuildReport().Health.Reasons = %v, want healthy queue-drained reason", report.Health.Reasons)
	}
}

func TestBuildReportTreatsCoordinatorReducerConvergenceAsProgressing(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 14, 15, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
				Retrying:    0,
				Failed:      0,
				DeadLetter:  0,
			},
			Coordinator: &status.CoordinatorSnapshot{
				RunStatusCounts: []shared.NamedCount{
					{Name: "complete", Count: 3},
					{Name: "reducer_converging", Count: 1},
				},
				CompletenessCounts: []shared.NamedCount{
					{Name: "pending", Count: 2},
					{Name: "ready", Count: 4},
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "progressing"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if !strings.Contains(reasons, "workflow coordinator") ||
		!strings.Contains(reasons, "reducer_converging=1") ||
		!strings.Contains(reasons, "pending completeness=2") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want workflow convergence detail", report.Health.Reasons)
	}
}

func TestBuildReportTreatsRecentProducerActivityAsProgressing(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 15, 29, 21, 0, time.UTC),
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 890},
				{Name: "pending", Count: 2},
			},
			Queue: status.QueueSnapshot{
				Total:                7530,
				Succeeded:            7508,
				Outstanding:          22,
				Pending:              22,
				InFlight:             0,
				OldestOutstandingAge: 12 * time.Minute,
			},
			Coordinator: &status.CoordinatorSnapshot{
				RunStatusCounts: []shared.NamedCount{
					{Name: "complete", Count: 3},
					{Name: "reducer_converging", Count: 1},
				},
				WorkItemStatusCounts: []shared.NamedCount{
					{Name: "completed", Count: 22},
				},
				CompletenessCounts: []shared.NamedCount{
					{Name: "pending", Count: 2},
				},
			},
			ProducerActivity: status.ProducerActivitySnapshot{
				HasActiveOrPendingGeneration: true,
				LatestGenerationAge:          15 * time.Second,
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if got, want := report.Health.State, "progressing"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if !strings.Contains(reasons, "recent producer activity") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want recent producer activity reason", report.Health.Reasons)
	}
}

func TestBuildReportDoesNotHideFailuresBehindRecentProducerActivity(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 15, 29, 21, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Total:                12,
				Succeeded:            6,
				Outstanding:          4,
				Pending:              4,
				DeadLetter:           2,
				OldestOutstandingAge: 12 * time.Minute,
			},
			ProducerActivity: status.ProducerActivitySnapshot{
				HasActiveOrPendingGeneration: true,
				LatestGenerationAge:          15 * time.Second,
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if got, want := report.Health.State, "degraded"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join(report.Health.Reasons, " "), "dead-lettered") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want dead-letter detail", report.Health.Reasons)
	}
}

func TestBuildReportTreatsCoordinatorFailureAsDegraded(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 14, 15, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
				Retrying:    0,
				Failed:      0,
				DeadLetter:  0,
			},
			Coordinator: &status.CoordinatorSnapshot{
				RunStatusCounts: []shared.NamedCount{
					{Name: "failed", Count: 1},
				},
				CompletenessCounts: []shared.NamedCount{
					{Name: "blocked", Count: 3},
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "degraded"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if !strings.Contains(reasons, "workflow coordinator") ||
		!strings.Contains(reasons, "failed runs=1") ||
		!strings.Contains(reasons, "blocked completeness=3") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want workflow failure detail", report.Health.Reasons)
	}
}

func TestBuildReportClassifiesStalledBacklog(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding:          5,
				Pending:              5,
				OldestOutstandingAge: 12 * time.Minute,
			},
			StageCounts: []status.StageStatusCount{
				{Stage: "projector", Status: "pending", Count: 5},
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if report.Health.State != "stalled" {
		t.Fatalf("BuildReport().Health.State = %q, want %q", report.Health.State, "stalled")
	}
	if len(report.Health.Reasons) == 0 {
		t.Fatal("BuildReport().Health.Reasons = empty, want non-empty")
	}
	if !strings.Contains(report.Health.Reasons[0], "no in-flight work") {
		t.Fatalf("BuildReport().Health.Reasons[0] = %q, want substring %q", report.Health.Reasons[0], "no in-flight work")
	}
}

func TestBuildReportClassifiesDegradedFailures(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			GenerationCounts: []shared.NamedCount{
				{Name: "failed", Count: 1},
			},
			Queue: status.QueueSnapshot{
				DeadLetter: 2,
			},
		},
		status.DefaultOptions(),
	)

	if report.Health.State != "degraded" {
		t.Fatalf("BuildReport().Health.State = %q, want %q", report.Health.State, "degraded")
	}
	if !strings.Contains(strings.Join(report.Health.Reasons, " "), "dead-letter") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want mention of dead-lettered work", report.Health.Reasons)
	}
}

// TestBuildReportTreatsRecentCoordinatorFailureAsDegraded proves that when the
// recent-failure window is populated and reports active failures, the health
// state is degraded and both the recent and cumulative counts are surfaced.
func TestBuildReportTreatsRecentCoordinatorFailureAsDegraded(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 14, 15, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
				Retrying:    0,
				Failed:      0,
				DeadLetter:  0,
			},
			Coordinator: &status.CoordinatorSnapshot{
				RunStatusCounts: []shared.NamedCount{
					{Name: "failed", Count: 4200},
				},
				CompletenessCounts: []shared.NamedCount{
					{Name: "blocked", Count: 17},
				},
				WorkItemStatusCounts: []shared.NamedCount{
					{Name: "failed_terminal", Count: 9000},
				},
				RecentFailures: &status.CoordinatorRecentFailures{
					Window:              30 * time.Minute,
					FailedRuns:          2,
					BlockedCompleteness: 1,
					TerminalWorkItems:   3,
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "degraded"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	// Recent failures drive the degraded state.
	if !strings.Contains(reasons, "recent failed runs=2") ||
		!strings.Contains(reasons, "recent blocked completeness=1") ||
		!strings.Contains(reasons, "recent terminal work items=3") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want recent failure detail", report.Health.Reasons)
	}
	// Cumulative totals stay available as informational detail.
	if !strings.Contains(reasons, "4200") || !strings.Contains(reasons, "9000") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want cumulative totals retained", report.Health.Reasons)
	}
}

// TestBuildReportTreatsAgedOnlyCoordinatorFailuresAsHealthy proves a recovered
// stack with thousands of aged all-time failures but zero recent failures
// reports healthy, while retaining cumulative counts for operator detail.
func TestBuildReportTreatsAgedOnlyCoordinatorFailuresAsHealthy(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 14, 15, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
				Retrying:    0,
				Failed:      0,
				DeadLetter:  0,
			},
			Coordinator: &status.CoordinatorSnapshot{
				// Thousands of all-time failures (e.g. expired AWS SSO) that
				// have since aged out of the recent window.
				RunStatusCounts: []shared.NamedCount{
					{Name: "failed", Count: 4200},
					{Name: "complete", Count: 12},
				},
				CompletenessCounts: []shared.NamedCount{
					{Name: "blocked", Count: 17},
				},
				WorkItemStatusCounts: []shared.NamedCount{
					{Name: "failed_terminal", Count: 9000},
					{Name: "expired", Count: 31},
				},
				RecentFailures: &status.CoordinatorRecentFailures{
					Window:              30 * time.Minute,
					FailedRuns:          0,
					BlockedCompleteness: 0,
					TerminalWorkItems:   0,
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "healthy"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	if got, want := strings.Join(report.Health.Reasons, " "), "no outstanding queue backlog"; got != want {
		t.Fatalf("BuildReport().Health.Reasons = %q, want %q", got, want)
	}
	// Cumulative totals must remain on the snapshot for operator detail.
	if got := report.Coordinator; got == nil || got.RunStatusCounts == nil {
		t.Fatal("BuildReport().Coordinator must retain cumulative counts")
	}
}

// TestBuildReportFallsBackToCumulativeWhenRecentWindowUnknown proves that a
// reader which does not compute a recent-failure window keeps the cumulative
// behavior so genuinely-active failures are never masked.
func TestBuildReportFallsBackToCumulativeWhenRecentWindowUnknown(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 14, 15, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
			},
			Coordinator: &status.CoordinatorSnapshot{
				RunStatusCounts: []shared.NamedCount{
					{Name: "failed", Count: 1},
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "degraded"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
}

func TestBuildReportStalledBacklogNamesLargestDomain(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 22, 12, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding:          94,
				Pending:              94,
				OldestOutstandingAge: 15 * time.Minute,
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "source_local",
					Outstanding: 94,
					OldestAge:   15 * time.Minute,
				},
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if report.Health.State != "stalled" {
		t.Fatalf("BuildReport().Health.State = %q, want stalled", report.Health.State)
	}
	if len(report.Health.Reasons) == 0 ||
		!strings.Contains(report.Health.Reasons[0], "source_local") ||
		!strings.Contains(report.Health.Reasons[0], "94 outstanding") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want source_local backlog detail", report.Health.Reasons)
	}
}

func TestBuildReportStalledBacklogFallsBackToQueueAge(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 22, 12, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding:          4,
				Pending:              4,
				OldestOutstandingAge: 15 * time.Minute,
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "source_local",
					Outstanding: 4,
				},
			},
		},
		status.Options{
			StallAfter:  10 * time.Minute,
			DomainLimit: 5,
		},
	)

	if len(report.Health.Reasons) == 0 ||
		!strings.Contains(report.Health.Reasons[0], "for 15m0s") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want queue age fallback", report.Health.Reasons)
	}
}

func TestStatusWrappersForwardReadiness(t *testing.T) {
	t.Parallel()

	want := errors.New("schema unavailable")
	base := &fakeReader{readinessErr: want}
	for name, reader := range map[string]status.Reader{
		"retry policies":    status.WithRetryPolicies(base, status.RetryPolicySummary{Stage: "reducer"}),
		"provider profiles": status.WithSemanticProviderProfiles(base, semantic.ProviderProfileStatus{ProfileID: "test"}),
	} {
		t.Run(name, func(t *testing.T) {
			checker, ok := reader.(status.ReadinessChecker)
			if !ok {
				t.Fatal("wrapped reader does not implement ReadinessChecker")
			}
			if err := checker.CheckStatusReadiness(context.Background()); !errors.Is(err, want) {
				t.Fatalf("CheckStatusReadiness() error = %v, want %v", err, want)
			}
		})
	}
}

func TestStatusWrapperFailsClosedWithoutReadinessChecker(t *testing.T) {
	t.Parallel()

	base := readerWithoutReadiness{Reader: &fakeReader{}}
	wrapped := status.WithRetryPolicies(base)
	checker := wrapped.(status.ReadinessChecker)
	if err := checker.CheckStatusReadiness(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "does not support readiness") {
		t.Fatalf("CheckStatusReadiness() error = %v, want unsupported-reader error", err)
	}
}

type readerWithoutReadiness struct {
	status.Reader
}

// startupReader is a fake reader that reports a startup configuration error.
type startupReader struct {
	fakeReader
	err error
}

func (r *startupReader) StartupError() error { return r.err }

func TestStatusWrappersForwardStartupError(t *testing.T) {
	t.Parallel()

	want := errors.New("ESHU_STATUS_SUMMARY_STALE_AFTER=\"soon\": invalid")
	base := &startupReader{err: want}
	retry := status.WithRetryPolicies(base, status.RetryPolicySummary{Stage: "reducer"})
	profiles := status.WithSemanticProviderProfiles(base, semantic.ProviderProfileStatus{ProfileID: "test"})
	for name, reader := range map[string]status.Reader{
		"retry policies":    retry,
		"provider profiles": profiles,
		"stacked":           status.WithSemanticProviderProfiles(retry, semantic.ProviderProfileStatus{ProfileID: "test"}),
	} {
		if err := status.ReaderStartupError(reader); !errors.Is(err, want) {
			t.Fatalf("%s: ReaderStartupError() = %v, want %v", name, err, want)
		}
	}
	if err := status.ReaderStartupError(&fakeReader{}); err != nil {
		t.Fatalf("a reader with no startup reporter: ReaderStartupError() = %v, want nil", err)
	}
}

func TestLoadReportBuildsProjectionFromReader(t *testing.T) {
	t.Parallel()

	reader := &fakeReader{
		snapshot: status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  2,
				Changed: 1,
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 2},
				{Name: "superseded", Count: 1},
			},
			Queue: status.QueueSnapshot{
				Outstanding:          2,
				InFlight:             1,
				OldestOutstandingAge: 30 * time.Second,
			},
		},
	}
	asOf := time.Date(2026, 4, 12, 12, 0, 0, 0, time.FixedZone("EDT", -4*60*60))

	report, err := status.LoadReport(context.Background(), reader, asOf, status.DefaultOptions())
	if err != nil {
		t.Fatalf("LoadReport() error = %v, want nil", err)
	}

	if got := reader.asOf; !got.Equal(asOf.UTC()) {
		t.Fatalf("LoadReport() reader asOf = %v, want %v", got, asOf.UTC())
	}
	if report.Health.State != "progressing" {
		t.Fatalf("LoadReport().Health.State = %q, want %q", report.Health.State, "progressing")
	}
	if report.AsOf != reader.snapshot.AsOf {
		t.Fatalf("LoadReport().AsOf = %v, want %v", report.AsOf, reader.snapshot.AsOf)
	}
}

func TestLoadReportRequiresReader(t *testing.T) {
	t.Parallel()

	_, err := status.LoadReport(
		context.Background(),
		nil,
		time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
		status.DefaultOptions(),
	)
	if err == nil {
		t.Fatal("LoadReport() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "reader is required") {
		t.Fatalf("LoadReport() error = %q, want mention of missing reader", err)
	}
}

func TestLoadReportPropagatesReaderErrors(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("boom")
	reader := &fakeReader{err: wantErr}

	_, err := status.LoadReport(
		context.Background(),
		reader,
		time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
		status.DefaultOptions(),
	)
	if !errors.Is(err, wantErr) {
		t.Fatalf("LoadReport() error = %v, want wrapped %v", err, wantErr)
	}
}

type fakeReader struct {
	selection    status.SnapshotSelection
	snapshot     status.RawSnapshot
	err          error
	readinessErr error
	asOf         time.Time
}

func (r *fakeReader) CheckStatusReadiness(context.Context) error {
	return r.readinessErr
}

func (r *fakeReader) ReadStatusSnapshot(_ context.Context, asOf time.Time) (status.RawSnapshot, error) {
	r.asOf = asOf
	if r.err != nil {
		return status.RawSnapshot{}, r.err
	}

	return r.snapshot, nil
}

func (r *fakeReader) ReadStatusSnapshotFiltered(
	ctx context.Context,
	asOf time.Time,
	selection status.SnapshotSelection,
) (status.RawSnapshot, error) {
	r.selection = selection
	return r.ReadStatusSnapshot(ctx, asOf)
}

func TestBuildReportIncludesGenerationHistorySummary(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  5,
				Changed: 2,
			},
			ScopeCounts: []shared.NamedCount{
				{Name: "active", Count: 5},
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 2},
				{Name: "pending", Count: 1},
				{Name: "completed", Count: 4},
				{Name: "superseded", Count: 3},
				{Name: "failed", Count: 1},
				{Name: "inactive", Count: 2},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.ScopeActivity.Unchanged, 3; got != want {
		t.Fatalf("BuildReport().ScopeActivity.Unchanged = %d, want %d", got, want)
	}
	if got, want := report.GenerationHistory.Active, 2; got != want {
		t.Fatalf("BuildReport().GenerationHistory.Active = %d, want %d", got, want)
	}
	if got, want := report.GenerationHistory.Pending, 1; got != want {
		t.Fatalf("BuildReport().GenerationHistory.Pending = %d, want %d", got, want)
	}
	if got, want := report.GenerationHistory.Completed, 4; got != want {
		t.Fatalf("BuildReport().GenerationHistory.Completed = %d, want %d", got, want)
	}
	if got, want := report.GenerationHistory.Superseded, 3; got != want {
		t.Fatalf("BuildReport().GenerationHistory.Superseded = %d, want %d", got, want)
	}
	if got, want := report.GenerationHistory.Failed, 1; got != want {
		t.Fatalf("BuildReport().GenerationHistory.Failed = %d, want %d", got, want)
	}
	if got, want := report.GenerationHistory.Other, 2; got != want {
		t.Fatalf("BuildReport().GenerationHistory.Other = %d, want %d", got, want)
	}
}

func TestRenderTextIncludesOperatorSummary(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  2,
				Changed: 1,
			},
			ScopeCounts: []shared.NamedCount{
				{Name: "active", Count: 3},
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 1},
				{Name: "completed", Count: 2},
				{Name: "superseded", Count: 1},
			},
			Queue: status.QueueSnapshot{
				Outstanding:                           3,
				InFlight:                              1,
				Retrying:                              1,
				DeadLetter:                            1,
				ProvenanceEdgeIdentityUpgradeApplied:  true,
				ProvenanceEdgeIdentityUpgradeRequired: 2,
				OldestOutstandingAge:                  90 * time.Second,
			},
			LatestQueueFailure: &queue.FailureSnapshot{
				Stage:          "reducer",
				Domain:         "code_call_materialization",
				Status:         "retrying",
				FailureClass:   "graph_write_timeout",
				FailureMessage: "neo4j execute group timed out after 2s",
				FailureDetails: "phase=semantic label=Variable rows=500",
			},
			StageCounts: []status.StageStatusCount{
				{Stage: "projector", Status: "running", Count: 1},
				{Stage: "projector", Status: "retrying", Count: 1},
				{Stage: "reducer", Status: "pending", Count: 1},
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "repository",
					Outstanding: 2,
					Retrying:    1,
					OldestAge:   90 * time.Second,
				},
			},
			QueueBlockages: []queue.Blockage{
				{
					Stage:          "reducer",
					Domain:         "semantic_entity_materialization",
					ConflictDomain: "code_graph",
					ConflictKey:    "scope-1:gen-1:code",
					HolderDomain:   "code_call_materialization",
					Blocked:        2,
					OldestAge:      75 * time.Second,
				},
			},
		},
		status.DefaultOptions(),
	)

	rendered := status.RenderText(report)
	for _, want := range []string{
		"Health: degraded",
		"Queue: outstanding=3 in_flight=1 retrying=1 dead_letter=1 failed=0 oldest=1m30s",
		"Provenance edge identity upgrade: applied=true required=2",
		"Scope activity: active=2 changed=1 unchanged=1",
		"Scope statuses: active=3",
		"Generation history: active=1 pending=0 completed=2 superseded=1 failed=0 other=0",
		"Latest queue failure: stage=reducer domain=code_call_materialization status=retrying class=graph_write_timeout",
		"message=\"neo4j execute group timed out after 2s\" details=\"phase=semantic label=Variable rows=500\"",
		"Blocked queue work:",
		"reducer domain=semantic_entity_materialization conflict_domain=code_graph conflict_key=scope-1:gen-1:code holder_domain=code_call_materialization blocked=2 oldest=1m15s",
		"projector pending=0 claimed=0 running=1 retrying=1 succeeded=0 dead_letter=0 failed=0",
		"repository outstanding=2 in_flight=0 retrying=1 dead_letter=0 failed=0 oldest=1m30s",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("RenderText() missing %q in output:\n%s", want, rendered)
		}
	}
}

func TestRenderTextDoesNotRepeatTopLevelSummaries(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  4,
				Changed: 2,
			},
			ScopeCounts: []shared.NamedCount{
				{Name: "active", Count: 2},
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "completed", Count: 3},
				{Name: "superseded", Count: 1},
			},
			Queue: status.QueueSnapshot{
				Outstanding:          1,
				InFlight:             1,
				OldestOutstandingAge: 30 * time.Second,
			},
		},
		status.DefaultOptions(),
	)

	rendered := status.RenderText(report)
	for _, want := range []string{
		"Queue: outstanding=1 in_flight=1 retrying=0 dead_letter=0 failed=0 oldest=30s overdue_claims=0",
		"Scope activity: active=4 changed=2 unchanged=2",
		"Scope statuses: active=2",
		"Generation history: active=0 pending=0 completed=3 superseded=1 failed=0 other=0",
	} {
		if got := strings.Count(rendered, want); got != 1 {
			t.Fatalf("RenderText() occurrences of %q = %d, want 1\n%s", want, got, rendered)
		}
	}
}

func TestBuildReportDegradesOnCollectorGenerationDeadLetters(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 6, 12, 18, 45, 0, 0, time.UTC),
			CollectorGenerationDeadLetters: collector.GenerationDeadLetterSnapshot{
				DeadLetter:          2,
				ReplayRequested:     1,
				ReplayAttempts:      3,
				OldestDeadLetterAge: 2 * time.Minute,
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "degraded"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join(report.Health.Reasons, "; "), "2 collector generations are dead-lettered") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want collector generation reason", report.Health.Reasons)
	}
	if !strings.Contains(strings.Join(report.Health.Reasons, "; "), "1 collector generation replay request is unresolved") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want unresolved replay request reason", report.Health.Reasons)
	}
	rendered := status.RenderText(report)
	if !strings.Contains(
		rendered,
		"Collector generation dead letters: dead_letter=2 replay_requested=1 replay_attempts=3 oldest=2m0s",
	) {
		t.Fatalf("RenderText() missing collector generation dead-letter line:\n%s", rendered)
	}
	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	if !strings.Contains(string(payload), "\"collector_generation_dead_letters\"") {
		t.Fatalf("RenderJSON() = %s, want collector_generation_dead_letters", payload)
	}
	if !strings.Contains(string(payload), "\"oldest_dead_letter_age_seconds\": 120") {
		t.Fatalf("RenderJSON() = %s, want dead-letter age seconds", payload)
	}
}

func TestBuildReportAddsFlowSummaries(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  2,
				Changed: 1,
			},
			ScopeCounts: []shared.NamedCount{
				{Name: "active", Count: 3},
				{Name: "pending", Count: 1},
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 1},
				{Name: "completed", Count: 4},
				{Name: "superseded", Count: 1},
			},
			StageCounts: []status.StageStatusCount{
				{Stage: "projector", Status: "running", Count: 2},
				{Stage: "reducer", Status: "retrying", Count: 1},
			},
			DomainBacklogs: []status.DomainBacklog{
				{
					Domain:      "repository",
					Outstanding: 3,
					Retrying:    1,
					OldestAge:   2 * time.Minute,
				},
			},
		},
		status.DefaultOptions(),
	)

	if got := len(report.FlowSummaries); got != 3 {
		t.Fatalf("BuildReport().FlowSummaries len = %d, want 3", got)
	}
	if got := report.FlowSummaries[0]; got.Lane != "collector" || got.Source != "live" {
		t.Fatalf("BuildReport().FlowSummaries[0] = %+v, want collector/live", got)
	}
	if got := report.FlowSummaries[1]; got.Lane != "projector" || got.Source != "live" {
		t.Fatalf("BuildReport().FlowSummaries[1] = %+v, want projector/live", got)
	}
	if got := report.FlowSummaries[2]; got.Lane != "reducer" || got.Source != "live" {
		t.Fatalf("BuildReport().FlowSummaries[2] = %+v, want reducer/live", got)
	}
	if !strings.Contains(report.FlowSummaries[0].Progress, "scopes active=3 pending=1") {
		t.Fatalf("collector progress = %q, want scope totals", report.FlowSummaries[0].Progress)
	}
	if !strings.Contains(report.FlowSummaries[0].Backlog, "generations active=1 completed=4") {
		t.Fatalf("collector backlog = %q, want generation totals", report.FlowSummaries[0].Backlog)
	}
	if strings.Contains(report.FlowSummaries[0].Backlog, "not yet wired") {
		t.Fatalf("collector backlog = %q, want no placeholder wording", report.FlowSummaries[0].Backlog)
	}
	if !strings.Contains(report.FlowSummaries[1].Backlog, "queue") {
		t.Fatalf("projector backlog = %q, want queue pressure", report.FlowSummaries[1].Backlog)
	}
	if !strings.Contains(report.FlowSummaries[2].Backlog, "repository") {
		t.Fatalf("reducer backlog = %q, want top domain backlog", report.FlowSummaries[2].Backlog)
	}
}

func TestRenderJSONIncludesFlowSummaries(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: status.ScopeActivitySnapshot{
				Active:  3,
				Changed: 1,
			},
			ScopeCounts: []shared.NamedCount{
				{Name: "active", Count: 3},
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 1},
				{Name: "completed", Count: 2},
				{Name: "superseded", Count: 1},
			},
			Queue: status.QueueSnapshot{
				Outstanding: 1,
			},
			QueueBlockages: []queue.Blockage{{
				Stage:          "reducer",
				Domain:         "security_alert_reconciliation",
				ConflictDomain: "scope",
				ConflictKey:    "scope-1",
				HolderDomain:   "code_call_materialization",
				Blocked:        1,
			}},
			LatestQueueFailure: &queue.FailureSnapshot{
				Stage:          "reducer",
				Domain:         "workload_materialization",
				Status:         "dead_letter",
				FailureClass:   "graph_write_timeout",
				FailureMessage: "neo4j execute timed out after 2s",
				FailureDetails: "phase=files rows=100 chunk=21/24",
			},
			StageCounts: []status.StageStatusCount{
				{Stage: "projector", Status: "pending", Count: 1},
			},
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	if !strings.Contains(string(payload), "\"flow\"") {
		t.Fatalf("RenderJSON() = %s, want flow summaries", payload)
	}
	if !strings.Contains(string(payload), "\"generation_history\"") {
		t.Fatalf("RenderJSON() = %s, want generation history", payload)
	}
	if !strings.Contains(string(payload), "\"latest_failure\"") {
		t.Fatalf("RenderJSON() = %s, want latest queue failure", payload)
	}
	if !strings.Contains(string(payload), "\"queue_blockages\"") {
		t.Fatalf("RenderJSON() = %s, want queue blockage diagnostics", payload)
	}
	if !strings.Contains(string(payload), "\"holder_domain\": \"code_call_materialization\"") {
		t.Fatalf("RenderJSON() = %s, want the queue blockage fence holder domain", payload)
	}
	if !strings.Contains(string(payload), "\"failure_class\": \"graph_write_timeout\"") {
		t.Fatalf("RenderJSON() = %s, want latest failure class", payload)
	}
	if !strings.Contains(string(payload), "\"unchanged\": 2") {
		t.Fatalf("RenderJSON() = %s, want unchanged scope activity", payload)
	}
	if !strings.Contains(string(payload), "\"state\": \"progressing\"") {
		t.Fatalf("RenderJSON() = %s, want lower-case health state", payload)
	}
	if !strings.Contains(string(payload), "\"stage\": \"projector\"") {
		t.Fatalf("RenderJSON() = %s, want lower-case stage summary keys", payload)
	}
	if strings.Contains(string(payload), "\"State\"") {
		t.Fatalf("RenderJSON() = %s, want no exported-case health keys", payload)
	}
	if strings.Contains(string(payload), "\"Stage\"") {
		t.Fatalf("RenderJSON() = %s, want no exported-case stage keys", payload)
	}
}

func TestNewHTTPHandlerRequiresReader(t *testing.T) {
	t.Parallel()

	_, err := status.NewHTTPHandler(nil, status.HTTPHandlerOptions{})
	if err == nil {
		t.Fatal("NewHTTPHandler() error = nil, want non-nil")
	}
}

func TestHTTPHandlerRendersTextByDefault(t *testing.T) {
	t.Parallel()

	handler := mustNewStatusHandler(t, &fakeReader{
		snapshot: status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding:          2,
				InFlight:             1,
				OldestOutstandingAge: 45 * time.Second,
			},
		},
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/admin/status", nil)

	handler.ServeHTTP(recorder, request)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("ServeHTTP() status = %d, want %d", got, want)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "text/plain") {
		t.Fatalf("ServeHTTP() Content-Type = %q, want text/plain", got)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "Health: progressing") {
		t.Fatalf("ServeHTTP() body = %q, want text status report", got)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "Version: "+buildinfo.AppVersion()) {
		t.Fatalf("ServeHTTP() body = %q, want version line", got)
	}
}

func TestHTTPHandlerRendersJSONWhenRequested(t *testing.T) {
	t.Parallel()

	handler := mustNewStatusHandler(t, &fakeReader{
		snapshot: status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
		},
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/admin/status?format=json", nil)

	handler.ServeHTTP(recorder, request)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("ServeHTTP() status = %d, want %d", got, want)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "application/json") {
		t.Fatalf("ServeHTTP() Content-Type = %q, want application/json", got)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "\"health\"") {
		t.Fatalf("ServeHTTP() body = %q, want json report", got)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "\"version\": \""+buildinfo.AppVersion()+"\"") {
		t.Fatalf("ServeHTTP() body = %q, want version field", got)
	}
}

func TestHTTPHandlerUsesAcceptHeaderForJSON(t *testing.T) {
	t.Parallel()

	handler := mustNewStatusHandler(t, &fakeReader{
		snapshot: status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
		},
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/admin/status", nil)
	request.Header.Set("Accept", "application/json")

	handler.ServeHTTP(recorder, request)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("ServeHTTP() status = %d, want %d", got, want)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "application/json") {
		t.Fatalf("ServeHTTP() Content-Type = %q, want application/json", got)
	}
}

func TestHTTPHandlerRejectsUnsupportedFormat(t *testing.T) {
	t.Parallel()

	handler := mustNewStatusHandler(t, &fakeReader{})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/admin/status?format=yaml", nil)

	handler.ServeHTTP(recorder, request)

	if got, want := recorder.Code, http.StatusBadRequest; got != want {
		t.Fatalf("ServeHTTP() status = %d, want %d", got, want)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "unsupported format") {
		t.Fatalf("ServeHTTP() body = %q, want unsupported format message", got)
	}
}

func TestHTTPHandlerRejectsUnsupportedMethod(t *testing.T) {
	t.Parallel()

	handler := mustNewStatusHandler(t, &fakeReader{})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/admin/status", nil)

	handler.ServeHTTP(recorder, request)

	if got, want := recorder.Code, http.StatusMethodNotAllowed; got != want {
		t.Fatalf("ServeHTTP() status = %d, want %d", got, want)
	}
	if got, want := recorder.Header().Get("Allow"), "GET, HEAD"; got != want {
		t.Fatalf("ServeHTTP() Allow = %q, want %q", got, want)
	}
}

func TestHTTPHandlerSupportsHeadRequests(t *testing.T) {
	t.Parallel()

	handler := mustNewStatusHandler(t, &fakeReader{
		snapshot: status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
		},
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodHead, "/admin/status?format=json", nil)

	handler.ServeHTTP(recorder, request)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("ServeHTTP() status = %d, want %d", got, want)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "application/json") {
		t.Fatalf("ServeHTTP() Content-Type = %q, want application/json", got)
	}
	if got := recorder.Body.String(); got != "" {
		t.Fatalf("ServeHTTP() body = %q, want empty", got)
	}
}

func TestHTTPHandlerPropagatesReaderErrors(t *testing.T) {
	t.Parallel()

	handler := mustNewStatusHandler(t, &fakeReader{err: errors.New("boom")})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/admin/status", nil)

	handler.ServeHTTP(recorder, request)

	if got, want := recorder.Code, http.StatusInternalServerError; got != want {
		t.Fatalf("ServeHTTP() status = %d, want %d", got, want)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "load status report") {
		t.Fatalf("ServeHTTP() body = %q, want load report message", got)
	}
}

func mustNewStatusHandler(t *testing.T, reader status.Reader) http.Handler {
	t.Helper()

	handler, err := status.NewHTTPHandler(
		reader,
		status.HTTPHandlerOptions{
			Now: func() time.Time {
				return time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC)
			},
		},
	)
	if err != nil {
		t.Fatalf("NewHTTPHandler() error = %v, want nil", err)
	}

	return handler
}

func TestBuildReportClampsNegativeAges(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 5, 21, 14, 15, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding:          1,
				Pending:              1,
				OldestOutstandingAge: -256 * time.Millisecond,
			},
			DomainBacklogs: []status.DomainBacklog{{
				Domain:      "source_local",
				Outstanding: 1,
				OldestAge:   -500 * time.Millisecond,
			}},
			Coordinator: &status.CoordinatorSnapshot{
				RunStatusCounts: []shared.NamedCount{
					{Name: "collection_active", Count: 1},
				},
				OldestPendingAge: -1 * time.Second,
			},
		},
		status.DefaultOptions(),
	)

	if report.Queue.OldestOutstandingAge < 0 {
		t.Fatalf("BuildReport().Queue.OldestOutstandingAge = %v, want non-negative", report.Queue.OldestOutstandingAge)
	}
	if got, want := report.Queue.OldestOutstandingAge, time.Duration(0); got != want {
		t.Fatalf("BuildReport().Queue.OldestOutstandingAge = %v, want %v", got, want)
	}
	if got, want := report.DomainBacklogs[0].OldestAge, time.Duration(0); got != want {
		t.Fatalf("BuildReport().DomainBacklogs[0].OldestAge = %v, want %v", got, want)
	}
	if report.Coordinator == nil {
		t.Fatal("BuildReport().Coordinator = nil, want coordinator snapshot")
	}
	if got, want := report.Coordinator.OldestPendingAge, time.Duration(0); got != want {
		t.Fatalf("BuildReport().Coordinator.OldestPendingAge = %v, want %v", got, want)
	}
}

func TestRenderJSONNormalizesCoordinatorSnapshot(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 20, 15, 45, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			Coordinator: &status.CoordinatorSnapshot{
				CollectorInstances: []collector.InstanceSummary{{
					InstanceID:     "collector-git-default",
					CollectorKind:  "git",
					Mode:           "continuous",
					Enabled:        true,
					Bootstrap:      true,
					ClaimsEnabled:  false,
					LastObservedAt: now,
					UpdatedAt:      now,
				}},
				RunStatusCounts:      []shared.NamedCount{{Name: "collection_pending", Count: 1}},
				WorkItemStatusCounts: []shared.NamedCount{{Name: "claimed", Count: 1}},
				ActiveClaims:         1,
			},
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}

	body := string(payload)
	if !strings.Contains(body, "\"collector_instances\"") {
		t.Fatalf("RenderJSON() = %s, want coordinator collector instances", payload)
	}
	if !strings.Contains(body, "\"name\": \"collection_pending\"") {
		t.Fatalf("RenderJSON() = %s, want lower-case named count keys", payload)
	}
	if strings.Contains(body, "\"Name\"") {
		t.Fatalf("RenderJSON() = %s, want no exported-case named count keys", payload)
	}
	if strings.Contains(body, "0001-01-01T00:00:00Z") {
		t.Fatalf("RenderJSON() = %s, want zero deactivated_at omitted", payload)
	}
}

func TestRenderJSONIncludesProvenanceEdgeIdentityUpgradeState(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 8, 5, 12, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				ProvenanceEdgeIdentityUpgradeApplied:  true,
				ProvenanceEdgeIdentityUpgradeRequired: 2,
			},
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}

	body := string(payload)
	for _, want := range []string{
		`"provenance_edge_identity_upgrade_applied": true`,
		`"provenance_edge_identity_upgrade_required": 2`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("RenderJSON() = %s, want %q", payload, want)
		}
	}
}

func TestRenderStatusIncludesRegistryCollectors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 13, 14, 30, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			RegistryCollectors: []status.RegistryCollectorSnapshot{{
				CollectorKind:              "oci_registry",
				ConfiguredInstances:        1,
				ActiveScopes:               2,
				RecentCompletedGenerations: 4,
				LastCompletedAt:            now.Add(-2 * time.Minute),
				RetryableFailures:          1,
				FailureClassCounts: []shared.NamedCount{{
					Name:  "registry_rate_limited",
					Count: 1,
				}},
				MetadataTargetCounts: []status.RegistryMetadataTargetCount{{
					Ecosystem:   "npm",
					Planned:     5,
					Completed:   3,
					Skipped:     1,
					Stale:       1,
					Failed:      1,
					RateLimited: 1,
				}},
			}},
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	body := string(payload)
	for _, want := range []string{
		"\"registry_collectors\"",
		"\"collector_kind\": \"oci_registry\"",
		"\"active_scopes\": 2",
		"\"recent_completed_generations\": 4",
		"\"name\": \"registry_rate_limited\"",
		"\"metadata_targets\"",
		"\"ecosystem\": \"npm\"",
		"\"planned\": 5",
		"\"rate_limited\": 1",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("RenderJSON() = %s, want %q", payload, want)
		}
	}
	text := status.RenderText(report)
	if !strings.Contains(text, "Registry collectors:") ||
		!strings.Contains(text, "failure_classes=registry_rate_limited=1") ||
		!strings.Contains(text, "metadata_targets=npm(planned=5 completed=3 skipped=1 stale=1 failed=1 rate_limited=1)") {
		t.Fatalf("RenderText() = %s, want registry collector summary", text)
	}
}

func TestRenderStatusIncludesAWSCloudScans(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 13, 14, 30, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			AWSCloudScans: []cloud.AWSScanStatus{{
				CollectorInstanceID: "aws-prod",
				AccountID:           "123456789012",
				Region:              "us-east-1",
				ServiceKind:         "ecr",
				Status:              "partial",
				CommitStatus:        "committed",
				FailureClass:        "budget_exhausted",
				APICallCount:        51,
				ThrottleCount:       3,
				WarningCount:        1,
				BudgetExhausted:     true,
				LastCompletedAt:     now.Add(-2 * time.Minute),
			}},
			AWSCloudScansTruncated: true,
			AWSCloudScanLimit:      1000,
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	body := string(payload)
	for _, want := range []string{
		"\"aws_cloud_scans\"",
		"\"collector_instance_id\": \"aws-prod\"",
		"\"status\": \"partial\"",
		"\"commit_status\": \"committed\"",
		"\"throttle_count\": 3",
		"\"budget_exhausted\": true",
		"\"aws_cloud_scans_truncated\": true",
		"\"aws_cloud_scan_limit\": 1000",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("RenderJSON() = %s, want %q", payload, want)
		}
	}

	text := status.RenderText(report)
	if !strings.Contains(text, "AWS cloud scans:") ||
		!strings.Contains(text, "123456789012/us-east-1/ecr status=partial commit=committed") ||
		!strings.Contains(text, "api_calls=51 throttles=3 warnings=1") ||
		!strings.Contains(text, "failure=budget_exhausted") ||
		!strings.Contains(text, "AWS cloud scans truncated: limit=1000") {
		t.Fatalf("RenderText() = %s, want AWS cloud scan summary", text)
	}
}

func TestAWSScansJSONSerializesDeniedAndSkippedServices(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	rows := []cloud.AWSScanStatus{
		{
			CollectorInstanceID: "aws-prod",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			ServiceKind:         "ec2",
			Status:              "partial",
			CommitStatus:        "committed",
			WarningCount:        2,
			DeniedServices:      []string{"wafv2", "cloudtrail"},
			SkippedServices:     []string{"opensearch"},
			LastCompletedAt:     now,
		},
		{
			CollectorInstanceID: "aws-prod",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			ServiceKind:         "s3",
			Status:              "succeeded",
			CommitStatus:        "committed",
			LastCompletedAt:     now,
		},
	}

	projected := cloud.AWSScansJSON(rows)
	if len(projected) != 2 {
		t.Fatalf("len(AWSScansJSON()) = %d, want 2", len(projected))
	}
	if !reflect.DeepEqual(projected[0].DeniedServices, []string{"wafv2", "cloudtrail"}) {
		t.Fatalf("projected[0].DeniedServices = %#v, want [wafv2 cloudtrail]", projected[0].DeniedServices)
	}
	if !reflect.DeepEqual(projected[0].SkippedServices, []string{"opensearch"}) {
		t.Fatalf("projected[0].SkippedServices = %#v, want [opensearch]", projected[0].SkippedServices)
	}

	raw, err := json.Marshal(projected)
	if err != nil {
		t.Fatalf("json.Marshal(AWSScansJSON()) error = %v", err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if got := decoded[0]["denied_services"]; !reflect.DeepEqual(got, []any{"wafv2", "cloudtrail"}) {
		t.Fatalf("decoded[0].denied_services = %#v, want [wafv2 cloudtrail]", got)
	}
	if got := decoded[0]["skipped_services"]; !reflect.DeepEqual(got, []any{"opensearch"}) {
		t.Fatalf("decoded[0].skipped_services = %#v, want [opensearch]", got)
	}
	if _, exists := decoded[1]["denied_services"]; exists {
		t.Fatalf("decoded[1] unexpectedly serialized empty denied_services: %#v", decoded[1])
	}
	if _, exists := decoded[1]["skipped_services"]; exists {
		t.Fatalf("decoded[1] unexpectedly serialized empty skipped_services: %#v", decoded[1])
	}

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf:          now,
			AWSCloudScans: rows,
		},
		status.DefaultOptions(),
	)
	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	body := string(payload)
	for _, want := range []string{
		`"denied_services"`,
		`"wafv2"`,
		`"cloudtrail"`,
		`"skipped_services"`,
		`"opensearch"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("RenderJSON() = %s, want %q", payload, want)
		}
	}
}

func TestWithRetryPoliciesAttachesSnapshotMetadata(t *testing.T) {
	t.Parallel()

	reader := status.WithRetryPolicies(
		&fakeReader{
			snapshot: status.RawSnapshot{
				AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			},
		},
		status.RetryPolicySummary{
			Stage:       "projector",
			MaxAttempts: 5,
			RetryDelay:  45 * time.Second,
		},
		status.RetryPolicySummary{
			Stage:       "reducer",
			MaxAttempts: 3,
			RetryDelay:  30 * time.Second,
		},
	)

	raw, err := reader.ReadStatusSnapshot(context.Background(), time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ReadStatusSnapshot() error = %v, want nil", err)
	}
	if got, want := len(raw.RetryPolicies), 2; got != want {
		t.Fatalf("RetryPolicies len = %d, want %d", got, want)
	}
	if got, want := raw.RetryPolicies[0].Stage, "projector"; got != want {
		t.Fatalf("RetryPolicies[0].Stage = %q, want %q", got, want)
	}
	if got, want := raw.RetryPolicies[0].MaxAttempts, 5; got != want {
		t.Fatalf("RetryPolicies[0].MaxAttempts = %d, want %d", got, want)
	}
}

func TestMergeRetryPoliciesOverridesByStage(t *testing.T) {
	t.Parallel()

	merged := status.MergeRetryPolicies(
		status.DefaultRetryPolicies(),
		status.RetryPolicySummary{
			Stage:       "projector",
			MaxAttempts: 7,
			RetryDelay:  90 * time.Second,
		},
	)

	if got, want := len(merged), 2; got != want {
		t.Fatalf("MergeRetryPolicies() len = %d, want %d", got, want)
	}
	if got, want := merged[0].Stage, "projector"; got != want {
		t.Fatalf("MergeRetryPolicies()[0].Stage = %q, want %q", got, want)
	}
	if got, want := merged[0].MaxAttempts, 7; got != want {
		t.Fatalf("MergeRetryPolicies()[0].MaxAttempts = %d, want %d", got, want)
	}
	if got, want := merged[1].Stage, "reducer"; got != want {
		t.Fatalf("MergeRetryPolicies()[1].Stage = %q, want %q", got, want)
	}
}

func TestRenderTextIncludesRetryPolicies(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			RetryPolicies: []status.RetryPolicySummary{
				{Stage: "projector", MaxAttempts: 4, RetryDelay: 42 * time.Second},
				{Stage: "reducer", MaxAttempts: 3, RetryDelay: 30 * time.Second},
			},
		},
		status.DefaultOptions(),
	)

	rendered := status.RenderText(report)
	for _, want := range []string{
		"Retry policies:",
		"projector max_attempts=4 retry_delay=42s",
		"reducer max_attempts=3 retry_delay=30s",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("RenderText() missing %q in output:\n%s", want, rendered)
		}
	}
}

func TestRenderJSONIncludesRetryPolicies(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			RetryPolicies: []status.RetryPolicySummary{
				{Stage: "projector", MaxAttempts: 4, RetryDelay: 42 * time.Second},
			},
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	for _, want := range []string{
		`"retry_policies"`,
		`"stage": "projector"`,
		`"max_attempts": 4`,
		`"retry_delay": "42s"`,
		`"retry_delay_seconds": 42`,
	} {
		if !strings.Contains(string(payload), want) {
			t.Fatalf("RenderJSON() missing %q in payload:\n%s", want, payload)
		}
	}
}

func terminalFailureReport(
	now time.Time,
	instance collector.InstanceSummary,
	failures ...collector.TerminalFailure,
) status.Report {
	return status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			Coordinator: &status.CoordinatorSnapshot{
				CollectorInstances:        []collector.InstanceSummary{instance},
				CollectorTerminalFailures: failures,
			},
		},
		status.DefaultOptions(),
	)
}

func securityAlertInstance(now time.Time) collector.InstanceSummary {
	return collector.InstanceSummary{
		InstanceID:     "security-alert-example",
		CollectorKind:  "security_alert",
		Mode:           "continuous",
		Enabled:        true,
		ClaimsEnabled:  true,
		LastObservedAt: now.Add(-time.Minute),
		UpdatedAt:      now.Add(-time.Minute),
	}
}

func runtimeFor(t *testing.T, report status.Report, instanceID string) collector.RuntimeStatus {
	t.Helper()
	for _, row := range collector.RuntimeStatuses(report.CollectorEvidence()) {
		if row.InstanceID == instanceID {
			return row
		}
	}
	t.Fatalf("no runtime row for %q", instanceID)
	return collector.RuntimeStatus{}
}

func proofFor(t *testing.T, report status.Report, instanceID string, now time.Time) collector.PromotionProof {
	t.Helper()
	for _, proof := range collector.PromotionProofs(report.CollectorEvidence(), collector.PromotionOptions{AsOf: now}) {
		if proof.InstanceID == instanceID {
			return proof
		}
	}
	t.Fatalf("no promotion proof for %q", instanceID)
	return collector.PromotionProof{}
}

func TestCollectorRuntimeHealthyInstanceCarriesNoFailure(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	report := terminalFailureReport(now, securityAlertInstance(now))

	row := runtimeFor(t, report, "security-alert-example")
	if row.Health != "registered" || row.LastFailureTerminal || row.LastFailureClass != "" {
		t.Fatalf("healthy row = %+v, want registered with no failure fields", row)
	}
	if proof := proofFor(t, report, "security-alert-example", now); proof.PromotionState == collector.PromotionFailed {
		t.Fatalf("healthy proof state = %q, want not failed", proof.PromotionState)
	}
}

func TestCollectorRuntimeTerminalFailureDegradesAndFailsPromotion(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	failedAt := now.Add(-2 * time.Minute)
	report := terminalFailureReport(now, securityAlertInstance(now), collector.TerminalFailure{
		CollectorKind:    "security_alert",
		InstanceID:       "security-alert-example",
		FailureClass:     "auth_denied",
		FailureOperation: "list_org_alerts",
		ObservedAt:       failedAt,
	})

	row := runtimeFor(t, report, "security-alert-example")
	if row.Health != "degraded" {
		t.Fatalf("Health = %q, want degraded", row.Health)
	}
	if row.LastFailureClass != "auth_denied" || row.LastFailureOperation != "list_org_alerts" ||
		!row.LastFailureTerminal || !row.LastFailureAt.Equal(failedAt) {
		t.Fatalf("failure fields = %+v, want auth_denied/list_org_alerts/terminal/%s", row, failedAt)
	}

	proof := proofFor(t, report, "security-alert-example", now)
	if proof.PromotionState != collector.PromotionFailed {
		t.Fatalf("PromotionState = %q, want %q", proof.PromotionState, collector.PromotionFailed)
	}
	want := "terminal fetch failure: auth_denied (list_org_alerts)"
	if len(proof.Blockers) != 1 || proof.Blockers[0] != want {
		t.Fatalf("Blockers = %v, want [%q]", proof.Blockers, want)
	}
}

func TestCollectorRuntimeBoundsUnknownFailureClassAndOperation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	report := terminalFailureReport(now, securityAlertInstance(now), collector.TerminalFailure{
		CollectorKind:    "security_alert",
		InstanceID:       "security-alert-example",
		FailureClass:     "ghp_exampleSecretToken123",
		FailureOperation: "GET https://example.invalid/orgs/example-org?token=abc",
		ObservedAt:       now,
	})

	row := runtimeFor(t, report, "security-alert-example")
	if row.LastFailureClass != "unknown" || row.LastFailureOperation != "unknown" {
		t.Fatalf("class/operation = %q/%q, want unknown/unknown", row.LastFailureClass, row.LastFailureOperation)
	}
	if got := proofFor(t, report, "security-alert-example", now).Blockers; len(got) != 1 ||
		got[0] != "terminal fetch failure: unknown (unknown)" {
		t.Fatalf("Blockers = %v, want unknown/unknown blocker", got)
	}
}

func TestCollectorTerminalFailureNeverLeaksSecretsIntoPayloads(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	report := terminalFailureReport(now, securityAlertInstance(now), collector.TerminalFailure{
		CollectorKind:    "security_alert",
		InstanceID:       "security-alert-example",
		FailureClass:     "ghp_exampleSecretToken123",
		FailureOperation: "Bearer ghp_exampleSecretToken123",
		ObservedAt:       now,
	})

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}
	text := status.RenderText(report)
	for _, body := range []string{string(payload), text} {
		if strings.Contains(body, "ghp_exampleSecretToken123") || strings.Contains(body, "Bearer") {
			t.Fatalf("rendered status leaked failure text: %s", body)
		}
	}
	if !strings.Contains(string(payload), `"last_failure_class": "unknown"`) {
		t.Fatalf("RenderJSON() = %s, want bounded last_failure_class", payload)
	}
}

func TestCollectorTerminalFailureKeepsDisabledInstanceDisabled(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	instance := securityAlertInstance(now)
	instance.Enabled = false
	report := terminalFailureReport(now, instance, collector.TerminalFailure{
		CollectorKind: "security_alert",
		InstanceID:    "security-alert-example",
		FailureClass:  "terminal",
		ObservedAt:    now,
	})

	row := runtimeFor(t, report, "security-alert-example")
	if row.Health != "disabled" {
		t.Fatalf("Health = %q, want disabled", row.Health)
	}
	if proof := proofFor(t, report, "security-alert-example", now); proof.PromotionState != collector.PromotionDisabled {
		t.Fatalf("PromotionState = %q, want disabled", proof.PromotionState)
	}
}

func TestCollectorTerminalFailureWithoutRegisteredInstanceIsIgnored(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	report := terminalFailureReport(now, securityAlertInstance(now), collector.TerminalFailure{
		CollectorKind: "security_alert",
		InstanceID:    "some-other-instance",
		FailureClass:  "terminal",
		ObservedAt:    now,
	})

	for _, row := range collector.RuntimeStatuses(report.CollectorEvidence()) {
		if row.InstanceID == "some-other-instance" {
			t.Fatalf("unregistered failure produced runtime row %+v", row)
		}
	}
}

func TestBuildReportClassifiesOverdueClaimsAsStalled(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			Queue: status.QueueSnapshot{
				Outstanding:   3,
				OverdueClaims: 2,
			},
		},
		status.DefaultOptions(),
	)

	if report.Health.State != "stalled" {
		t.Fatalf("BuildReport().Health.State = %q, want %q", report.Health.State, "stalled")
	}
	if got := strings.Join(report.Health.Reasons, " "); !strings.Contains(got, "overdue claims") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want mention of overdue claims", report.Health.Reasons)
	}
	if got := report.Queue.OverdueClaims; got != 2 {
		t.Fatalf("BuildReport().Queue.OverdueClaims = %d, want 2", got)
	}
}

// domainBacklogsFixture returns n distinct, non-empty domain backlog rows so
// tests can exercise BuildReport's top-N cap (status.go topDomainBacklogs)
// without every row colliding on Domain or Outstanding.
func domainBacklogsFixture(n int) []status.DomainBacklog {
	rows := make([]status.DomainBacklog, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, status.DomainBacklog{
			Domain:      string(rune('a' + i)),
			Outstanding: n - i,
		})
	}
	return rows
}

// TestBuildReportFlagsDomainBacklogTruncation proves BuildReport records that
// DomainBacklogs was capped by opts.DomainLimit (#4045 review: a capped
// backlog list must be distinguishable from a complete one, since a
// downstream composer such as the live evidence bundle route can only avoid
// presenting a partial domain list as complete if BuildReport tells it
// truncation happened).
func TestBuildReportFlagsDomainBacklogTruncation(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf:           time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		DomainBacklogs: domainBacklogsFixture(7),
	}, status.Options{DomainLimit: 5})

	if len(report.DomainBacklogs) != 5 {
		t.Fatalf("len(DomainBacklogs) = %d, want 5 (capped)", len(report.DomainBacklogs))
	}
	if !report.DomainBacklogsTruncated {
		t.Fatal("DomainBacklogsTruncated = false, want true when 7 domains exceed a limit of 5")
	}
	if report.DomainBacklogsLimit != 5 {
		t.Fatalf("DomainBacklogsLimit = %d, want 5", report.DomainBacklogsLimit)
	}
}

// TestBuildReportDoesNotFlagTruncationWhenWithinLimit is the negative
// control: a domain count at or under the limit must not read as truncated.
func TestBuildReportDoesNotFlagTruncationWhenWithinLimit(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf:           time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		DomainBacklogs: domainBacklogsFixture(5),
	}, status.Options{DomainLimit: 5})

	if len(report.DomainBacklogs) != 5 {
		t.Fatalf("len(DomainBacklogs) = %d, want 5", len(report.DomainBacklogs))
	}
	if report.DomainBacklogsTruncated {
		t.Fatal("DomainBacklogsTruncated = true, want false when domain count equals the limit")
	}
}

// TestRenderTextAndJSONIncludeDomainBacklogTruncation proves both operator
// surfaces expose DomainBacklogsTruncated/DomainBacklogsLimit when
// BuildReport capped the domain list (#4045 review: RenderText and
// RenderJSON have separate rendering paths, so a new Report field must
// appear in both; the AWS cloud scan
// truncation fields are the precedent this mirrors).
func TestRenderTextAndJSONIncludeDomainBacklogTruncation(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf:           time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		DomainBacklogs: domainBacklogsFixture(7),
	}, status.Options{DomainLimit: 5})

	text := status.RenderText(report)
	if !strings.Contains(text, "Domain backlogs truncated: limit=5") {
		t.Fatalf("RenderText() = %s, want domain backlog truncation line", text)
	}

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	body := string(payload)
	for _, want := range []string{
		"\"domain_backlogs_truncated\": true",
		"\"domain_backlogs_limit\": 5",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("RenderJSON() = %s, want %q", payload, want)
		}
	}
}

// TestRenderTextAndJSONOmitDomainBacklogTruncationWhenNotTruncated is the
// negative control: neither surface should mention truncation when
// BuildReport did not cap the domain list.
func TestRenderTextAndJSONOmitDomainBacklogTruncationWhenNotTruncated(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf:           time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		DomainBacklogs: domainBacklogsFixture(5),
	}, status.Options{DomainLimit: 5})

	text := status.RenderText(report)
	if strings.Contains(text, "Domain backlogs truncated") {
		t.Fatalf("RenderText() = %s, want no domain backlog truncation line", text)
	}

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	body := string(payload)
	if strings.Contains(body, "domain_backlogs_truncated") || strings.Contains(body, "domain_backlogs_limit") {
		t.Fatalf("RenderJSON() = %s, want no domain backlog truncation fields", payload)
	}
}

// TestBuildReportEscalatesDayStuckPartialScopeToDegraded proves the #10389
// contract: a scope whose last recorded pass was partial for 24 hours or more
// carries a status degraded reason naming the scope and the cause.
func TestBuildReportEscalatesDayStuckPartialScopeToDegraded(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: asOf,
			Queue: status.QueueSnapshot{
				Outstanding: 0,
				InFlight:    0,
				Pending:     0,
				Retrying:    0,
				Failed:      0,
			},
			SupplyChainStuckPartials: []status.SupplyChainStuckPartialScope{
				{
					ScopeID:      "scope-stuck",
					Causes:       []string{"active_expansion_rounds"},
					PartialSince: asOf.Add(-25 * time.Hour),
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "degraded"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q", got, want)
	}
	reasons := strings.Join(report.Health.Reasons, " ")
	if !strings.Contains(reasons, "scope-stuck") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want the stuck scope named", report.Health.Reasons)
	}
	if !strings.Contains(reasons, "active_expansion_rounds") {
		t.Fatalf("BuildReport().Health.Reasons = %v, want the partial cause named", report.Health.Reasons)
	}
}

// TestBuildReportKeepsSubDayPartialScopeHealthy proves the threshold: a scope
// partial for less than 24 hours does not degrade health on its own.
func TestBuildReportKeepsSubDayPartialScopeHealthy(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: asOf,
			SupplyChainStuckPartials: []status.SupplyChainStuckPartialScope{
				{
					ScopeID:      "scope-recent",
					Causes:       []string{"evidence_budget"},
					PartialSince: asOf.Add(-23*time.Hour - 59*time.Minute),
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "healthy"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q (partial for under 24h)", got, want)
	}
}

// TestBuildReportClearsStuckPartialOnCompletePass proves the clearing half: a
// later complete pass removes the scope from the durable stuck set, so health
// no longer names it.
func TestBuildReportClearsStuckPartialOnCompletePass(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf:                     asOf,
			SupplyChainStuckPartials: nil,
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "healthy"; got != want {
		t.Fatalf("BuildReport().Health.State = %q, want %q (no stuck scopes)", got, want)
	}
	for _, reason := range report.Health.Reasons {
		if strings.Contains(reason, "partial") {
			t.Fatalf("BuildReport().Health.Reasons = %v, want no partial reason after the clearing pass", report.Health.Reasons)
		}
	}
}

func stuckPartialScopes(count int, asOf time.Time) []status.SupplyChainStuckPartialScope {
	scopes := make([]status.SupplyChainStuckPartialScope, 0, count)
	// Descending scope ids so the cap must sort before it truncates.
	for i := count - 1; i >= 0; i-- {
		scopes = append(scopes, status.SupplyChainStuckPartialScope{
			ScopeID:      fmt.Sprintf("scope-%04d", i),
			Causes:       []string{"evidence_budget"},
			PartialSince: asOf.Add(-30 * time.Hour),
		})
	}
	return scopes
}

// TestBuildReportBoundsStuckPartialHealthReasons proves one degraded reason per
// stuck scope cannot grow health.reasons without limit: the first
// MaxSupplyChainStuckPartialReasons scopes (scope_id order) are named and one
// summary reason counts the rest.
func TestBuildReportBoundsStuckPartialHealthReasons(t *testing.T) {
	t.Parallel()

	const extra = 25
	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf:                     asOf,
			SupplyChainStuckPartials: stuckPartialScopes(status.MaxSupplyChainStuckPartialReasons+extra, asOf),
		},
		status.DefaultOptions(),
	)

	if got, want := report.Health.State, "degraded"; got != want {
		t.Fatalf("Health.State = %q, want %q", got, want)
	}
	reasons := report.Health.Reasons
	if got, want := len(reasons), status.MaxSupplyChainStuckPartialReasons+1; got != want {
		t.Fatalf("len(Health.Reasons) = %d, want %d (cap plus one summary): %v", got, want, reasons)
	}
	if !strings.Contains(reasons[0], "scope-0000") {
		t.Fatalf("Health.Reasons[0] = %q, want the first scope in scope_id order", reasons[0])
	}
	summary := reasons[len(reasons)-1]
	if want := fmt.Sprintf("and %d more", extra); !strings.Contains(summary, want) {
		t.Fatalf("summary reason = %q, want it to contain %q", summary, want)
	}
}

// TestBuildReportStuckPartialAtTheCapHasNoSummary pins that exactly the cap
// keeps every scope reason and adds no summary reason.
func TestBuildReportStuckPartialAtTheCapHasNoSummary(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf:                     asOf,
			SupplyChainStuckPartials: stuckPartialScopes(status.MaxSupplyChainStuckPartialReasons, asOf),
		},
		status.DefaultOptions(),
	)
	if got, want := len(report.Health.Reasons), status.MaxSupplyChainStuckPartialReasons; got != want {
		t.Fatalf("len(Health.Reasons) = %d, want %d: %v", got, want, report.Health.Reasons)
	}
	for _, reason := range report.Health.Reasons {
		if strings.Contains(reason, " more ") {
			t.Fatalf("unexpected summary reason at the cap: %q", reason)
		}
	}
}
