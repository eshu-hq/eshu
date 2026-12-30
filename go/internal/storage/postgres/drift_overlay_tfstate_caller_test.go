// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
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
	filterQuery := coretfstate.DiscoveryQuery{
		BackendFilters: []coretfstate.DiscoveryBackendFilter{
			{TargetScopeID: "aws-prod", BackendKind: coretfstate.BackendS3, Bucket: "b1", Region: "us-east-1"},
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

// TestConfigStateDriftRuntimeTriggerCarriesCallerToOverlayRead proves the
// #10102 threading through the trigger: loadRepoConfigReopenPlan builds its
// TerraformDriftOverlay with the trigger's Caller, so the canonical backend
// read the reopen evaluation runs reports the service label. Deleting the
// Caller assignment at the overlay construction in drift_runtime_trigger.go
// flips the sample to unknown and fails this test.
func TestConfigStateDriftRuntimeTriggerCarriesCallerToOverlayRead(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	fakeDB := newRepoDriftFakeDB()
	snap, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://tf-prod/app.tfstate", nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope() error = %v, want nil", err)
	}
	fakeDB.scopeKinds[snap.ScopeID] = string(scope.KindStateSnapshot)
	fakeDB.activeGen[snap.ScopeID] = "sg-1"
	repoScope := "repo:github.com/example/app"
	fakeDB.scopeKinds[repoScope] = string(scope.KindRepository)
	fakeDB.activeGen[repoScope] = "repo-gen-1"
	fakeDB.files = []repoDriftFakeFile{{
		factID: "f-1", scopeID: repoScope, generationID: "repo-gen-1",
		stableFactKey: "file:main.tf", repoID: "repo", relativePath: "main.tf",
		observedAt: now,
		contextJSON: `{"terraform_backends":[{"backend_kind":"s3","bucket":"tf-prod",` +
			`"bucket_is_literal":true,"key":"app.tfstate","key_is_literal":true,` +
			`"region":"us-east-1","region_is_literal":true}],"terraform_resources":[],` +
			`"terraform_variables":[],"terraform_locals":[]}`,
	}}

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	trigger := ConfigStateDriftRuntimeTrigger{
		Queue:       reducerqueue.NewReducerQueue(fakeDB, "", 0),
		DB:          fakeDB,
		Instruments: inst,
		Caller:      tfstate.TerraformBackendCallerIngester,
	}
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoScope, "repo-gen-1"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository() error = %v, want nil", err)
	}
	if got := overlayCallerCount(t, reader, "canonical", "ingester", "success"); got != 1 {
		t.Fatalf("canonical/ingester/success count = %d, want 1", got)
	}
}

// TestTerraformDriftOverlayLocatorReadEmitsCallerSuccess pins the caller
// dimension on a clean overlay canonical ownership read (issue #10102): the
// first query serves the active canonical rows and the second the
// delta-active scope targets, so an empty corpus still records exactly one
// {read=canonical, caller, outcome=success} sample with the overlay's Caller.
func TestTerraformDriftOverlayLocatorReadEmitsCallerSuccess(t *testing.T) {
	t.Parallel()

	t.Run("wired caller on success", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		fake := &fakeExecQueryer{queryResponses: []queueFakeRows{{}, {}}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(fake).WithInstruments(inst), Caller: tfstate.TerraformBackendCallerReducer}
		got, err := overlay.ListTerraformBackendsByLocator(context.Background(), "s3", "any-hash")
		if err != nil {
			t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
		}
		if len(got) != 0 {
			t.Fatalf("ListTerraformBackendsByLocator() = %#v, want no rows on an empty corpus", got)
		}
		if got := overlayCallerCount(t, reader, "canonical", "reducer", "success"); got != 1 {
			t.Fatalf("canonical/reducer/success count = %d, want 1", got)
		}
	})

	t.Run("missing caller on success emits unknown", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		fake := &fakeExecQueryer{queryResponses: []queueFakeRows{{}, {}}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(fake).WithInstruments(inst)}
		if _, err := overlay.ListTerraformBackendsByLocator(context.Background(), "s3", "any-hash"); err != nil {
			t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
		}
		if got := overlayCallerCount(t, reader, "canonical", "unknown", "success"); got != 1 {
			t.Fatalf("canonical/unknown/success count = %d, want 1", got)
		}
	})

	t.Run("decode error records outcome error", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
		fake := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"repo-a", "scope-a", "gen-1", now, "", []byte("[invalid"), "f1", "k:f1", false, "backend.tf"}}},
			{},
		}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(fake).WithInstruments(inst), Caller: tfstate.TerraformBackendCallerReducer}
		if _, err := overlay.ListTerraformBackendsByLocator(context.Background(), "s3", "any-hash"); err == nil {
			t.Fatal("ListTerraformBackendsByLocator() error = nil, want decode error")
		}
		if got := overlayCallerCount(t, reader, "canonical", "reducer", "error"); got != 1 {
			t.Fatalf("canonical/reducer/error count = %d, want 1", got)
		}
		if got := overlayCallerCount(t, reader, "canonical", "reducer", "success"); got != 0 {
			t.Fatalf("canonical/reducer/success count = %d, want 0", got)
		}
	})
}

// TestTerraformDriftOverlayStateKeysReadEmitsCaller pins the caller dimension
// on the overlay unique-key fallback path (issue #10102): a clean read
// records {read=canonical, caller, outcome=success} with the overlay's
// Caller, and an overlay without Caller reports unknown.
func TestTerraformDriftOverlayStateKeysReadEmitsCaller(t *testing.T) {
	t.Parallel()

	keys := []tfstatebackend.BackendStateKey{{BackendKind: "s3", StateKey: "network/terraform.tfstate"}}

	t.Run("wired caller on success", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		fake := &fakeExecQueryer{queryResponses: []queueFakeRows{{}, {}}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(fake).WithInstruments(inst), Caller: tfstate.TerraformBackendCallerProjector}
		got, err := overlay.ListTerraformBackendsByStateKeys(context.Background(), keys)
		if err != nil {
			t.Fatalf("ListTerraformBackendsByStateKeys() error = %v, want nil", err)
		}
		if len(got) != 0 {
			t.Fatalf("ListTerraformBackendsByStateKeys() = %#v, want an empty map on an empty corpus", got)
		}
		if got := overlayCallerCount(t, reader, "canonical", "projector", "success"); got != 1 {
			t.Fatalf("canonical/projector/success count = %d, want 1", got)
		}
	})

	t.Run("missing caller on success emits unknown", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		fake := &fakeExecQueryer{queryResponses: []queueFakeRows{{}, {}}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(fake).WithInstruments(inst)}
		if _, err := overlay.ListTerraformBackendsByStateKeys(context.Background(), keys); err != nil {
			t.Fatalf("ListTerraformBackendsByStateKeys() error = %v, want nil", err)
		}
		if got := overlayCallerCount(t, reader, "canonical", "unknown", "success"); got != 1 {
			t.Fatalf("canonical/unknown/success count = %d, want 1", got)
		}
	})

	t.Run("decode error records outcome error", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
		fake := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"repo-a", "scope-a", "gen-1", now, "", []byte("[invalid"), "f1", "k:f1", false, "backend.tf"}}},
			{},
		}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(fake).WithInstruments(inst), Caller: tfstate.TerraformBackendCallerProjector}
		if _, err := overlay.ListTerraformBackendsByStateKeys(context.Background(), keys); err == nil {
			t.Fatal("ListTerraformBackendsByStateKeys() error = nil, want decode error")
		}
		if got := overlayCallerCount(t, reader, "canonical", "projector", "error"); got != 1 {
			t.Fatalf("canonical/projector/error count = %d, want 1", got)
		}
		if got := overlayCallerCount(t, reader, "canonical", "projector", "success"); got != 0 {
			t.Fatalf("canonical/projector/success count = %d, want 0", got)
		}
	})
}
