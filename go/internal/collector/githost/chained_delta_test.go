// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type capabilityFakeSatellite struct {
	capabilities []string
	readyErr     error
	readyCalls   atomic.Int64
	mu           sync.Mutex
	streamReqs   []gitsatellite.CollectRequest
}

func (f *capabilityFakeSatellite) VerifyReadiness(context.Context) (gitsatellite.VersionInfo, error) {
	f.readyCalls.Add(1)
	if f.readyErr != nil {
		return gitsatellite.VersionInfo{}, f.readyErr
	}
	return gitsatellite.VersionInfo{
		Version:         "0.2.0",
		ProtocolVersion: "collector-sdk/v1alpha4",
		Capabilities:    append([]string(nil), f.capabilities...),
	}, nil
}

func (f *capabilityFakeSatellite) StreamRepository(_ context.Context, req gitsatellite.CollectRequest) (collector.CollectedGeneration, error) {
	f.mu.Lock()
	f.streamReqs = append(f.streamReqs, req)
	f.mu.Unlock()
	if req.OnTerminal != nil {
		req.OnTerminal(gitsatellite.TerminalMetadata{FactCount: 1, FreshnessHint: "hint-cap"})
	}
	return collector.FactsFromSlice(req.Scope, req.Generation, []facts.Envelope{
		{
			FactID:        "f1",
			ScopeID:       req.Scope.ScopeID,
			GenerationID:  req.Generation.GenerationID,
			FactKind:      "repository",
			StableFactKey: "repository:r1",
		},
	}), nil
}

func drainGitSource(t *testing.T, source *GitSource) ([]collector.CollectedGeneration, error) {
	t.Helper()
	var gens []collector.CollectedGeneration
	for {
		gen, ok, err := source.Next(context.Background())
		if err != nil {
			return gens, err
		}
		if !ok {
			return gens, nil
		}
		for range gen.Facts {
		}
		if err := gen.FactStreamErr(); err != nil {
			return gens, err
		}
		gens = append(gens, gen)
	}
}

func basenames(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, filepath.Base(p))
	}
	return out
}

func TestGitHostIdlePollSpawnsZeroSatellites(t *testing.T) {
	t.Parallel()

	t.Run("native_selector_at_active_head", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		config.ReconcileInterval = 0
		config.Repositories = []string{"org/repo"}
		resolver := &stubGitHostBaselineResolver{
			baseline: scope.DeltaSyncBaseline{
				ActiveCommitSHA:              f.head,
				ActiveIsDelta:                true,
				NewestActivatedFullCommitSHA: f.full,
			},
		}
		sat := &capabilityFakeSatellite{capabilities: []string{gitsatellite.CapabilityIncrementalDelta}}
		source := &GitSource{
			Component: "collector-git",
			Selector: &NativeRepositorySelector{
				Config:           config,
				Logger:           discardTestLogger(),
				BaselineResolver: resolver,
			},
			Satellite:       sat,
			SnapshotWorkers: 1,
		}
		gens, err := drainGitSource(t, source)
		if err != nil {
			t.Fatalf("drainGitSource() error = %v", err)
		}
		if len(gens) != 0 {
			t.Fatalf("len(gens) = %d, want 0 on idle poll", len(gens))
		}
		if got := sat.readyCalls.Load(); got != 0 {
			t.Fatalf("VerifyReadiness calls = %d, want 0 on idle poll", got)
		}
	})

	t.Run("webhook_selector_empty_queue", func(t *testing.T) {
		t.Parallel()
		sat := &capabilityFakeSatellite{capabilities: []string{gitsatellite.CapabilityIncrementalDelta}}
		source := &GitSource{
			Component: "collector-git",
			Selector: WebhookTriggerRepositorySelector{
				Config: reconcileHostConfig(t.TempDir()),
				Store:  &stubGitHostWebhookStore{},
				Owner:  "collector-git",
				Logger: discardTestLogger(),
			},
			Satellite:       sat,
			SnapshotWorkers: 1,
		}
		gens, err := drainGitSource(t, source)
		if err != nil {
			t.Fatalf("drainGitSource() error = %v", err)
		}
		if len(gens) != 0 {
			t.Fatalf("len(gens) = %d, want 0", len(gens))
		}
		if got := sat.readyCalls.Load(); got != 0 {
			t.Fatalf("VerifyReadiness calls = %d, want 0 on empty webhook poll", got)
		}
	})
}

func TestGitHostChainedDeltaAndReposDirForwarding(t *testing.T) {
	t.Parallel()

	t.Run("webhook_chained_delta_uses_incremental_active_to_head_and_forwards_repos_dir", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		resolver := &stubGitHostBaselineResolver{baseline: f.chainBaseline()}
		sat := &capabilityFakeSatellite{capabilities: []string{gitsatellite.CapabilityIncrementalDelta}}

		var syncLog bytes.Buffer
		source := &GitSource{
			Component: "collector-git",
			Selector: WebhookTriggerRepositorySelector{
				Config:           config,
				Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
				Owner:            "collector-git",
				Logger:           slog.New(slog.NewTextHandler(&syncLog, &slog.HandlerOptions{Level: slog.LevelInfo})),
				BaselineResolver: resolver,
			},
			SnapshotOptions: SatelliteOptions{ReposDir: reposDir},
			Satellite:       sat,
			SnapshotWorkers: 1,
		}
		gens, err := drainGitSource(t, source)
		if err != nil {
			t.Fatalf("drainGitSource() error = %v", err)
		}
		if !strings.Contains(syncLog.String(), "delta_incremental=true") {
			t.Fatalf("incremental sync log missing delta_incremental=true: %s", syncLog.String())
		}
		if len(gens) != 1 {
			t.Fatalf("len(gens) = %d, want 1", len(gens))
		}
		if got := sat.readyCalls.Load(); got != 1 {
			t.Fatalf("VerifyReadiness calls = %d, want 1", got)
		}
		if len(sat.streamReqs) != 1 {
			t.Fatalf("streamReqs = %d, want 1", len(sat.streamReqs))
		}
		req := sat.streamReqs[0]
		if !req.DeltaIncremental {
			t.Fatal("req.DeltaIncremental = false, want true")
		}
		if req.ReposDir != reposDir {
			t.Fatalf("req.ReposDir = %q, want %q", req.ReposDir, reposDir)
		}
		// Incremental diff active(c1)..head(C) touches a, b, d, f and deletes e.
		if got, want := basenames(req.FileTargets), []string{"a", "b", "d", "f"}; !slices.Equal(got, want) {
			t.Fatalf("FileTargets = %v, want incremental %v", got, want)
		}
		if got, want := req.DeletedRelativePaths, []string{"e"}; !slices.Equal(got, want) {
			t.Fatalf("DeletedRelativePaths = %v, want %v", got, want)
		}
		if req.DeltaBaselineCommitSHA != f.active || req.DeltaUnionBaseCommitSHA != f.full {
			t.Fatalf("delta commits = (%q, %q), want (%q, %q)", req.DeltaBaselineCommitSHA, req.DeltaUnionBaseCommitSHA, f.active, f.full)
		}
	})

	t.Run("full_snapshot_forwards_repos_dir_without_delta_incremental", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		config.ReconcileInterval = 0
		config.Repositories = []string{"org/repo"}
		sat := &capabilityFakeSatellite{capabilities: []string{gitsatellite.CapabilityIncrementalDelta}}
		source := &GitSource{
			Component: "collector-git",
			Selector: &NativeRepositorySelector{
				Config:           config,
				Logger:           discardTestLogger(),
				BaselineResolver: &stubGitHostBaselineResolver{}, // empty baseline -> full snapshot
			},
			SnapshotOptions: SatelliteOptions{ReposDir: reposDir},
			Satellite:       sat,
			SnapshotWorkers: 1,
		}
		if _, err := drainGitSource(t, source); err != nil {
			t.Fatalf("drainGitSource() error = %v", err)
		}
		if len(sat.streamReqs) != 1 {
			t.Fatalf("streamReqs = %d, want 1", len(sat.streamReqs))
		}
		req := sat.streamReqs[0]
		if req.DeltaIncremental {
			t.Fatal("full snapshot got DeltaIncremental=true, want false")
		}
		if req.ReposDir != reposDir {
			t.Fatalf("full snapshot ReposDir = %q, want %q", req.ReposDir, reposDir)
		}
	})

	t.Run("readiness_error_fails_closed_in_startStream", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		resolver := &stubGitHostBaselineResolver{baseline: f.chainBaseline()}
		sat := &capabilityFakeSatellite{readyErr: errors.New("satellite binary missing")}

		source := &GitSource{
			Component: "collector-git",
			Selector: WebhookTriggerRepositorySelector{
				Config:           config,
				Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
				Owner:            "collector-git",
				Logger:           discardTestLogger(),
				BaselineResolver: resolver,
			},
			Satellite:       sat,
			SnapshotWorkers: 1,
		}
		_, err := drainGitSource(t, source)
		if err == nil {
			t.Fatal("drainGitSource() error = nil, want readiness failure")
		}
		if len(sat.streamReqs) != 0 {
			t.Fatalf("streamReqs = %d, want 0 when readiness fails", len(sat.streamReqs))
		}
	})
}

func TestGitHostIncrementalDeltaValvesAndChainDepth(t *testing.T) {
	t.Parallel()

	t.Run("chain_depth_bound_and_lookup_error", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			depth       int
			depthErr    error
			wantDelta   bool
			wantReason  string
			wantMetricN int64
		}{
			{name: "depth_31_stays_incremental", depth: 31, wantDelta: true},
			{name: "depth_32_forces_full", depth: 32, wantDelta: false, wantReason: deltaFallbackDeltaChainDepthExceeded, wantMetricN: 1},
			{name: "depth_lookup_error_forces_full", depthErr: errors.New("db timeout"), wantDelta: false, wantReason: deltaFallbackBaselineLookupError, wantMetricN: 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newGitHostFixture(t)
				reposDir := t.TempDir()
				f.placeInReposDir(t, reposDir, "org/repo")
				config := reconcileHostConfig(reposDir)
				config.ReconcileInterval = 0
				config.Repositories = []string{"org/repo"}

				reader := sdkmetric.NewManualReader()
				mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
				defer func() { _ = mp.Shutdown(context.Background()) }()
				instruments, err := telemetry.NewInstruments(mp.Meter("test"))
				if err != nil {
					t.Fatalf("NewInstruments: %v", err)
				}

				baseStub := &stubGitHostBaselineResolver{
					baseline: f.chainBaseline(),
					depth:    tc.depth,
					depthErr: tc.depthErr,
				}
				selector := &NativeRepositorySelector{
					Config:           config,
					Logger:           discardTestLogger(),
					BaselineResolver: &stubGitHostDepthResolver{stubGitHostBaselineResolver: baseStub},
					Instruments:      instruments,
				}
				batch, err := selector.SelectRepositories(context.Background())
				if err != nil {
					t.Fatalf("SelectRepositories() error = %v", err)
				}
				if len(batch.Repositories) != 1 {
					t.Fatalf("len(Repositories) = %d, want 1", len(batch.Repositories))
				}
				got := batch.Repositories[0]
				if got.Delta != tc.wantDelta || got.DeltaIncremental != tc.wantDelta {
					t.Fatalf("Delta=%v DeltaIncremental=%v, want %v", got.Delta, got.DeltaIncremental, tc.wantDelta)
				}
				if tc.wantReason != "" {
					if n := sumInt64CounterByAttr(t, reader, "eshu_dp_collector_delta_baseline_fallback_total", telemetry.MetricDimensionSkipReason, tc.wantReason); n != tc.wantMetricN {
						t.Fatalf("fallback metric{%s} = %d, want %d", tc.wantReason, n, tc.wantMetricN)
					}
				}
			})
		}
	})

	t.Run("cumulative_50_percent_valve_forces_full", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		for i := range 6 {
			writeTestFile(t, filepath.Join(f.src, fmt.Sprintf("g%d", i)), "changed filler\n")
		}
		runTestGit(t, f.src, "add", "-A")
		runTestGit(t, f.src, "commit", "-qm", "wide")
		runTestGit(t, f.remote, "fetch", "-q", f.src, "main:main")

		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		config.ReconcileInterval = 0
		config.Repositories = []string{"org/repo"}

		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()
		instruments, err := telemetry.NewInstruments(mp.Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}

		selector := &NativeRepositorySelector{
			Config:           config,
			Logger:           discardTestLogger(),
			BaselineResolver: &stubGitHostBaselineResolver{baseline: f.chainBaseline()},
			Instruments:      instruments,
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 || batch.Repositories[0].Delta {
			t.Fatalf("expected full fallback on 50%% cumulative valve, got %+v", batch.Repositories)
		}
		if n := sumInt64CounterByAttr(t, reader, "eshu_dp_collector_delta_baseline_fallback_total", telemetry.MetricDimensionSkipReason, deltaFallbackDeltaExceedsBaseHalf); n != 1 {
			t.Fatalf("fallback metric{%s} = %d, want 1", deltaFallbackDeltaExceedsBaseHalf, n)
		}
	})

	t.Run("revert_to_full_emits_incremental_delta_without_tripping_valve", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		writeTestFile(t, filepath.Join(f.src, "a"), "a at F\n")
		writeTestFile(t, filepath.Join(f.src, "b"), "b at F\n")
		writeTestFile(t, filepath.Join(f.src, "d"), "d at F\n")
		runTestGit(t, f.src, "rm", "-q", "f")
		runTestGit(t, f.src, "add", "-A")
		runTestGit(t, f.src, "commit", "-qm", "revert-to-F")
		runTestGit(t, f.remote, "fetch", "-q", f.src, "main:main")

		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		config.ReconcileInterval = 0
		config.Repositories = []string{"org/repo"}

		selector := &NativeRepositorySelector{
			Config:           config,
			Logger:           discardTestLogger(),
			BaselineResolver: &stubGitHostBaselineResolver{baseline: f.chainBaseline()},
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 {
			t.Fatalf("len(Repositories) = %d, want 1", len(batch.Repositories))
		}
		got := batch.Repositories[0]
		if !got.Delta || !got.DeltaIncremental {
			t.Fatalf("revert got Delta=%v DeltaIncremental=%v, want true/true", got.Delta, got.DeltaIncremental)
		}
		if gotChanged, want := basenames(got.FileTargets), []string{"a", "d"}; !slices.Equal(gotChanged, want) {
			t.Fatalf("revert FileTargets = %v, want %v", gotChanged, want)
		}
		if want := []string{"e"}; !slices.Equal(got.DeletedRelativePaths, want) {
			t.Fatalf("revert DeletedRelativePaths = %v, want %v", got.DeletedRelativePaths, want)
		}
	})
}

func TestGitHostDeltaSkipsDirectoryWalkAndUsesFileTargetsCount(t *testing.T) {
	// Not parallel: temporarily wraps package-level countRepositoryFilesFn.
	var walkCalls atomic.Int64
	orig := countRepositoryFilesFn
	countRepositoryFilesFn = func(repoPath string) int {
		walkCalls.Add(1)
		return orig(repoPath)
	}
	t.Cleanup(func() { countRepositoryFilesFn = orig })

	repoDir := t.TempDir()
	// Write >500 files on disk so a full walk would classify the repo as "large".
	for i := range 520 {
		writeTestFile(t, filepath.Join(repoDir, fmt.Sprintf("f%03d.go", i)), "package p\n")
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	sat := &capabilityFakeSatellite{capabilities: []string{gitsatellite.CapabilityIncrementalDelta}}
	deltaSource := &GitSource{
		Component: "collector-git",
		Selector: staticSelector{
			batch: SelectionBatch{
				ObservedAt: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
				Repositories: []SelectedRepository{{
					RepoPath:         repoDir,
					DisplayName:      "big-repo",
					Delta:            true,
					DeltaIncremental: true,
					FileTargets: []string{
						filepath.Join(repoDir, "f000.go"),
						filepath.Join(repoDir, "f001.go"),
					},
				}},
			},
		},
		Satellite:          sat,
		Instruments:        instruments,
		SnapshotWorkers:    1,
		LargeRepoThreshold: 500,
	}
	if _, err := drainGitSource(t, deltaSource); err != nil {
		t.Fatalf("drainGitSource(delta) error = %v", err)
	}
	if got := walkCalls.Load(); got != 0 {
		t.Fatalf("countRepositoryFiles calls on delta repo = %d, want 0", got)
	}
	if got := sumInt64CounterByAttr(t, reader, "eshu_dp_large_repo_classifications_total", telemetry.MetricDimensionRepoSizeTier, "small"); got != 1 {
		t.Fatalf("delta repo small classifications = %d, want 1", got)
	}
	if got := sumInt64CounterByAttr(t, reader, "eshu_dp_large_repo_classifications_total", telemetry.MetricDimensionRepoSizeTier, "large"); got != 0 {
		t.Fatalf("delta repo large classifications = %d, want 0", got)
	}

	// Positive pair: full snapshot of the same 520-file repo DOES walk and classifies as "large".
	fullSource := &GitSource{
		Component: "collector-git",
		Selector: staticSelector{
			batch: SelectionBatch{
				ObservedAt: time.Date(2026, 12, 27, 12, 5, 0, 0, time.UTC),
				Repositories: []SelectedRepository{{
					RepoPath:    repoDir,
					DisplayName: "big-repo",
					Delta:       false,
				}},
			},
		},
		Satellite:          sat,
		Instruments:        instruments,
		SnapshotWorkers:    1,
		LargeRepoThreshold: 500,
	}
	if _, err := drainGitSource(t, fullSource); err != nil {
		t.Fatalf("drainGitSource(full) error = %v", err)
	}
	if got := walkCalls.Load(); got == 0 {
		t.Fatal("countRepositoryFiles calls on full repo = 0, want >0")
	}
	if got := sumInt64CounterByAttr(t, reader, "eshu_dp_large_repo_classifications_total", telemetry.MetricDimensionRepoSizeTier, "large"); got != 1 {
		t.Fatalf("full repo large classifications = %d, want 1", got)
	}
}

func TestGitHostEndToEndSatelliteFailClosedOnMissingDeltaIncremental(t *testing.T) {
	t.Parallel()

	t.Run("aborts_when_capable_satellite_omits_delta_incremental_in_stream", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		source := &GitSource{
			Component: "collector-git",
			Selector: WebhookTriggerRepositorySelector{
				Config:           config,
				Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
				Owner:            "collector-git",
				Logger:           discardTestLogger(),
				BaselineResolver: &stubGitHostBaselineResolver{baseline: f.chainBaseline()},
			},
			Satellite: gitsatellite.Client{
				BinaryPath: buildGitHostStubSatellite(t, "incremental-lie"),
			},
			SnapshotWorkers: 1,
		}
		_, err := drainGitSource(t, source)
		if !errors.Is(err, gitsatellite.ErrMissingDeltaIncremental) {
			t.Fatalf("error = %v, want errors.Is(_, gitsatellite.ErrMissingDeltaIncremental)", err)
		}
	})

	t.Run("succeeds_when_capable_satellite_stamps_delta_incremental", func(t *testing.T) {
		t.Parallel()
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		source := &GitSource{
			Component: "collector-git",
			Selector: WebhookTriggerRepositorySelector{
				Config:           config,
				Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
				Owner:            "collector-git",
				Logger:           discardTestLogger(),
				BaselineResolver: &stubGitHostBaselineResolver{baseline: f.chainBaseline()},
			},
			Satellite: gitsatellite.Client{
				BinaryPath: buildGitHostStubSatellite(t, "incremental-ok"),
			},
			SnapshotWorkers: 1,
		}
		gens, err := drainGitSource(t, source)
		if err != nil {
			t.Fatalf("drainGitSource(incremental-ok) error = %v", err)
		}
		if len(gens) != 1 {
			t.Fatalf("len(gens) = %d, want 1", len(gens))
		}
	})
}

func TestGitHostPrioritySelectorPropagatesCapabilityProbeToWebhookAndNative(t *testing.T) {
	t.Parallel()

	f := newGitHostFixture(t)
	reposDir := t.TempDir()
	f.placeInReposDir(t, reposDir, "org/repo")
	config := reconcileHostConfig(reposDir)
	config.ReconcileInterval = 0
	config.Repositories = []string{"org/repo"}

	sat := &capabilityFakeSatellite{capabilities: []string{gitsatellite.CapabilityIncrementalDelta}}
	source := &GitSource{
		Component: "collector-git",
		Selector: PriorityRepositorySelector{
			Selectors: []RepositorySelector{
				WebhookTriggerRepositorySelector{
					Config: config,
					Store:  &stubGitHostWebhookStore{}, // empty -> falls through to native
					Owner:  "collector-git",
					Logger: discardTestLogger(),
				},
				&NativeRepositorySelector{
					Config:           config,
					Logger:           discardTestLogger(),
					BaselineResolver: &stubGitHostBaselineResolver{baseline: f.chainBaseline()},
				},
			},
		},
		Satellite:       sat,
		SnapshotWorkers: 1,
	}
	if _, err := drainGitSource(t, source); err != nil {
		t.Fatalf("drainGitSource() error = %v", err)
	}
	if len(sat.streamReqs) != 1 || !sat.streamReqs[0].DeltaIncremental {
		t.Fatalf("priority->native streamReqs = %+v, want DeltaIncremental=true", sat.streamReqs)
	}
}
