// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestVisibilityCovered(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		stats visibilityStats
		want  bool
	}{
		{"empty heap is not proof", visibilityStats{}, false},
		{"none visible", visibilityStats{RelPages: 12, RelAllVisible: 0}, false},
		{"partially visible", visibilityStats{RelPages: 12, RelAllVisible: 11}, false},
		{"fully visible", visibilityStats{RelPages: 12, RelAllVisible: 12}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.stats.Covered(); got != tc.want {
				t.Fatalf("Covered(%+v) = %v, want %v", tc.stats, got, tc.want)
			}
		})
	}
}

func TestFormatVisibilityReportNamesHolders(t *testing.T) {
	t.Parallel()
	started := sql.NullTime{Time: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), Valid: true}
	report := formatVisibilityReport("supply_chain_impact_canonical_winners",
		visibilityStats{RelPages: 502, RelAllVisible: 0, RelTuples: 2000}, nil,
		horizonHolders{
			backends: []backendHolder{{
				pid: 4242, backendType: "client backend", state: "idle in transaction",
				backendXmin: "9001", backendXid: "9002", xactStart: started,
				waitEvent: "Client:ClientRead", query: "SELECT 1",
			}},
			prepared: []preparedXact{{gid: "stuck-2pc", prepared: started.Time, transaction: "8001"}},
			slots:    []slotHolder{{name: "standby_a", slotType: "physical", xmin: "7001", catalogXmin: "7002"}},
		})
	for _, want := range []string{
		"supply_chain_impact_canonical_winners",
		"relpages=502", "relallvisible=0", "reltuples=2000",
		"possible horizon holders:",
		"pid=4242", "backend_type=client backend", "state=idle in transaction",
		"backend_xmin=9001", "backend_xid=9002", "xact_start=2026-06-01T12:00:00Z",
		"state_change=NULL", "wait_event=Client:ClientRead", "SELECT 1",
		`gid="stuck-2pc"`, "transaction=8001", "prepared=2026-06-01T12:00:00Z",
		"name=standby_a", "slot_type=physical", "xmin=7001", "catalog_xmin=7002",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "cause not established") {
		t.Fatalf("report with holders must not say none was found:\n%s", report)
	}
}

const noHolderLine = "no same-database snapshot, prepared transaction or slot found; cause not established"

func TestFormatVisibilityReportWithoutHolders(t *testing.T) {
	t.Parallel()
	report := formatVisibilityReport("t", visibilityStats{RelPages: 3, RelAllVisible: 1}, nil, horizonHolders{})
	if !strings.Contains(report, noHolderLine) {
		t.Fatalf("report must say no holder was found:\n%s", report)
	}
}

// A holder list that could not be read proves nothing about holders, and a
// pg_class read that failed has no coverage numbers to print.
func TestFormatVisibilityReportWithReadFailures(t *testing.T) {
	t.Parallel()
	report := formatVisibilityReport("t", visibilityStats{}, errors.New("stats boom"),
		horizonHolders{failures: []string{"pg_replication_slots read failed: slots boom"}})
	for _, want := range []string{"pg_class t: read failed: stats boom", "slots boom"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
	for _, unwanted := range []string{"cause not established", "relpages=0"} {
		if strings.Contains(report, unwanted) {
			t.Fatalf("report must not contain %q:\n%s", unwanted, report)
		}
	}
}

func TestFormatVisibilityReportCapsRows(t *testing.T) {
	t.Parallel()
	var holders horizonHolders
	for i := range visibilityReportMaxRows + 1 {
		holders.prepared = append(holders.prepared, preparedXact{gid: fmt.Sprintf("gid-%03d", i)})
	}
	report := formatVisibilityReport("t", visibilityStats{RelPages: 1}, nil, holders)
	if got := strings.Count(report, "prepared transaction gid="); got != visibilityReportMaxRows {
		t.Fatalf("report lists %d rows, want %d:\n%s", got, visibilityReportMaxRows, report)
	}
	if !strings.Contains(report, "more prepared transaction rows omitted") {
		t.Fatalf("report must say rows were omitted:\n%s", report)
	}
}

func TestVisibilityDiagnosticsContextIsBoundedAfterCancel(t *testing.T) {
	t.Parallel()
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	ctx, cancel := diagnosticsContext(parent)
	defer cancel()
	if err := ctx.Err(); err != nil {
		t.Fatalf("diagnostics context inherited the cancellation: %v", err)
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > visibilityDiagnosticsTimeout {
		t.Fatalf("deadline=%v ok=%v, want one within %s", deadline, ok, visibilityDiagnosticsTimeout)
	}
}

func TestCheckVisibilityRelkind(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"r", "m"} {
		if err := checkVisibilityRelkind("t", kind); err != nil {
			t.Errorf("checkVisibilityRelkind(%q) = %v, want nil", kind, err)
		}
	}
	for _, kind := range []string{"p", "v", "i", "f", "t"} {
		err := checkVisibilityRelkind("t", kind)
		if err == nil || !strings.Contains(err.Error(), `relkind "`+kind+`"`) {
			t.Errorf("checkVisibilityRelkind(%q) = %v, want an error naming the relkind", kind, err)
		}
	}
}

func TestQuoteQualifiedName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"winners":        `"winners"`,
		"public.winners": `"public"."winners"`,
		"user":           `"user"`,
	} {
		if got := quoteQualifiedName(in); got != want {
			t.Errorf("quoteQualifiedName(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestValidateVisibilityTable(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"winners", "public.winners", "supply_chain_impact_canonical_winners"} {
		if err := validateVisibilityTable(ok); err != nil {
			t.Errorf("validateVisibilityTable(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "a;DROP TABLE x", `"quoted"`, "a b", "a.b.c", "A", "winners\n; DROP TABLE x", "winners\n"} {
		if err := validateVisibilityTable(bad); err == nil {
			t.Errorf("validateVisibilityTable(%q) = nil, want error", bad)
		}
	}
}
