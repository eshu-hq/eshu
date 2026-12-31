// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func overlayCallerCount(t *testing.T, reader *sdkmetric.ManualReader, wantRead, wantCaller, wantOutcome string) uint64 {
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
				if attrs["read"] == wantRead && attrs["caller"] == wantCaller && attrs["outcome"] == wantOutcome {
					got += point.Count
				}
			}
		}
	}
	return got
}

// backfillCallerFakeDB answers queries from a FIFO script. It exists because
// the shared fakeExecQueryer hard-codes the terraform_remote_state reader
// scan to no rows (see remote_state_fakes_test.go); this seam test needs one
// scripted reader row to reach the canonical owner lookup.
type backfillCallerFakeDB struct {
	responses []queueFakeRows
	idx       int
}

func (d *backfillCallerFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if d.idx >= len(d.responses) {
		return &queueFakeRows{}, nil
	}
	resp := &d.responses[d.idx]
	d.idx++
	if resp.err != nil {
		return nil, resp.err
	}
	return resp, nil
}

func (*backfillCallerFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("backfill caller fake: unexpected write")
}

// backfillCallerReaderRow is one active terraform_remote_state reader row:
// the five columns listActiveTerraformRemoteStateReads scans.
func backfillCallerReaderRow() []any {
	return []any{
		"repo-reader", "scope-reader", "gen-reader", "data.tf",
		[]byte(`[{"data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
			`"remote_state_locator":{"bucket":"tfstate-prod","bucket_is_literal":true,` +
			`"key":"stack-a/terraform.tfstate","key_is_literal":true}}]`),
	}
}

// backfillCallerOwnerRow is one active canonical backend row declaring the
// backend the reader above references: the six columns
// loadCanonicalContexts scans.
func backfillCallerOwnerRow() []any {
	return []any{
		"repo-owner", "scope-owner", "gen-owner",
		time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC), "/repo",
		[]byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"tfstate-prod",` +
			`"bucket_is_literal":true,"key":"stack-a/terraform.tfstate","key_is_literal":true}],` +
			`"terraform_variables":[],"terraform_locals":[]}`),
	}
}

// TestIngestionStoreBackfillStoreEmitsConfiguredCaller proves the #10102
// plumbing through the deferred-backfill seam: an IngestionStore built the
// way production wiring builds it (NewIngestionStore plus the Caller field)
// reports its LoadTerraformRemoteStateIndex reader and canonical owner
// lookups with that caller. Deleting the Caller threading in backfillStore
// flips both samples to unknown and fails this test.
func TestIngestionStoreBackfillStoreEmitsConfiguredCaller(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	fake := &backfillCallerFakeDB{responses: []queueFakeRows{
		{rows: [][]any{backfillCallerReaderRow()}},
		{rows: [][]any{backfillCallerOwnerRow()}},
	}}
	store := NewIngestionStore(fake)
	store.Instruments = inst
	store.TerraformBackendCaller = tfstate.TerraformBackendCallerReducer
	index, err := store.BackfillStore().LoadTerraformRemoteStateIndex(context.Background())
	if err != nil {
		t.Fatalf("LoadTerraformRemoteStateIndex() error = %v, want nil", err)
	}
	if len(index.Reads) != 1 {
		t.Fatalf("index reads = %d, want 1", len(index.Reads))
	}
	if len(index.Owners) == 0 {
		t.Fatal("index owners is empty, want the declared backend resolved")
	}
	// remote_state_readers is the closed read label of the tfstate reader
	// scan (tfstate/remote_state_readers.go); canonical covers the owner
	// lookup the index runs for every read key.
	if got := overlayCallerCount(t, reader, "remote_state_readers", "reducer", "success"); got != 1 {
		t.Fatalf("remote_state_readers/reducer/success count = %d, want 1", got)
	}
	if got := overlayCallerCount(t, reader, "canonical", "reducer", "success"); got != 1 {
		t.Fatalf("canonical/reducer/success count = %d, want 1", got)
	}
}

// TestIngestionStoreBackfillStoreDefaultsToUnknownCaller proves the seam
// reports unknown when production wiring leaves Caller unset, so the
// closed-vocabulary normalization (never a raw or empty label) holds on
// the maintenance path too.
func TestIngestionStoreBackfillStoreDefaultsToUnknownCaller(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	fake := &backfillCallerFakeDB{responses: []queueFakeRows{{}}}
	store := NewIngestionStore(fake)
	store.Instruments = inst
	if _, err := store.BackfillStore().LoadTerraformRemoteStateIndex(context.Background()); err != nil {
		t.Fatalf("LoadTerraformRemoteStateIndex() error = %v, want nil", err)
	}
	if got := overlayCallerCount(t, reader, "remote_state_readers", "unknown", "success"); got != 1 {
		t.Fatalf("remote_state_readers/unknown/success count = %d, want 1", got)
	}
}
