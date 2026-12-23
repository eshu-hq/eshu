// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// coordinatorCallerRows is an empty cursor: the corpus has no canonical
// backend rows, so the read succeeds with no matches.
type coordinatorCallerRows struct{}

func (coordinatorCallerRows) Next() bool        { return false }
func (coordinatorCallerRows) Scan(...any) error { return errors.New("no rows") }
func (coordinatorCallerRows) Err() error        { return nil }
func (coordinatorCallerRows) Close() error      { return nil }

// coordinatorCallerTx routes snapshot reads through the parent fake.
type coordinatorCallerTx struct{ parent *coordinatorCallerFakeDB }

func (t *coordinatorCallerTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.parent.QueryContext(ctx, query, args...)
}

func (*coordinatorCallerTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("coordinator caller probe: unexpected write")
}

func (*coordinatorCallerTx) Commit() error   { return nil }
func (*coordinatorCallerTx) Rollback() error { return nil }

// coordinatorCallerFakeDB answers every read with an empty corpus.
type coordinatorCallerFakeDB struct{}

func (*coordinatorCallerFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return coordinatorCallerRows{}, nil
}

func (*coordinatorCallerFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("coordinator caller probe: unexpected write")
}

func (d *coordinatorCallerFakeDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &coordinatorCallerTx{parent: d}, nil
}

// coordinatorCallerSampleCount counts canonical-read histogram samples with
// the exact (caller, outcome) tuple.
func coordinatorCallerSampleCount(t *testing.T, reader *sdkmetric.ManualReader, wantCaller, wantOutcome string) uint64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var got uint64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_terraform_backend_canonical_read_duration_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			for _, point := range hist.DataPoints {
				attrs := map[string]string{}
				for _, attr := range point.Attributes.ToSlice() {
					attrs[string(attr.Key)] = attr.Value.AsString()
				}
				if attrs["read"] == "canonical" && attrs["caller"] == wantCaller && attrs["outcome"] == wantOutcome {
					got += point.Count
				}
			}
		}
	}
	return got
}

// TestCoordinatorTerraformBackendFactsEmitsWorkflowCoordinatorCaller proves
// the workflow-coordinator planner wiring (#10102) carries
// caller=workflow-coordinator: the overlay built by
// newCoordinatorTerraformBackendFacts — the helper the service runner calls —
// records exactly one {read=canonical, caller=workflow-coordinator,
// outcome=success} sample on a clean read. Deleting the Caller assignment in
// the helper flips the sample to unknown and fails this test.
func TestCoordinatorTerraformBackendFactsEmitsWorkflowCoordinatorCaller(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	overlay := newCoordinatorTerraformBackendFacts(&coordinatorCallerFakeDB{}, inst, nil)
	if overlay.Caller != postgres.TerraformBackendCallerWorkflowCoordinator {
		t.Fatalf("overlay Caller = %q, want %q", overlay.Caller, tfstate.TerraformBackendCallerWorkflowCoordinator)
	}
	got, err := overlay.ListTerraformBackendsByLocator(context.Background(), "s3", "any-hash")
	if err != nil {
		t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListTerraformBackendsByLocator() = %#v, want no rows on an empty corpus", got)
	}
	if got := coordinatorCallerSampleCount(t, reader, "workflow-coordinator", "success"); got != 1 {
		t.Fatalf("canonical/workflow-coordinator/success count = %d, want 1", got)
	}
}
