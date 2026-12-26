// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

type fakeMaintGate struct {
	reason   string
	err      error
	cancel   context.CancelFunc
	calls    atomic.Int32
	released atomic.Int32
}

func (f *fakeMaintGate) Acquire(context.Context, string) (func(), string, error) {
	f.calls.Add(1)
	if f.cancel != nil {
		defer f.cancel()
	}
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

func TestArgoCDRunGatedOnceAllBranches(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("probe boom")
	// nil gate reaches RunOnce, which errors on the missing DB.
	m := &ArgoCDManifestScopeIndexMaintainer{}
	if _, err := m.runGatedOnce(context.Background()); err == nil {
		t.Fatal("nil gate: want RunOnce DB error")
	}
	// Paused (err == nil): clean skip, no DB error, no release.
	for _, reason := range []string{"index_build", "replay_lag", "concurrency_limit"} {
		gate := &fakeMaintGate{reason: reason}
		mm := &ArgoCDManifestScopeIndexMaintainer{Gate: gate}
		if _, err := mm.runGatedOnce(context.Background()); err != nil || gate.released.Load() != 0 {
			t.Fatalf("%s: err=%v released=%d", reason, err, gate.released.Load())
		}
	}
	// Probe error with live ctx: clean skip.
	gate := &fakeMaintGate{err: probeErr}
	mm := &ArgoCDManifestScopeIndexMaintainer{Gate: gate}
	if _, err := mm.runGatedOnce(context.Background()); err != nil {
		t.Fatalf("probe error: err=%v", err)
	}
	// Canceled ctx with gate error surfaces ctx.Err().
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mm = &ArgoCDManifestScopeIndexMaintainer{Gate: &fakeMaintGate{err: probeErr}}
	if _, err := mm.runGatedOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: err=%v", err)
	}
	// Admitted: RunOnce runs (DB error) and release is called.
	gate = &fakeMaintGate{}
	mm = &ArgoCDManifestScopeIndexMaintainer{Gate: gate}
	if _, err := mm.runGatedOnce(context.Background()); err == nil || gate.released.Load() != 1 {
		t.Fatalf("admitted: err=%v released=%d, want DB error + 1 release", err, gate.released.Load())
	}
}

func TestArgoCDMaintainerRunPausesOnGate(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"index_build", "replay_lag", "probe_error", "concurrency_limit"} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		gate := &fakeMaintGate{reason: reason, cancel: cancel}
		m := &ArgoCDManifestScopeIndexMaintainer{Gate: gate, IdlePollInterval: time.Millisecond, FastPollInterval: time.Millisecond}
		err := m.Run(ctx)
		cancel()
		if err == nil {
			t.Fatalf("%s: Run err = nil, want ctx error (paused pass must not reach DB)", reason)
		}
		if gate.calls.Load() != 1 {
			t.Fatalf("%s: gate calls = %d, want 1", reason, gate.calls.Load())
		}
	}
}

func TestValidateGenerationInputUnfencedFilesystemDeltaContract(t *testing.T) {
	t.Parallel()

	baseScope := scope.IngestionScope{
		ScopeID:       "scope-fs",
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "repo-fs",
	}
	unfencedDelta := scope.ScopeGeneration{
		GenerationID: "gen-fs-delta",
		ScopeID:      "scope-fs",
		ObservedAt:   time.Now().UTC(),
		IngestedAt:   time.Now().UTC(),
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
		IsDelta:      true,
	}
	if err := ValidateGenerationInput(baseScope, unfencedDelta); err != nil {
		t.Fatalf("ValidateGenerationInput(unfenced delta) error = %v, want nil", err)
	}

	fencedMissingBaseline := unfencedDelta
	fencedMissingBaseline.SourceCommitSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := ValidateGenerationInput(baseScope, fencedMissingBaseline); err == nil {
		t.Fatal("ValidateGenerationInput(commit-backed delta without baseline) error = nil, want error")
	}
}
