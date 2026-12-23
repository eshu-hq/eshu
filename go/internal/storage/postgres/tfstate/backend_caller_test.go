// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestNormalizeTerraformBackendCaller pins the closed caller vocabulary for
// eshu_dp_terraform_backend_canonical_read_duration_seconds (issue #10102):
// every closed constant round-trips verbatim while "" and arbitrary
// (unbounded, attacker-influenced) strings collapse to unknown, so raw
// caller strings can never reach the histogram as a label.
func TestNormalizeTerraformBackendCaller(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		TerraformBackendCallerAPI,
		TerraformBackendCallerWorkflowCoordinator,
		TerraformBackendCallerReducer,
		TerraformBackendCallerIngester,
		TerraformBackendCallerBootstrapIndex,
		TerraformBackendCallerProjector,
		TerraformBackendCallerUnknown,
	} {
		if got := normalizeTerraformBackendCaller(want); got != want {
			t.Fatalf("normalizeTerraformBackendCaller(%q) = %q, want verbatim %q", want, got, want)
		}
	}

	for _, raw := range []string{
		"",
		"   ",
		"API",
		"workflow_coordinator",
		"some-arbitrary-service",
		"repo-infra",
		"scope:1234",
		"s3://bucket/key",
	} {
		if got := normalizeTerraformBackendCaller(raw); got != TerraformBackendCallerUnknown {
			t.Fatalf("normalizeTerraformBackendCaller(%q) = %q, want %q", raw, got, TerraformBackendCallerUnknown)
		}
	}

	// Leading/trailing whitespace is trimmed like the locator-key
	// normalization, so padded closed values still resolve.
	for _, raw := range []string{"api ", " api", "\treducer\n"} {
		want := map[string]string{"api ": "api", " api": "api", "\treducer\n": "reducer"}[raw]
		if got := normalizeTerraformBackendCaller(raw); got != want {
			t.Fatalf("normalizeTerraformBackendCaller(%q) = %q, want %q", raw, got, want)
		}
	}
}

// callerTuple reads the single expected datapoint and checks the exact
// (read, caller, outcome) tuple.
func callerTuple(t *testing.T, ctx context.Context, reader *sdkmetric.ManualReader, wantRead, wantCaller, wantOutcome string) {
	t.Helper()
	points := sensorPoints(t, ctx, reader)
	if len(points) != 1 {
		t.Fatalf("datapoints = %d, want exactly one sample per call", len(points))
	}
	if got := sensorAttr(points[0], "read"); got != wantRead {
		t.Fatalf("read = %q, want %q", got, wantRead)
	}
	if got := sensorAttr(points[0], "caller"); got != wantCaller {
		t.Fatalf("caller = %q, want %q", got, wantCaller)
	}
	if got := sensorAttr(points[0], "outcome"); got != wantOutcome {
		t.Fatalf("outcome = %q, want %q", got, wantOutcome)
	}
}

func TestBackendCanonicalReadEmitsCallerTuple(t *testing.T) {
	t.Parallel()

	t.Run("canonical success carries api", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		query := PostgresTerraformBackendQuery{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{}}},
			Instruments: sensorInstruments(t, reader),
			Caller:      TerraformBackendCallerAPI,
		}
		if _, err := query.ListTerraformBackendsByLocator(ctx, "s3", "any-hash"); err != nil {
			t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
		}
		callerTuple(t, ctx, reader, "canonical", "api", "success")
	})

	t.Run("canonical error carries workflow-coordinator", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		query := PostgresTerraformBackendQuery{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{err: errors.New("boom")}}},
			Instruments: sensorInstruments(t, reader),
			Caller:      TerraformBackendCallerWorkflowCoordinator,
		}
		if _, err := query.ListTerraformBackendsByLocator(ctx, "s3", "any-hash"); err == nil {
			t.Fatal("ListTerraformBackendsByLocator() error = nil, want query failure")
		}
		callerTuple(t, ctx, reader, "canonical", "workflow-coordinator", "error")
	})

	t.Run("canonical defaults to unknown", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		query := PostgresTerraformBackendQuery{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{}}},
			Instruments: sensorInstruments(t, reader),
		}
		if _, err := query.ListTerraformBackendsByLocator(ctx, "s3", "any-hash"); err != nil {
			t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
		}
		callerTuple(t, ctx, reader, "canonical", "unknown", "success")
	})

	t.Run("state-key read carries reducer", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		query := PostgresTerraformBackendQuery{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{}}},
			Instruments: sensorInstruments(t, reader),
			Caller:      TerraformBackendCallerReducer,
		}
		if _, err := query.ListTerraformBackendsByStateKeys(ctx, sensorStateKeys); err != nil {
			t.Fatalf("ListTerraformBackendsByStateKeys() error = %v, want nil", err)
		}
		callerTuple(t, ctx, reader, "canonical", "reducer", "success")
	})

	t.Run("filtered success carries ingester", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		store := TerraformStateBackendFactReader{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{}, {}}},
			Instruments: sensorInstruments(t, reader),
			Caller:      TerraformBackendCallerIngester,
		}
		_, err := store.TerraformStateCandidates(ctx, terraformstate.DiscoveryQuery{
			BackendFilters: []terraformstate.DiscoveryBackendFilter{{BackendKind: terraformstate.BackendS3}},
		})
		if err != nil {
			t.Fatalf("TerraformStateCandidates() error = %v, want nil", err)
		}
		callerTuple(t, ctx, reader, "filtered", "ingester", "success")
	})

	t.Run("filtered error carries bootstrap-index", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		store := TerraformStateBackendFactReader{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{err: errors.New("boom")}}},
			Instruments: sensorInstruments(t, reader),
			Caller:      TerraformBackendCallerBootstrapIndex,
		}
		_, err := store.TerraformStateCandidates(ctx, terraformstate.DiscoveryQuery{
			BackendFilters: []terraformstate.DiscoveryBackendFilter{{BackendKind: terraformstate.BackendS3}},
		})
		if err == nil {
			t.Fatal("TerraformStateCandidates() error = nil, want query failure")
		}
		callerTuple(t, ctx, reader, "filtered", "bootstrap-index", "error")
	})

	t.Run("remote-state readers scan carries projector", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		query := PostgresTerraformBackendQuery{
			DB: &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{remoteStateReaderRow("repo-reader", "tfstate-prod", true)}},
				{rows: [][]any{remoteStateOwnerRow("repo-owner", variableDefaultBucketOwner)}},
			}},
			Instruments: sensorInstruments(t, reader),
			Caller:      TerraformBackendCallerProjector,
		}
		if _, err := query.LoadTerraformRemoteStateIndex(ctx); err != nil {
			t.Fatalf("LoadTerraformRemoteStateIndex() error = %v, want nil", err)
		}
		points := sensorPoints(t, ctx, reader)
		if len(points) != 2 {
			t.Fatalf("datapoints = %d, want reader scan plus owner lookup", len(points))
		}
		seen := map[string]string{}
		for _, point := range points {
			seen[sensorAttr(point, "read")] = sensorAttr(point, "caller")
			if got := sensorAttr(point, "outcome"); got != "success" {
				t.Fatalf("read %q outcome = %q, want success", sensorAttr(point, "read"), got)
			}
		}
		if seen["remote_state_readers"] != "projector" {
			t.Fatalf("remote_state_readers caller = %q, want projector (all=%v)", seen["remote_state_readers"], seen)
		}
		if seen["canonical"] != "projector" {
			t.Fatalf("canonical caller = %q, want projector (all=%v)", seen["canonical"], seen)
		}
	})

	t.Run("remote-state readers error carries api", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		query := PostgresTerraformBackendQuery{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{err: errors.New("boom")}}},
			Instruments: sensorInstruments(t, reader),
			Caller:      TerraformBackendCallerAPI,
		}
		if _, err := query.LoadTerraformRemoteStateIndex(ctx); err == nil {
			t.Fatal("LoadTerraformRemoteStateIndex() error = nil, want query failure")
		}
		callerTuple(t, ctx, reader, "remote_state_readers", "api", "error")
	})

	t.Run("RecordBackendRead export carries caller", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		inst := sensorInstruments(t, reader)
		RecordBackendRead(ctx, inst, TerraformBackendReadCanonical, TerraformBackendCallerWorkflowCoordinator, time.Now(), false)
		callerTuple(t, ctx, reader, "canonical", "workflow-coordinator", "success")
	})

	t.Run("RecordBackendRead export normalizes raw caller", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		inst := sensorInstruments(t, reader)
		RecordBackendRead(ctx, inst, TerraformBackendReadFiltered, "some-unbounded-caller", time.Now(), true)
		callerTuple(t, ctx, reader, "filtered", "unknown", "error")
	})

	t.Run("RecordBackendRead nil instruments stays silent", func(t *testing.T) {
		t.Parallel()
		RecordBackendRead(context.Background(), nil, TerraformBackendReadCanonical, TerraformBackendCallerAPI, time.Now(), false)
		RecordBackendRead(context.Background(), &telemetry.Instruments{}, TerraformBackendReadCanonical, TerraformBackendCallerAPI, time.Now(), false)
	})
}

// TestEveryCallerConstantReachesEmission proves each production caller
// constant survives field threading to the emitted sample on both the
// canonical query and the filtered reader.
func TestEveryCallerConstantReachesEmission(t *testing.T) {
	t.Parallel()

	callers := []string{
		TerraformBackendCallerAPI,
		TerraformBackendCallerWorkflowCoordinator,
		TerraformBackendCallerReducer,
		TerraformBackendCallerIngester,
		TerraformBackendCallerBootstrapIndex,
		TerraformBackendCallerProjector,
		TerraformBackendCallerUnknown,
	}
	for _, caller := range callers {
		t.Run("canonical/"+caller, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			query := PostgresTerraformBackendQuery{
				DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{}}},
				Instruments: sensorInstruments(t, reader),
				Caller:      caller,
			}
			if _, err := query.ListTerraformBackendsByLocator(ctx, "s3", "any-hash"); err != nil {
				t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
			}
			callerTuple(t, ctx, reader, "canonical", caller, "success")
		})
		t.Run("filtered/"+caller, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			store := TerraformStateBackendFactReader{
				DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{}, {}}},
				Instruments: sensorInstruments(t, reader),
				Caller:      caller,
			}
			_, err := store.TerraformStateCandidates(ctx, terraformstate.DiscoveryQuery{
				BackendFilters: []terraformstate.DiscoveryBackendFilter{{BackendKind: terraformstate.BackendS3}},
			})
			if err != nil {
				t.Fatalf("TerraformStateCandidates() error = %v, want nil", err)
			}
			callerTuple(t, ctx, reader, "filtered", caller, "success")
		})
	}
}
