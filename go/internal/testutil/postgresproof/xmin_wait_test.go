// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func fakeXminProbe(polls, reports *int, canRead bool, counts ...int) xminProbe {
	return xminProbe{
		canReadStats: func(context.Context) (bool, error) { return canRead, nil },
		activeHolders: func(context.Context) (int, error) {
			*polls++
			return counts[min(*polls, len(counts))-1], nil
		},
		report: func(context.Context) string {
			*reports++
			return fakeHolderReport
		},
	}
}

func TestWaitClearXminSucceeds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		counts    []int
		wantPolls int
	}{
		{"clear on first poll", []int{0}, 1},
		{"clear after three polls", []int{2, 1, 0}, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var polls, reports int
			err := waitClearXmin(context.Background(), fakeXminProbe(&polls, &reports, true, tc.counts...),
				time.Minute, time.Millisecond)
			if err != nil {
				t.Fatalf("waitClearXmin() = %v, want nil", err)
			}
			if polls != tc.wantPolls || reports != 0 {
				t.Fatalf("polls=%d reports=%d, want %d and 0", polls, reports, tc.wantPolls)
			}
		})
	}
}

func TestWaitClearXminRejectsUnprivilegedRole(t *testing.T) {
	t.Parallel()
	var polls, reports int
	err := waitClearXmin(context.Background(), fakeXminProbe(&polls, &reports, false, 0),
		time.Minute, time.Millisecond)
	requireWaitError(t, err, "pg_read_all_stats")
	if polls != 0 || reports != 0 {
		t.Fatalf("polls=%d reports=%d, want 0 and 0 when privilege check fails", polls, reports)
	}
}

func TestWaitClearXminTimeoutCarriesReport(t *testing.T) {
	t.Parallel()
	var polls, reports int
	err := waitClearXmin(context.Background(), fakeXminProbe(&polls, &reports, true, 1),
		100*time.Millisecond, time.Millisecond)
	requireWaitError(t, err, "still active after 100ms", fakeHolderReport)
	if polls == 0 || reports != 1 {
		t.Fatalf("polls=%d reports=%d, want >= 1 and 1", polls, reports)
	}
}

func TestWaitClearXminFailsOnQueryErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		broke func(*xminProbe)
	}{
		{"privilege check", func(p *xminProbe) {
			p.canReadStats = func(context.Context) (bool, error) { return false, errFakeQuery }
		}},
		{"holder poll", func(p *xminProbe) {
			p.activeHolders = func(context.Context) (int, error) { return 0, errFakeQuery }
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var polls, reports int
			probe := fakeXminProbe(&polls, &reports, true, 0)
			tc.broke(&probe)
			err := waitClearXmin(context.Background(), probe, time.Minute, time.Millisecond)
			requireWaitError(t, err, "xmin wait:", fakeHolderReport)
			if !errors.Is(err, errFakeQuery) {
				t.Fatalf("error %v must wrap the query failure", err)
			}
		})
	}
}

func TestWaitClearXminFailsWhenCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var polls, reports int
	probe := fakeXminProbe(&polls, &reports, true, 1)
	probe.activeHolders = func(context.Context) (int, error) {
		cancel()
		return 1, nil
	}
	err := waitClearXmin(ctx, probe, time.Minute, time.Minute)
	requireWaitError(t, err, "xmin wait cancelled", fakeHolderReport)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v must wrap context.Canceled", err)
	}
}

func TestHorizonHoldersReportNamesAutovacuumWorkerWithNullXmin(t *testing.T) {
	t.Parallel()
	if !strings.Contains(horizonBackendsQuery, "backend_type = 'autovacuum worker'") {
		t.Fatalf("horizonBackendsQuery must include autovacuum workers with NULL backend_xmin:\n%s", horizonBackendsQuery)
	}
	report := formatHorizonHoldersReport(horizonHolders{
		backends: []backendHolder{{
			pid:         4242,
			backendType: "autovacuum worker",
			state:       "active",
		}},
	})
	if strings.Contains(report, "cause not established") {
		t.Fatalf("report must name the autovacuum worker rather than claiming cause not established:\n%s", report)
	}
	for _, want := range []string{"pid=4242", "backend_type=autovacuum worker", "state=active"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
}

func TestXminHoldersQueryPinsAutovacuumAndPrivilegeGuard(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"pid <> pg_backend_pid()",
		"datname = current_database()",
		"backend_xmin IS NOT NULL",
		"backend_type = 'autovacuum worker'",
	} {
		if !strings.Contains(xminHoldersQuery, want) {
			t.Fatalf("xminHoldersQuery missing %q:\n%s", want, xminHoldersQuery)
		}
	}
	if !strings.Contains(xminReadStatsPrivilegeQuery, "pg_has_role(current_user, 'pg_read_all_stats', 'member')") {
		t.Fatalf("xminReadStatsPrivilegeQuery missing pg_read_all_stats membership check:\n%s", xminReadStatsPrivilegeQuery)
	}
}
