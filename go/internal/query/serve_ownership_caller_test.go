// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ownershipCallerEmptyRows is an empty canonical-row cursor: the corpus has
// no sealed config snapshot, so the resolver answers ErrNoConfigRepoOwnsBackend.
type ownershipCallerEmptyRows struct{}

func (ownershipCallerEmptyRows) Next() bool        { return false }
func (ownershipCallerEmptyRows) Scan(...any) error { return errors.New("no rows") }
func (ownershipCallerEmptyRows) Err() error        { return nil }
func (ownershipCallerEmptyRows) Close() error      { return nil }

// ownershipCallerEmptyRow is a db.Row that never matches.
type ownershipCallerEmptyRow struct{}

func (ownershipCallerEmptyRow) Scan(...any) error { return errors.New("no rows") }

// ownershipCallerReadStore is a db.ReadStore over an empty corpus. It only
// serves cursor reads; snapshot reads fail because the ownership composition
// root never opens them.
type ownershipCallerReadStore struct{}

func (ownershipCallerReadStore) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return ownershipCallerEmptyRows{}, nil
}

func (ownershipCallerReadStore) QueryRowContext(context.Context, string, ...any) db.Row {
	return ownershipCallerEmptyRow{}
}

func (ownershipCallerReadStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return nil, errors.New("ownership caller probe: no snapshot reads")
}

var _ db.ReadStore = ownershipCallerReadStore{}

// ownershipCallerSampleCount counts canonical-read histogram samples with
// the exact (caller, outcome) tuple.
func ownershipCallerSampleCount(t *testing.T, reader *sdkmetric.ManualReader, wantCaller, wantOutcome string) uint64 {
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

// TestNewOwnershipHandlerEmitsAPITCaller proves the API ownership composition
// root (#10102) wires the backend-ownership resolver with caller=api: a
// canonical read through the handler's TerraformStateBackends resolver —
// built by NewOwnershipHandler, not by hand — records exactly one
// {read=canonical, caller=api, outcome=success} sample. Deleting the Caller
// assignment in NewOwnershipHandler flips the sample to unknown and fails
// this test.
func TestNewOwnershipHandlerEmitsAPITCaller(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	handler := NewOwnershipHandler(nil, nil, ownershipCallerReadStore{}, ProfileLocalFullStack, inst)
	if handler.TerraformStateBackends == nil {
		t.Fatal("TerraformStateBackends = nil, want the wired backend-ownership resolver")
	}
	if _, err := handler.TerraformStateBackends.ResolveConfigCommitForBackend(context.Background(), "s3", "any-hash"); !errors.Is(err, tfstatebackend.ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("ResolveConfigCommitForBackend() error = %v, want ErrNoConfigRepoOwnsBackend on an empty corpus", err)
	}
	if got := ownershipCallerSampleCount(t, reader, "api", "success"); got != 1 {
		t.Fatalf("canonical/api/success count = %d, want 1", got)
	}
}
