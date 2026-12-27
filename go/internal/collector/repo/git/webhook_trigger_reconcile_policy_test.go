// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
)

type webhookRepoReindexStub struct {
	entries map[string]time.Time
	err     error
	calls   int
}

func (r *webhookRepoReindexStub) RepositoryReindexWatermarks(context.Context, time.Time) (map[string]time.Time, error) {
	r.calls++
	return r.entries, r.err
}

func newWebhookReconcileFixture(t *testing.T) (reposDir, repoPath string, f cumulativeFixture) {
	t.Helper()
	f = newCumulativeFixture(t)
	reposDir = t.TempDir()
	// Webhook triggers for GitHub "org/repo" resolve to repository ID "org/repo",
	// whose managed checkout path is <ReposDir>/org/repo.
	repoPath = filepath.Join(reposDir, "org", "repo")
	if err := os.MkdirAll(filepath.Dir(repoPath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(repoPath), err)
	}
	if err := os.Rename(f.checkout, repoPath); err != nil {
		t.Fatalf("place fixture checkout: %v", err)
	}
	return reposDir, repoPath, f
}

func webhookTriggerForOrgRepo() []webhook.StoredTrigger {
	return []webhook.StoredTrigger{{
		TriggerID: "trigger-pr-merge",
		Trigger: webhook.Trigger{
			Provider:             webhook.ProviderGitHub,
			Decision:             webhook.DecisionAccepted,
			RepositoryExternalID: "101",
			RepositoryFullName:   "org/repo",
			DefaultBranch:        "main",
		},
	}}
}

func TestWebhookTriggerSelectorDefersScheduledReconcilesAndGraphDirtyToFastPathDelta(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	t.Run("overdue_24h_full_stays_delta_on_webhook", func(t *testing.T) {
		reposDir, repoPath, f := newWebhookReconcileFixture(t)
		baseline := f.chainBaseline()
		resolver := &stubBaselineResolver{
			baseline: &baseline,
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
		config := reconcileTestConfig(reposDir)
		config.CloneDepth = 50
		selector := WebhookTriggerRepositorySelector{
			Config:           config,
			Store:            &stubWebhookTriggerStore{claimed: webhookTriggerForOrgRepo()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardLogger(),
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
		if got.RepoPath != repoPath {
			t.Fatalf("RepoPath = %q, want %q", got.RepoPath, repoPath)
		}
		if got.Reconcile {
			t.Fatalf("webhook overdue scope forced full reconcile (reason=%q), want fast-path delta", got.ReconcileReason)
		}
		if !got.Delta || !got.DeltaIncremental {
			t.Fatalf("webhook overdue scope Delta=%v DeltaIncremental=%v, want true/true", got.Delta, got.DeltaIncremental)
		}
		if got.DeltaBaselineCommitSHA != f.active || got.DeltaUnionBaseCommitSHA != f.full {
			t.Fatalf("delta commits = (baseline=%q, union=%q), want (%q, %q)", got.DeltaBaselineCommitSHA, got.DeltaUnionBaseCommitSHA, f.active, f.full)
		}
		if len(resolver.fullScopeIDs) != 0 {
			t.Fatalf("FullReconcileState queries = %d, want 0 when no reindex watermark is active", len(resolver.fullScopeIDs))
		}
	})

	t.Run("graph_dirty_scope_stays_delta_on_webhook", func(t *testing.T) {
		reposDir, _, f := newWebhookReconcileFixture(t)
		baseline := f.chainBaseline()
		resolver := &stubBaselineResolver{
			baseline: &baseline,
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
				GenerationID:             "gen-dirty-1",
				Status:                   scope.GenerationStatusFailed,
				FailureClass:             "neo4j_transient",
				ProjectionWriteStartedAt: now.Add(-10 * time.Minute),
			}},
		}
		config := reconcileTestConfig(reposDir)
		config.CloneDepth = 50
		selector := WebhookTriggerRepositorySelector{
			Config:           config,
			Store:            &stubWebhookTriggerStore{claimed: webhookTriggerForOrgRepo()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardLogger(),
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
			t.Fatalf("webhook graph_dirty scope forced full reconcile (reason=%q), want fast-path delta", got.ReconcileReason)
		}
		if !got.Delta || !got.DeltaIncremental {
			t.Fatalf("webhook graph_dirty scope Delta=%v DeltaIncremental=%v, want true/true", got.Delta, got.DeltaIncremental)
		}
	})
}

func TestWebhookTriggerSelectorStillHonorsExplicitReindexWatermarksAndThrottle(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	t.Run("fleet_reindex_watermark_forces_full", func(t *testing.T) {
		reposDir, _, f := newWebhookReconcileFixture(t)
		resolver := &stubBaselineResolver{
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
		config := reconcileTestConfig(reposDir)
		config.CloneDepth = 50
		selector := WebhookTriggerRepositorySelector{
			Config:           config,
			Store:            &stubWebhookTriggerStore{claimed: webhookTriggerForOrgRepo()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardLogger(),
			BaselineResolver: resolver,
			ReindexWatermark: &fakeReindexWatermark{at: now.Add(-30 * time.Minute)},
		}

		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 {
			t.Fatalf("len(Repositories) = %d, want 1", len(batch.Repositories))
		}
		got := batch.Repositories[0]
		if !got.Reconcile || got.ReconcileReason != reconcileReasonReindexRequested || got.Delta {
			t.Fatalf("got = (Reconcile=%v, Reason=%q, Delta=%v), want full reindex_requested", got.Reconcile, got.ReconcileReason, got.Delta)
		}
	})

	t.Run("repository_reindex_watermark_forces_full", func(t *testing.T) {
		reposDir, repoPath, f := newWebhookReconcileFixture(t)
		config := reconcileTestConfig(reposDir)
		config.CloneDepth = 50
		scopeID := gitScopeIDForManagedRepo(config, repoPath)
		resolver := &stubBaselineResolver{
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
			Store:                      &stubWebhookTriggerStore{claimed: webhookTriggerForOrgRepo()},
			Owner:                      "collector-git",
			Now:                        func() time.Time { return now },
			Logger:                     discardLogger(),
			BaselineResolver:           resolver,
			RepositoryReindexWatermark: &webhookRepoReindexStub{entries: map[string]time.Time{scopeID: now.Add(-15 * time.Minute)}},
		}

		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 {
			t.Fatalf("len(Repositories) = %d, want 1", len(batch.Repositories))
		}
		got := batch.Repositories[0]
		if !got.Reconcile || got.ReconcileReason != reconcileReasonRepositoryReindexRequested || got.Delta {
			t.Fatalf("got = (Reconcile=%v, Reason=%q, Delta=%v), want full repository_reindex_requested", got.Reconcile, got.ReconcileReason, got.Delta)
		}
	})

	t.Run("reindex_respects_24h_in_flight_throttle_and_a9_128_pending_hold", func(t *testing.T) {
		// 1) Pending full younger than 24h suppresses reindex (falls back to normal delta on webhook).
		reposDir, _, f := newWebhookReconcileFixture(t)
		resolver := &stubBaselineResolver{
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-48 * time.Hour),
				LastStoredFullAt:           now.Add(-48 * time.Hour),
				LastProjectedFullCommitSHA: f.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-2 * time.Hour), // < 24h in-flight throttle
				LatestFullStatus:           scope.GenerationStatusPending,
				LatestFullProjected:        false,
				ActiveCommitSHA:            f.active,
				ActiveIsDelta:              true,
			},
		}
		config := reconcileTestConfig(reposDir)
		config.CloneDepth = 50
		selector := WebhookTriggerRepositorySelector{
			Config:           config,
			Store:            &stubWebhookTriggerStore{claimed: webhookTriggerForOrgRepo()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardLogger(),
			BaselineResolver: resolver,
			ReindexWatermark: &fakeReindexWatermark{at: now.Add(-30 * time.Minute)},
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("in-flight SelectRepositories() error = %v", err)
		}
		if len(batch.Repositories) != 1 || batch.Repositories[0].Reconcile || !batch.Repositories[0].Delta {
			t.Fatalf("in-flight throttled reindex = %+v, want suppressed to delta", batch.Repositories)
		}

		// 2) Pending full older than 24h with live work at remote HEAD holds (a9-128): zero snapshot.
		reposDirHold, _, fHold := newWebhookReconcileFixture(t)
		resolverHold := &stubBaselineResolver{
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-72 * time.Hour),
				LastStoredFullAt:           now.Add(-72 * time.Hour),
				LastProjectedFullCommitSHA: fHold.full,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-30 * time.Hour), // > 24h, so decideReindex returns due
				LatestFullStatus:           scope.GenerationStatusPending,
				LatestFullProjected:        false,
				LatestFullSourceCommitSHA:  fHold.head,
				LatestFullWorkLive:         true,
				ActiveCommitSHA:            fHold.active,
				ActiveIsDelta:              true,
			},
		}
		configHold := reconcileTestConfig(reposDirHold)
		configHold.CloneDepth = 50
		selectorHold := WebhookTriggerRepositorySelector{
			Config:           configHold,
			Store:            &stubWebhookTriggerStore{claimed: webhookTriggerForOrgRepo()},
			Owner:            "collector-git",
			Now:              func() time.Time { return now },
			Logger:           discardLogger(),
			BaselineResolver: resolverHold,
			ReindexWatermark: &fakeReindexWatermark{at: now.Add(-30 * time.Minute)},
		}
		batchHold, err := selectorHold.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("a9-128 hold SelectRepositories() error = %v", err)
		}
		if len(batchHold.Repositories) != 0 {
			t.Fatalf("a9-128 held reindex selected %+v, want 0 repositories", batchHold.Repositories)
		}
	})
}

func TestNativeRepositorySelectorStillForcesIntervalElapsedAndGraphDirty(t *testing.T) {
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
				GenerationID:             "gen-dirty-native",
				Status:                   scope.GenerationStatusFailed,
				FailureClass:             "neo4j_transient",
				ProjectionWriteStartedAt: now.Add(-10 * time.Minute),
			}},
			wantReason: reconcileReasonGraphDirty,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reposDir, _, f := newWebhookReconcileFixture(t)
			config := reconcileTestConfig(reposDir)
			config.CloneDepth = 50
			config.Repositories = []string{"org/repo"}
			resolver := &stubBaselineResolver{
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
				Logger:           discardLogger(),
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
			if !got.Reconcile || got.ReconcileReason != tc.wantReason || got.Delta {
				t.Fatalf("got = (Reconcile=%v, Reason=%q, Delta=%v), want full reconcile %q", got.Reconcile, got.ReconcileReason, got.Delta, tc.wantReason)
			}
		})
	}
}
