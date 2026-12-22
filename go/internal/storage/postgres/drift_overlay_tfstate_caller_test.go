// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// overlayCallerCount counts canonical-read histogram samples matching the
// exact (read, caller, outcome) tuple.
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

var overlayCallerBackendCtx = []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"b1","bucket_is_literal":true,"key":"k1","key_is_literal":true,"region":"us-east-1","region_is_literal":true}],"terraform_variables":[],"terraform_locals":[]}`)

// TestTerraformDriftOverlayFilteredReadEmitsCaller pins the caller dimension
// on the overlay filtered discovery path (issue #10102): the overlay's
// Caller reaches the emitted {read=filtered, caller, outcome} sample, and an
// overlay without Caller emits caller=unknown.
func TestTerraformDriftOverlayFilteredReadEmitsCaller(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	filterQuery := terraformstate.DiscoveryQuery{
		BackendFilters: []terraformstate.DiscoveryBackendFilter{
			{TargetScopeID: "aws-prod", BackendKind: terraformstate.BackendS3, Bucket: "b1", Region: "us-east-1"},
		},
	}

	t.Run("reducer caller on success", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		stub := &discoveryStubDB{responses: []discoveryStubResponse{
			{rows: [][]any{{"repo-a", overlayCallerBackendCtx, "f1", "s1", "g1", "k:f1", false, "backend.tf", now}}},
			{},
			{rows: [][]any{{"repo-a", "/repo", []byte(`[]`), "f2", "s1", "g1", "k:f2", false, "terragrunt.hcl", now}}},
		}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(stub).WithInstruments(inst), Caller: tfstate.TerraformBackendCallerReducer}
		if _, err := overlay.TerraformStateCandidates(context.Background(), filterQuery); err != nil {
			t.Fatalf("TerraformStateCandidates() error = %v, want nil", err)
		}
		if got := overlayCallerCount(t, reader, "filtered", "reducer", "success"); got != 1 {
			t.Fatalf("filtered/reducer/success count = %d, want 1", got)
		}
	})

	t.Run("workflow-coordinator caller on error", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		stub := &discoveryStubDB{responses: []discoveryStubResponse{{err: errors.New("boom")}}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(stub).WithInstruments(inst), Caller: tfstate.TerraformBackendCallerWorkflowCoordinator}
		if _, err := overlay.TerraformStateCandidates(context.Background(), filterQuery); err == nil {
			t.Fatal("TerraformStateCandidates() error = nil, want query failure")
		}
		if got := overlayCallerCount(t, reader, "filtered", "workflow-coordinator", "error"); got != 1 {
			t.Fatalf("filtered/workflow-coordinator/error count = %d, want 1", got)
		}
	})

	t.Run("missing caller emits unknown", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		stub := &discoveryStubDB{responses: []discoveryStubResponse{
			{rows: [][]any{{"repo-a", overlayCallerBackendCtx, "f1", "s1", "g1", "k:f1", false, "backend.tf", now}}},
			{},
			{rows: [][]any{{"repo-a", "/repo", []byte(`[]`), "f2", "s1", "g1", "k:f2", false, "terragrunt.hcl", now}}},
		}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(stub).WithInstruments(inst)}
		if _, err := overlay.TerraformStateCandidates(context.Background(), filterQuery); err != nil {
			t.Fatalf("TerraformStateCandidates() error = %v, want nil", err)
		}
		if got := overlayCallerCount(t, reader, "filtered", "unknown", "success"); got != 1 {
			t.Fatalf("filtered/unknown/success count = %d, want 1", got)
		}
	})
}

// TestTerraformDriftOverlayCanonicalReadEmitsCaller pins the caller dimension
// on the overlay canonical ownership path: a failed canonical scan records
// {read=canonical, caller, outcome=error} with the overlay's Caller.
func TestTerraformDriftOverlayCanonicalReadEmitsCaller(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	stub := &discoveryStubDB{responses: []discoveryStubResponse{{err: errors.New("boom")}}}
	overlay := TerraformDriftOverlay{Store: NewFactStore(stub).WithInstruments(inst), Caller: tfstate.TerraformBackendCallerAPI}
	if _, err := overlay.ListTerraformBackendsByLocator(context.Background(), "s3", "any-hash"); err == nil {
		t.Fatal("ListTerraformBackendsByLocator() error = nil, want query failure")
	}
	if got := overlayCallerCount(t, reader, "canonical", "api", "error"); got != 1 {
		t.Fatalf("canonical/api/error count = %d, want 1", got)
	}
}
