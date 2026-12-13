// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// canonicalReadOutcomes returns the outcome label of every sample of the
// canonical backend read histogram.
func canonicalReadOutcomes(t *testing.T, reader *sdkmetric.ManualReader) []string {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var outcomes []string
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_terraform_backend_canonical_read_duration_seconds" {
				continue
			}
			for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				if value, ok := point.Attributes.Value("outcome"); ok {
					outcomes = append(outcomes, value.AsString())
				}
			}
		}
	}
	return outcomes
}

// TestListTerraformBackendsByStateKeysReportsTheOverlayReadOutcome pins the
// overlay's unique-key fallback read (#12701): a clean read returns its
// (possibly empty) owner map and records one success sample, and a failed
// read returns the cause wrapped and records one error sample instead.
func TestListTerraformBackendsByStateKeysReportsTheOverlayReadOutcome(t *testing.T) {
	t.Parallel()

	keys := []tfstatebackend.BackendStateKey{{BackendKind: "s3", StateKey: "network/terraform.tfstate"}}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		responses   []queueFakeRows
		wantErr     error
		wantOutcome string
	}{
		// The first query is the active canonical rows, the second the
		// delta-active scope targets.
		{"success", []queueFakeRows{{}, {}}, nil, "success"},
		{"active rows query fails", []queueFakeRows{{err: boom}}, boom, "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader := sdkmetric.NewManualReader()
			instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("overlay-state-key-read-test"))
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			store := NewFactStore(&fakeExecQueryer{queryResponses: tc.responses}).WithInstruments(instruments)
			got, err := TerraformDriftOverlay{Store: store}.ListTerraformBackendsByStateKeys(context.Background(), keys)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want errors.Is(_, %v)", err, tc.wantErr)
			}
			if tc.wantErr == nil && (got == nil || len(got) != 0) {
				t.Fatalf("owners = %#v, want an empty non-nil map", got)
			}
			if tc.wantErr != nil && got != nil {
				t.Fatalf("owners = %#v, want nil on failure", got)
			}
			if outcomes := canonicalReadOutcomes(t, reader); len(outcomes) != 1 || outcomes[0] != tc.wantOutcome {
				t.Fatalf("read outcomes = %v, want exactly [%s]", outcomes, tc.wantOutcome)
			}
		})
	}
}
