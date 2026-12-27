// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
)

type githostGitFixture struct {
	src, remote, checkout string
	full, active, head    string
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=eshu",
		"GIT_AUTHOR_EMAIL=eshu@example.com",
		"GIT_COMMITTER_NAME=eshu",
		"GIT_COMMITTER_EMAIL=eshu@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func newGitHostFixture(t *testing.T) githostGitFixture {
	t.Helper()
	root := t.TempDir()
	f := githostGitFixture{
		src:      filepath.Join(root, "src"),
		remote:   filepath.Join(root, "remote.git"),
		checkout: filepath.Join(root, "checkout"),
	}
	runTestGit(t, root, "init", "-q", "-b", "main", f.src)
	for _, name := range []string{"a", "b", "c", "d"} {
		writeTestFile(t, filepath.Join(f.src, name), name+" at F\n")
	}
	for i := range 10 {
		writeTestFile(t, filepath.Join(f.src, fmt.Sprintf("g%d", i)), "filler\n")
	}
	runTestGit(t, f.src, "add", "-A")
	runTestGit(t, f.src, "commit", "-qm", "F")
	f.full = runTestGit(t, f.src, "rev-parse", "HEAD")

	writeTestFile(t, filepath.Join(f.src, "a"), "a at c1\n")
	writeTestFile(t, filepath.Join(f.src, "e"), "e at c1\n")
	runTestGit(t, f.src, "rm", "-q", "d")
	runTestGit(t, f.src, "add", "-A")
	runTestGit(t, f.src, "commit", "-qm", "c1")
	f.active = runTestGit(t, f.src, "rev-parse", "HEAD")

	runTestGit(t, root, "clone", "-q", "--bare", f.src, f.remote)
	runTestGit(t, root, "clone", "-q", "file://"+f.remote, f.checkout)

	writeTestFile(t, filepath.Join(f.src, "a"), "a at F\n")
	runTestGit(t, f.src, "rm", "-q", "e")
	writeTestFile(t, filepath.Join(f.src, "b"), "b at C\n")
	writeTestFile(t, filepath.Join(f.src, "f"), "f at C\n")
	writeTestFile(t, filepath.Join(f.src, "d"), "d at F\n")
	runTestGit(t, f.src, "add", "-A")
	runTestGit(t, f.src, "commit", "-qm", "C")
	f.head = runTestGit(t, f.src, "rev-parse", "HEAD")
	runTestGit(t, f.remote, "fetch", "-q", f.src, "main:main")
	return f
}

func (f githostGitFixture) placeInReposDir(t *testing.T, reposDir, repoID string) string {
	t.Helper()
	repoPath := filepath.Join(reposDir, filepath.FromSlash(repoID))
	if err := os.MkdirAll(filepath.Dir(repoPath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(repoPath), err)
	}
	if err := os.Rename(f.checkout, repoPath); err != nil {
		t.Fatalf("rename checkout: %v", err)
	}
	return repoPath
}

func (f githostGitFixture) chainBaseline() scope.DeltaSyncBaseline {
	return scope.DeltaSyncBaseline{
		ActiveCommitSHA:              f.active,
		ActiveIsDelta:                true,
		NewestActivatedFullCommitSHA: f.full,
	}
}

type stubGitHostBaselineResolver struct {
	baseline     scope.DeltaSyncBaseline
	baselineErr  error
	state        scope.FullReconcileState
	stateErr     error
	writers      []scope.UncoveredProjectionWriter
	writersErr   error
	fullCalls    int
	baseCalls    int
	depth        int
	depthErr     error
	depthCalls   int
	includeDepth bool
}

func (r *stubGitHostBaselineResolver) DeltaSyncBaseline(_ context.Context, _ string) (scope.DeltaSyncBaseline, error) {
	r.baseCalls++
	return r.baseline, r.baselineErr
}

func (r *stubGitHostBaselineResolver) FullReconcileState(_ context.Context, _ string) (scope.FullReconcileState, error) {
	r.fullCalls++
	return r.state, r.stateErr
}

func (r *stubGitHostBaselineResolver) UncoveredProjectionWriters(_ context.Context, _ string) ([]scope.UncoveredProjectionWriter, error) {
	return r.writers, r.writersErr
}

type stubGitHostDepthResolver struct {
	*stubGitHostBaselineResolver
}

func (r *stubGitHostDepthResolver) DeltaChainDepth(_ context.Context, _ string) (int, error) {
	r.depthCalls++
	return r.depth, r.depthErr
}

type stubGitHostWebhookStore struct {
	claimed   []webhook.StoredTrigger
	handedOff []string
	failed    []string
}

func (s *stubGitHostWebhookStore) ClaimQueuedTriggers(_ context.Context, _ string, _ time.Time, _ int) ([]webhook.StoredTrigger, error) {
	out := append([]webhook.StoredTrigger(nil), s.claimed...)
	s.claimed = nil
	return out, nil
}

func (s *stubGitHostWebhookStore) MarkTriggersHandedOff(_ context.Context, triggers []webhook.StoredTrigger, _ time.Time) error {
	for _, tr := range triggers {
		s.handedOff = append(s.handedOff, tr.TriggerID)
	}
	return nil
}

func (s *stubGitHostWebhookStore) MarkTriggersFailed(_ context.Context, triggers []webhook.StoredTrigger, _ time.Time, _ string, _ string) error {
	for _, tr := range triggers {
		s.failed = append(s.failed, tr.TriggerID)
	}
	return nil
}

func (s *stubGitHostWebhookStore) MarkIgnoredDecisionTriggersFailed(_ context.Context, _ []webhook.StoredTrigger, _ time.Time, _ string, _ string) ([]webhook.StoredTrigger, error) {
	return nil, nil
}

func (s *stubGitHostWebhookStore) ReapExpiredTriggerClaims(_ context.Context, _ time.Time, _ int, _ int, _ time.Time) ([]webhook.StoredTrigger, []webhook.StoredTrigger, []webhook.StoredTrigger, error) {
	return nil, nil, nil, nil
}

func (s *stubGitHostWebhookStore) CountStaleClaims(_ context.Context, _ time.Time) (int64, error) {
	return 0, nil
}

type stubGitHostReindexWatermark struct {
	at    time.Time
	err   error
	calls int
}

func (r *stubGitHostReindexWatermark) ReindexWatermark(context.Context) (time.Time, error) {
	r.calls++
	return r.at, r.err
}

type stubGitHostRepoReindexWatermark struct {
	entries map[string]time.Time
	err     error
	calls   int
}

func (r *stubGitHostRepoReindexWatermark) RepositoryReindexWatermarks(context.Context, time.Time) (map[string]time.Time, error) {
	r.calls++
	return r.entries, r.err
}

func discardTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func webhookTriggerBatch() []webhook.StoredTrigger {
	return []webhook.StoredTrigger{{
		TriggerID: "trigger-githost-1",
		Trigger: webhook.Trigger{
			Provider:             webhook.ProviderGitHub,
			Decision:             webhook.DecisionAccepted,
			RepositoryExternalID: "42",
			RepositoryFullName:   "org/repo",
			DefaultBranch:        "main",
		},
	}}
}

func reconcileHostConfig(reposDir string) RepoSyncConfig {
	return RepoSyncConfig{
		SourceMode:           "explicit",
		ReposDir:             reposDir,
		GitAuthMethod:        "none",
		CloneDepth:           50,
		ReconcileInterval:    24 * time.Hour,
		ReconcileMaxPerCycle: 10,
	}
}

func TestGitHostWebhookSelectorDefersScheduledReconcilesAndGraphDirty(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	t.Run("overdue_24h_full_stays_delta", func(t *testing.T) {
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		resolver := &stubGitHostBaselineResolver{
			baseline: f.chainBaseline(),
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-48 * time.Hour),
				LastStoredFullAt:           now.Add(-48 * time.Hour),
				LastProjectedFullCommitSHA: f.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-48 * time.Hour),
				LatestFullStatus:           scope.GenerationStatusSuperseded,
				LatestFullProjected:        true,
				ActiveCommitSHA:            f.active,
				ActiveIsDelta:              true,
			},
		}
		selector := WebhookTriggerRepositorySelector{
			Config:           reconcileHostConfig(reposDir),
			Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardTestLogger(),
			BaselineResolver: resolver,
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 {
			t.Fatalf("len(Repositories) = %d, want 1", len(batch.Repositories))
		}
		got := batch.Repositories[0]
		if got.Reconcile {
			t.Fatalf("webhook overdue scope forced full reconcile (reason=%q), want fast-path delta", got.ReconcileReason)
		}
		if !got.Delta {
			t.Fatalf("webhook overdue scope Delta=false, want true")
		}
		if resolver.fullCalls != 0 {
			t.Fatalf("FullReconcileState calls = %d, want 0", resolver.fullCalls)
		}
	})

	t.Run("graph_dirty_stays_delta", func(t *testing.T) {
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		resolver := &stubGitHostBaselineResolver{
			baseline: f.chainBaseline(),
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-1 * time.Hour),
				LastStoredFullAt:           now.Add(-1 * time.Hour),
				LastProjectedFullCommitSHA: f.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-1 * time.Hour),
				LatestFullStatus:           scope.GenerationStatusSuperseded,
				LatestFullProjected:        true,
				ActiveCommitSHA:            f.active,
				ActiveIsDelta:              true,
			},
			writers: []scope.UncoveredProjectionWriter{{
				GenerationID:             "gen-dirty-host",
				Status:                   scope.GenerationStatusFailed,
				FailureClass:             "neo4j_transient",
				ProjectionWriteStartedAt: now.Add(-10 * time.Minute),
			}},
		}
		selector := WebhookTriggerRepositorySelector{
			Config:           reconcileHostConfig(reposDir),
			Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardTestLogger(),
			BaselineResolver: resolver,
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 || batch.Repositories[0].Reconcile || !batch.Repositories[0].Delta {
			t.Fatalf("webhook graph_dirty = %+v, want fast-path delta", batch.Repositories)
		}
	})
}

func TestGitHostWebhookSelectorHonorsExplicitReindexWatermarksAndThrottle(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	t.Run("fleet_reindex_forces_full", func(t *testing.T) {
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		resolver := &stubGitHostBaselineResolver{
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-2 * time.Hour),
				LastStoredFullAt:           now.Add(-2 * time.Hour),
				LastProjectedFullCommitSHA: f.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-2 * time.Hour),
				LatestFullStatus:           scope.GenerationStatusSuperseded,
				LatestFullProjected:        true,
				ActiveCommitSHA:            f.active,
				ActiveIsDelta:              true,
			},
		}
		selector := WebhookTriggerRepositorySelector{
			Config:           reconcileHostConfig(reposDir),
			Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardTestLogger(),
			BaselineResolver: resolver,
			ReindexWatermark: &stubGitHostReindexWatermark{at: now.Add(-30 * time.Minute)},
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 || !batch.Repositories[0].Reconcile || batch.Repositories[0].ReconcileReason != reconcileReasonReindexRequested || batch.Repositories[0].Delta {
			t.Fatalf("got = %+v, want full reindex_requested", batch.Repositories)
		}
	})

	t.Run("repo_reindex_forces_full", func(t *testing.T) {
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		repoPath := f.placeInReposDir(t, reposDir, "org/repo")
		config := reconcileHostConfig(reposDir)
		scopeID := gitScopeIDForManagedRepo(config, repoPath)
		resolver := &stubGitHostBaselineResolver{
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-2 * time.Hour),
				LastStoredFullAt:           now.Add(-2 * time.Hour),
				LastProjectedFullCommitSHA: f.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-2 * time.Hour),
				LatestFullStatus:           scope.GenerationStatusSuperseded,
				LatestFullProjected:        true,
				ActiveCommitSHA:            f.active,
				ActiveIsDelta:              true,
			},
		}
		selector := WebhookTriggerRepositorySelector{
			Config:                     config,
			Store:                      &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
			Owner:                      "collector-git",
			Now:                        func() time.Time { return now },
			Logger:                     discardTestLogger(),
			BaselineResolver:           resolver,
			RepositoryReindexWatermark: &stubGitHostRepoReindexWatermark{entries: map[string]time.Time{scopeID: now.Add(-15 * time.Minute)}},
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 || !batch.Repositories[0].Reconcile || batch.Repositories[0].ReconcileReason != reconcileReasonRepositoryReindexRequested || batch.Repositories[0].Delta {
			t.Fatalf("got = %+v, want full repository_reindex_requested", batch.Repositories)
		}
	})

	t.Run("reindex_throttle_and_a9_128_pending_hold", func(t *testing.T) {
		f := newGitHostFixture(t)
		reposDir := t.TempDir()
		f.placeInReposDir(t, reposDir, "org/repo")
		resolver := &stubGitHostBaselineResolver{
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-48 * time.Hour),
				LastStoredFullAt:           now.Add(-48 * time.Hour),
				LastProjectedFullCommitSHA: f.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-2 * time.Hour),
				LatestFullStatus:           scope.GenerationStatusPending,
				LatestFullProjected:        false,
				ActiveCommitSHA:            f.active,
				ActiveIsDelta:              true,
			},
		}
		selector := WebhookTriggerRepositorySelector{
			Config:           reconcileHostConfig(reposDir),
			Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardTestLogger(),
			BaselineResolver: resolver,
			ReindexWatermark: &stubGitHostReindexWatermark{at: now.Add(-30 * time.Minute)},
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 || batch.Repositories[0].Reconcile || !batch.Repositories[0].Delta {
			t.Fatalf("in-flight throttled reindex = %+v, want suppressed to delta", batch.Repositories)
		}

		fHold := newGitHostFixture(t)
		reposDirHold := t.TempDir()
		fHold.placeInReposDir(t, reposDirHold, "org/repo")
		resolverHold := &stubGitHostBaselineResolver{
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-72 * time.Hour),
				LastStoredFullAt:           now.Add(-72 * time.Hour),
				LastProjectedFullCommitSHA: fHold.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-30 * time.Hour),
				LatestFullStatus:           scope.GenerationStatusPending,
				LatestFullProjected:        false,
				LatestFullSourceCommitSHA:  fHold.head,
				LatestFullWorkLive:         true,
				ActiveCommitSHA:            fHold.active,
				ActiveIsDelta:              true,
			},
		}
		selectorHold := WebhookTriggerRepositorySelector{
			Config:           reconcileHostConfig(reposDirHold),
			Store:            &stubGitHostWebhookStore{claimed: webhookTriggerBatch()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardTestLogger(),
			BaselineResolver: resolverHold,
			ReindexWatermark: &stubGitHostReindexWatermark{at: now.Add(-30 * time.Minute)},
		}
		batchHold, err := selectorHold.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories(hold) error = %v", err)
		}
		if len(batchHold.Repositories) != 0 {
			t.Fatalf("a9-128 held reindex = %+v, want 0 repositories", batchHold.Repositories)
		}
	})
}

func TestGitHostNativeSelectorStillForcesIntervalElapsedAndGraphDirty(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name       string
		lastFullAt time.Time
		writers    []scope.UncoveredProjectionWriter
		wantReason string
	}{
		{
			name:       "interval_elapsed",
			lastFullAt: now.Add(-48 * time.Hour),
			wantReason: reconcileReasonIntervalElapsed,
		},
		{
			name:       "graph_dirty",
			lastFullAt: now.Add(-1 * time.Hour),
			writers: []scope.UncoveredProjectionWriter{{
				GenerationID:             "gen-dirty-native-host",
				Status:                   scope.GenerationStatusFailed,
				FailureClass:             "neo4j_transient",
				ProjectionWriteStartedAt: now.Add(-10 * time.Minute),
			}},
			wantReason: reconcileReasonGraphDirty,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGitHostFixture(t)
			reposDir := t.TempDir()
			f.placeInReposDir(t, reposDir, "org/repo")
			config := reconcileHostConfig(reposDir)
			config.Repositories = []string{"org/repo"}
			resolver := &stubGitHostBaselineResolver{
				state: scope.FullReconcileState{
					HasProjectedFull:           true,
					LastProjectedFullAt:        tc.lastFullAt,
					LastStoredFullAt:           tc.lastFullAt,
					LastProjectedFullCommitSHA: f.full,
					HasLatestFull:              true,
					LatestFullAt:               tc.lastFullAt,
					LatestFullStatus:           scope.GenerationStatusSuperseded,
					LatestFullProjected:        true,
					ActiveCommitSHA:            f.active,
					ActiveIsDelta:              true,
				},
				writers: tc.writers,
			}
			selector := &NativeRepositorySelector{
				Config:           config,
				Now:              func() time.Time { return now },
				Logger:           discardTestLogger(),
				BaselineResolver: resolver,
			}
			batch, err := selector.SelectRepositories(context.Background())
			if err != nil {
				t.Fatalf("SelectRepositories() error = %v", err)
			}
			if len(batch.Repositories) != 1 || !batch.Repositories[0].Reconcile || batch.Repositories[0].ReconcileReason != tc.wantReason || batch.Repositories[0].Delta {
				t.Fatalf("got = %+v, want full reconcile %q", batch.Repositories, tc.wantReason)
			}
		})
	}
}
