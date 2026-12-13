// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status"
)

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
