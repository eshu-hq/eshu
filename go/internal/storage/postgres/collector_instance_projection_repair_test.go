// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestRepairCollectorInstanceProjectionsRepairsAndCountsRacesAndSuppressions(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"a", `{"scan_interval": "2h"}`, sql.NullString{String: `"2h"`, Valid: true}},
				{"b", `{"runtime": "x"}`, sql.NullString{}},
				{"c", `{}`, sql.NullString{}},
			}},
			// b missed and the re-read finds it changed: a race.
			{rows: [][]any{{false}}},
			// c missed and the re-read finds it unchanged and not current: a
			// row trigger dropped the write.
			{rows: [][]any{{true}}},
			// The recount after a pass that saw rows.
			{rows: [][]any{{int64(1)}}},
			// The #11755 acknowledged-disabled candidates: d1 holds two
			// hosted-sensitive classes (one instance), d2 only an
			// insensitive class, d3 one hosted-sensitive class.
			{rows: [][]any{
				{"security_alert", "d1", "vendor_quota_exceeded"},
				{"security_alert", "d1", "vendor_other_failure"},
				{"security_alert", "d2", "auth_denied"},
				{"git", "d3", "vendor_quota_exceeded"},
			}},
		},
		execResults: []sql.Result{fakeRowsAffected{n: 1}, fakeRowsAffected{n: 0}, fakeRowsAffected{n: 0}},
	}
	store := NewWorkflowControlStore(db)

	got, err := store.RepairCollectorInstanceProjections(context.Background())
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if want := (workflow.CollectorInstanceProjectionRepair{Repaired: 1, Raced: 1, Suppressed: 1, NotCurrent: 1, AckedDisabledNotCurrent: 2}); got != want {
		t.Fatalf("repair = %+v, want %+v", got, want)
	}
	if db.queries[0].query != listNotCurrentCollectorInstancesQuery || db.queries[0].args[0] != "" || db.queries[0].args[1] != collectorInstanceProjectionRepairPageSize {
		t.Fatalf("first read = %q %v, want the not-current page from the start", db.queries[0].query, db.queries[0].args)
	}
	if len(db.execs) != 3 {
		t.Fatalf("exec count = %d, want one compare-and-set per row", len(db.execs))
	}
	first := db.execs[0]
	if first.query != repairCollectorInstanceProjectionQuery {
		t.Fatalf("write = %q, want the compare-and-set repair", first.query)
	}
	if first.args[0] != "a" || first.args[1] != false ||
		first.args[2] != (sql.NullInt64{Int64: int64(2 * time.Hour), Valid: true}) ||
		first.args[3] != CollectorInstanceProjectionVersion {
		t.Fatalf("repair args = %v, want a's version-1 projection", first.args)
	}
	if digest, ok := first.args[4].([]byte); !ok || string(digest) != string(collectorInstanceConfigurationSHA256(`{"scan_interval": "2h"}`)) {
		t.Fatalf("repair digest = %x, want the digest of the text the pass read", first.args[4])
	}
	if db.execs[1].args[0] != "b" || db.execs[1].args[1] != true {
		t.Fatalf("second repair args = %v, want b as extension hosted", db.execs[1].args)
	}
	for i, id := range []string{"b", "c"} {
		reread := db.queries[1+i]
		if reread.query != collectorInstanceProjectionSuppressedQuery || reread.args[0] != id {
			t.Fatalf("re-read %d = %q %v, want the suppression re-read of %s", i, reread.query, reread.args, id)
		}
		if digest, ok := reread.args[1].([]byte); !ok || string(digest) != string(db.execs[1+i].args[4].([]byte)) {
			t.Fatalf("re-read %d digest = %x, want the digest its compare-and-set sent", i, reread.args[1])
		}
	}
	if db.queries[3].query != countNotCurrentCollectorInstancesQuery {
		t.Fatalf("recount = %q, want the refused-row count", db.queries[3].query)
	}
	if db.queries[4].query != listAckedDisabledNotCurrentCollectorInstancesQuery {
		t.Fatalf("acknowledged disabled read = %q, want the #11755 candidate read", db.queries[4].query)
	}
}

// TestRepairCollectorInstanceProjectionsCountsOnlyRowsTheReaderRefuses pins the
// recount to the rows reader rule 2 refuses: enabled and not deactivated. The
// sweep itself still lists and repairs every row that is not current.
func TestRepairCollectorInstanceProjectionsCountsOnlyRowsTheReaderRefuses(t *testing.T) {
	t.Parallel()

	compact := func(query string) string { return strings.Join(strings.Fields(query), " ") }
	if got := compact(countNotCurrentCollectorInstancesQuery); !strings.Contains(got,
		"WHERE NOT projection_current AND enabled AND deactivated_at IS NULL") {
		t.Fatalf("recount = %q, want only enabled live rows", got)
	}
	if got := compact(listNotCurrentCollectorInstancesQuery); strings.Contains(got, "enabled") || strings.Contains(got, "deactivated_at") {
		t.Fatalf("sweep list = %q, want every row that is not current", got)
	}
}

// TestRepairCollectorInstanceProjectionsRecordsCanceledOnShutdown pins that a
// pass the coordinator's own shutdown interrupts records outcome canceled,
// leaves the gauge alone, and still returns the error.
func TestRepairCollectorInstanceProjectionsRecordsCanceledOnShutdown(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
	}{
		{name: "shutdown", ctx: ctx, err: fmt.Errorf("driver: %w", context.Canceled)},
		{name: "canceled error on a live context", ctx: context.Background(), err: fmt.Errorf("driver: %w", context.Canceled)},
		{name: "other error on a done context", ctx: ctx, err: errors.New("connection reset")},
	} {
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: tc.err}}}
		store := NewWorkflowControlStore(db)
		store.Instruments = instruments
		if _, err := store.RepairCollectorInstanceProjections(tc.ctx); !errors.Is(err, tc.err) {
			t.Fatalf("%s: error = %v, want %v", tc.name, err, tc.err)
		}
	}
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	passes := map[string]int64{}
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			switch m.Name {
			case "eshu_dp_collector_instance_projection_repair_passes_total":
				for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
					outcome, _ := point.Attributes.Value(telemetry.AttrOutcome("").Key)
					passes[outcome.AsString()] += point.Value
				}
			case "eshu_dp_collector_instance_projection_not_current_rows":
				t.Fatalf("gauge recorded %+v, want no backlog measurement from a failed or canceled pass", m.Data)
			}
		}
	}
	if passes["canceled"] != 1 || passes["error"] != 2 || len(passes) != 2 {
		t.Fatalf("passes = %v, want canceled=1 error=2", passes)
	}
}

func TestRepairCollectorInstanceProjectionsSkipsTheRecountWhenNothingIsStale(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	store := NewWorkflowControlStore(db)
	got, err := store.RepairCollectorInstanceProjections(context.Background())
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if got != (workflow.CollectorInstanceProjectionRepair{}) || len(db.queries) != 1 || len(db.execs) != 0 {
		t.Fatalf("repair = %+v after %d reads and %d writes, want one empty read and nothing else", got, len(db.queries), len(db.execs))
	}
}

func TestRepairCollectorInstanceProjectionsPagesByInstanceID(t *testing.T) {
	t.Parallel()

	full := make([][]any, 0, collectorInstanceProjectionRepairPageSize)
	for i := range collectorInstanceProjectionRepairPageSize {
		full = append(full, []any{fmt.Sprintf("i%04d", i), `{}`, sql.NullString{}})
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: full},
		{rows: [][]any{{"z", `{}`, sql.NullString{}}}},
		{rows: [][]any{{int64(0)}}},
		{},
	}}
	store := NewWorkflowControlStore(db)
	got, err := store.RepairCollectorInstanceProjections(context.Background())
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if got.Repaired != collectorInstanceProjectionRepairPageSize+1 {
		t.Fatalf("repaired = %d, want both pages repaired", got.Repaired)
	}
	if cursor := db.queries[1].args[0]; cursor != full[len(full)-1][0] {
		t.Fatalf("second page cursor = %v, want the last instance id of the first page", cursor)
	}
}

func TestRepairCollectorInstanceProjectionsReturnsWriteErrors(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{"a", `{}`, sql.NullString{}}}}},
		execErrors:     []error{errors.New("boom")},
	}
	store := NewWorkflowControlStore(db)
	if _, err := store.RepairCollectorInstanceProjections(context.Background()); err == nil {
		t.Fatal("RepairCollectorInstanceProjections() error = nil, want the write error")
	}
}
