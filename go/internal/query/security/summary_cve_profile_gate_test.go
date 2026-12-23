// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// summaryCVEProfileMaxDBHits returns the pinned per-query PROFILE dbHits
// ceiling for the live security summary/CVE correlation gate (#13214) and
// whether the query name is known. Totals reads ~15 node properties per active
// node (observed 74,994 dbHits at 5,000 nodes in CI #13214, x1.2 headroom =
// 90,000); grouped unscoped drops the category/vuln totals and runs well under
// 95,000. Account-filtered grouped seeks a ~625-node 1/8th partition via
// account_id (20,000). Scoped grouped emits an OR over scalar scope_id and
// unindexed list scope_ids, so Neo4j anchors on record_state across all 4,999
// active nodes before filtering to ~629 matching rows (minimum >= 21,288,
// expected ~22,500-27,000; ceiling = 35,000). CVE cloud-findings ceilings come
// from PR #12423 observations (307 -> 500 unscoped, 234 -> 400 scoped);
// toxic-host lookups are single host_uid seeks (23 -> 40 unscoped, 16 -> 30
// scoped). Untagged so every plain go test run exercises the gate boundaries;
// the live PROFILE test calls the same helper.
func summaryCVEProfileMaxDBHits(name string) (int64, bool) {
	switch name {
	case "summary_totals_unscoped":
		return 90_000, true
	case "summary_grouped_unscoped":
		return 95_000, true
	case "summary_grouped_account_filter":
		return 20_000, true
	case "summary_grouped_scoped":
		return 35_000, true
	case "cve_cloud_findings_unscoped":
		return 500, true
	case "cve_cloud_findings_scoped":
		return 400, true
	case "cve_toxic_hosts_unscoped":
		return 40, true
	case "cve_toxic_hosts_scoped":
		return 30, true
	default:
		return 0, false
	}
}

// mustSummaryCVEProfileMaxDBHits fails closed if a PROFILE query name is
// missing from the pinned dbHits table instead of silently disabling the check.
func mustSummaryCVEProfileMaxDBHits(t *testing.T, name string) int64 {
	t.Helper()
	ceiling, ok := summaryCVEProfileMaxDBHits(name)
	if !ok {
		t.Fatalf("missing pinned PROFILE dbHits ceiling for query %q", name)
	}
	return ceiling
}

// checkSummaryCVEProfileGate enforces the #13214 split latency contract as a
// pure function: p50 stays under the caller budget (strict <), max stays
// under the 2x catastrophic-outlier ceiling (strict <), and PROFILE dbHits
// stay under the pinned per-query ceiling when maxDBHits > 0. It returns nil
// when the sample passes and a descriptive error otherwise.
func checkSummaryCVEProfileGate(label string, p50, maxDur, p50Budget time.Duration, dbHits, maxDBHits int64) error {
	if p50 >= p50Budget {
		return fmt.Errorf("%s: p50 latency %s exceeded budget %s", label, p50, p50Budget)
	}
	if maxBudget := 2 * p50Budget; maxDur >= maxBudget {
		return fmt.Errorf("%s: max latency %s exceeded budget %s", label, maxDur, maxBudget)
	}
	if maxDBHits > 0 && dbHits > maxDBHits {
		return fmt.Errorf("%s: dbHits %d exceeded ceiling %d", label, dbHits, maxDBHits)
	}
	return nil
}

// assertSummaryCVEProfileLatencyGate fails the test when the split gate
// rejects the sample. Call sites keep their PROFILE/handler Logf lines; this
// helper only enforces p50 < budget, max < 2*budget, and the dbHits ceiling.
func assertSummaryCVEProfileLatencyGate(t *testing.T, label string, p50, maxDur, p50Budget time.Duration, dbHits, maxDBHits int64) {
	t.Helper()
	if err := checkSummaryCVEProfileGate(label, p50, maxDur, p50Budget, dbHits, maxDBHits); err != nil {
		t.Fatal(err.Error())
	}
}

func TestSummaryCVEProfileGateP50Boundary(t *testing.T) {
	for _, budget := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond} {
		if err := checkSummaryCVEProfileGate("p50-pass", budget-time.Nanosecond, budget-time.Nanosecond, budget, 0, 0); err != nil {
			t.Fatalf("p50 budget-1ns should pass (budget=%s): %v", budget, err)
		}
		if err := checkSummaryCVEProfileGate("p50-exact", budget, budget-time.Nanosecond, budget, 0, 0); err == nil {
			t.Fatalf("p50 at exact budget should fail (budget=%s)", budget)
		} else if !strings.Contains(err.Error(), "p50") {
			t.Fatalf("p50 failure should name p50 (budget=%s): %v", budget, err)
		}
	}
}

func TestSummaryCVEProfileGateMaxSplit(t *testing.T) {
	for _, budget := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond} {
		p50 := budget - time.Nanosecond
		// #13214 jitter case: max 250.4ms passes once the max ceiling splits to 2x.
		if budget == 250*time.Millisecond {
			if err := checkSummaryCVEProfileGate("jitter", p50, 250400*time.Microsecond, budget, 0, 0); err != nil {
				t.Fatalf("max 250.4ms under 500ms ceiling should pass (budget=%s): %v", budget, err)
			}
		}
		if err := checkSummaryCVEProfileGate("max-pass", p50, 2*budget-time.Nanosecond, budget, 0, 0); err != nil {
			t.Fatalf("max 2*budget-1ns should pass (budget=%s): %v", budget, err)
		}
		if err := checkSummaryCVEProfileGate("max-exact", p50, 2*budget, budget, 0, 0); err == nil {
			t.Fatalf("max at exact 2*budget should fail (budget=%s)", budget)
		} else if !strings.Contains(err.Error(), "max") {
			t.Fatalf("max failure should name max (budget=%s): %v", budget, err)
		}
	}
}

func TestSummaryCVEProfileGateDBHits(t *testing.T) {
	const ceiling = int64(90_000)
	if err := checkSummaryCVEProfileGate("db-pass", time.Millisecond, time.Millisecond, 250*time.Millisecond, ceiling, ceiling); err != nil {
		t.Fatalf("dbHits at exact ceiling should pass: %v", err)
	}
	if err := checkSummaryCVEProfileGate("db-fail", time.Millisecond, time.Millisecond, 250*time.Millisecond, ceiling+1, ceiling); err == nil {
		t.Fatal("dbHits at ceiling+1 should fail")
	} else if !strings.Contains(err.Error(), "dbHits") {
		t.Fatalf("dbHits failure should name dbHits: %v", err)
	}
	if err := checkSummaryCVEProfileGate("db-disabled", time.Millisecond, time.Millisecond, 250*time.Millisecond, ceiling+1, 0); err != nil {
		t.Fatalf("dbHits check with maxDBHits=0 should be disabled: %v", err)
	}
}

func TestSummaryCVEProfileGateAssertPassThrough(t *testing.T) {
	// Exercises the test-failure wrappers on passing samples so the default
	// (untagged) build marks them used; the tagged PROFILE test calls them too.
	assertSummaryCVEProfileLatencyGate(t, "assert-pass", 250*time.Millisecond-time.Nanosecond, 500*time.Millisecond-time.Nanosecond, 250*time.Millisecond, 90_000, mustSummaryCVEProfileMaxDBHits(t, "summary_totals_unscoped"))
	assertSummaryCVEProfileLatencyGate(t, "assert-pass-nodb", time.Millisecond, time.Millisecond, 500*time.Millisecond, 0, 0)
}

func TestSummaryCVEProfileGateDBHitsCeilings(t *testing.T) {
	want := map[string]int64{
		"summary_totals_unscoped":        90_000,
		"summary_grouped_unscoped":       95_000,
		"summary_grouped_account_filter": 20_000,
		"summary_grouped_scoped":         35_000,
		"cve_cloud_findings_unscoped":    500,
		"cve_cloud_findings_scoped":      400,
		"cve_toxic_hosts_unscoped":       40,
		"cve_toxic_hosts_scoped":         30,
	}
	for name, ceiling := range want {
		got, ok := summaryCVEProfileMaxDBHits(name)
		if !ok || got != ceiling {
			t.Fatalf("summaryCVEProfileMaxDBHits(%q) = (%d, %t), want (%d, true)", name, got, ok, ceiling)
		}
	}
	if got, ok := summaryCVEProfileMaxDBHits("unknown_query"); ok || got != 0 {
		t.Fatalf("summaryCVEProfileMaxDBHits(unknown) = (%d, %t), want (0, false)", got, ok)
	}
}
