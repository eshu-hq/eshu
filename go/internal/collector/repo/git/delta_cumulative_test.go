// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
)

// cumulativeFixture is a real repository with three commits, F, c1, and C,
// plus a full-depth checkout that has fetched F and c1 (#8780). F is the
// scope's newest activated full generation, c1 the active delta, and C the
// remote head the next sync diffs.
//
//   - F: a, b, c, d, plus untouched fillers g0..g9 (14 files).
//   - c1: modify a, add e, delete d.
//   - C: revert a to F's bytes, delete e, modify b, add f, re-add d with F's
//     bytes.
//
// The cumulative delta from F to C changes b and f only; e is deleted since
// the active commit c1 although F never had it.
type cumulativeFixture struct {
	src, remote, checkout string
	full, active, head    string
}

func newCumulativeFixture(t *testing.T) cumulativeFixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_AUTHOR_NAME", "eshu")
	t.Setenv("GIT_AUTHOR_EMAIL", "eshu@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "eshu")
	t.Setenv("GIT_COMMITTER_EMAIL", "eshu@example.com")
	root := t.TempDir()
	f := cumulativeFixture{
		src:      filepath.Join(root, "src"),
		remote:   filepath.Join(root, "remote.git"),
		checkout: filepath.Join(root, "checkout"),
	}
	runGit(t, root, "init", "-q", "-b", "main", f.src)
	for _, name := range []string{"a", "b", "c", "d"} {
		writeFixtureFile(t, filepath.Join(f.src, name), name+" at F\n")
	}
	for i := range 10 {
		writeFixtureFile(t, filepath.Join(f.src, fmt.Sprintf("g%d", i)), "filler\n")
	}
	runGit(t, f.src, "add", "-A")
	runGit(t, f.src, "commit", "-qm", "F")
	f.full = runGit(t, f.src, "rev-parse", "HEAD")

	writeFixtureFile(t, filepath.Join(f.src, "a"), "a at c1\n")
	writeFixtureFile(t, filepath.Join(f.src, "e"), "e at c1\n")
	runGit(t, f.src, "rm", "-q", "d")
	runGit(t, f.src, "add", "-A")
	runGit(t, f.src, "commit", "-qm", "c1")
	f.active = runGit(t, f.src, "rev-parse", "HEAD")

	runGit(t, root, "clone", "-q", "--bare", f.src, f.remote)
	runGit(t, root, "clone", "-q", "file://"+f.remote, f.checkout)

	writeFixtureFile(t, filepath.Join(f.src, "a"), "a at F\n")
	runGit(t, f.src, "rm", "-q", "e")
	writeFixtureFile(t, filepath.Join(f.src, "b"), "b at C\n")
	writeFixtureFile(t, filepath.Join(f.src, "f"), "f at C\n")
	writeFixtureFile(t, filepath.Join(f.src, "d"), "d at F\n")
	runGit(t, f.src, "add", "-A")
	runGit(t, f.src, "commit", "-qm", "C")
	f.head = runGit(t, f.src, "rev-parse", "HEAD")
	runGit(t, f.remote, "fetch", "-q", f.src, "main:main")
	return f
}

// cumulativeTestConfig fetches deep enough to keep F and c1 reachable.
func cumulativeTestConfig() RepoSyncConfig {
	return RepoSyncConfig{CloneDepth: 50, GitAuthMethod: "none"}
}

// chainBaseline is the resolver answer of a chained scope: the active delta
// at c1 and the newest activated full at F.
func (f cumulativeFixture) chainBaseline() scope.DeltaSyncBaseline {
	return scope.DeltaSyncBaseline{ActiveCommitSHA: f.active, ActiveIsDelta: true, NewestActivatedFullCommitSHA: f.full}
}

func (f cumulativeFixture) update(t *testing.T, baseline scope.DeltaSyncBaseline) *updateResult {
	t.Helper()
	r := &updateResult{}
	r.updated, r.delta, r.sourceSHA, r.err = updateRepository(context.Background(), cumulativeTestConfig(), f.checkout, "",
		discardLogger(), baselineTestEvent(), baseline, func(reason string) { r.fallbacks = append(r.fallbacks, reason) }, "")
	return r
}

func (f cumulativeFixture) targets(names ...string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, filepath.Join(f.checkout, name))
	}
	return out
}

// TestUpdateRepositoryDiffsIncrementalDeltaFromActiveCommit verifies the v2
// incremental remote Git delta contract: a delta over an active delta diffs
// activeCommit..newRef for changed and deleted paths (so each PR merge only
// reparses files touched in that PR), while still recording activeCommit as the
// #7319 fence commit and fullCommit as the union base.
func TestUpdateRepositoryDiffsCumulativeDeltaFromNewestFull(t *testing.T) {
	f := newCumulativeFixture(t)
	r := f.update(t, f.chainBaseline())
	if r.err != nil || !r.updated {
		t.Fatalf("updateRepository() updated=%v err=%v fallbacks=%v; want a delta update", r.updated, r.err, r.fallbacks)
	}
	if len(r.fallbacks) != 0 {
		t.Fatalf("fallback reasons = %v, want none", r.fallbacks)
	}
	if want := f.targets("a", "b", "d", "f"); !slices.Equal(r.delta.ChangedFileTargets, want) {
		t.Fatalf("ChangedFileTargets = %v, want %v (incremental diff of active..C)",
			r.delta.ChangedFileTargets, want)
	}
	if want := []string{"e"}; !slices.Equal(r.delta.DeletedRelativePaths, want) {
		t.Fatalf("DeletedRelativePaths = %v, want %v (e was added at c1 and deleted at C)",
			r.delta.DeletedRelativePaths, want)
	}
	if r.delta.BaselineCommitSHA != f.active {
		t.Fatalf("BaselineCommitSHA = %q, want the active commit %q (the #7319 fence commit)", r.delta.BaselineCommitSHA, f.active)
	}
	if r.delta.UnionBaseCommitSHA != f.full {
		t.Fatalf("UnionBaseCommitSHA = %q, want the newest activated full %q", r.delta.UnionBaseCommitSHA, f.full)
	}
	if r.sourceSHA != f.head {
		t.Fatalf("sourceCommitSHA = %q, want head %q", r.sourceSHA, f.head)
	}
}

func TestUpdateRepositoryIncrementalDeltaParsesOnlyLatestHopAndChecksCumulativeValve(t *testing.T) {
	f := newCumulativeFixture(t)
	// Add a 4th commit C2 that modifies only c (1 file) on top of C (which already touched b, f).
	writeFixtureFile(t, filepath.Join(f.src, "c"), "c at C2\n")
	runGit(t, f.src, "add", "-A")
	runGit(t, f.src, "commit", "-qm", "C2")
	c2 := runGit(t, f.src, "rev-parse", "HEAD")
	runGit(t, f.remote, "fetch", "-q", f.src, "main:main")

	// Active is f.head (C), full is f.full (F): incremental diff C..C2 touches only c.
	r := f.update(t, scope.DeltaSyncBaseline{
		ActiveCommitSHA:              f.head,
		ActiveIsDelta:                true,
		NewestActivatedFullCommitSHA: f.full,
	})
	if r.err != nil || !r.updated {
		t.Fatalf("updateRepository() updated=%v err=%v fallbacks=%v", r.updated, r.err, r.fallbacks)
	}
	if want := f.targets("c"); !slices.Equal(r.delta.ChangedFileTargets, want) {
		t.Fatalf("ChangedFileTargets = %v, want only latest hop %v", r.delta.ChangedFileTargets, want)
	}
	if len(r.delta.DeletedRelativePaths) != 0 {
		t.Fatalf("DeletedRelativePaths = %v, want empty", r.delta.DeletedRelativePaths)
	}
	if r.sourceSHA != c2 {
		t.Fatalf("sourceSHA = %q, want %q", r.sourceSHA, c2)
	}
}

func TestUpdateRepositoryIncrementalRevertToFullEmitsDeltaWithoutTrippingValve(t *testing.T) {
	f := newCumulativeFixture(t)
	// Build a clean revert from c1 back to F's exact tree: F..revert has 0 diff,
	// while c1..revert must still emit a, d (changed) and e (deleted).
	writeFixtureFile(t, filepath.Join(f.src, "a"), "a at F\n")
	writeFixtureFile(t, filepath.Join(f.src, "b"), "b at F\n")
	writeFixtureFile(t, filepath.Join(f.src, "d"), "d at F\n")
	runGit(t, f.src, "rm", "-q", "f")
	runGit(t, f.src, "add", "-A")
	runGit(t, f.src, "commit", "-qm", "revert-to-F")
	runGit(t, f.remote, "fetch", "-q", f.src, "main:main")

	r := f.update(t, f.chainBaseline())
	if r.err != nil || !r.updated {
		t.Fatalf("revert updateRepository() updated=%v err=%v fallbacks=%v", r.updated, r.err, r.fallbacks)
	}
	if len(r.fallbacks) != 0 {
		t.Fatalf("revert fallbacks = %v, want none", r.fallbacks)
	}
	if want := f.targets("a", "d"); !slices.Equal(r.delta.ChangedFileTargets, want) {
		t.Fatalf("revert ChangedFileTargets = %v, want %v", r.delta.ChangedFileTargets, want)
	}
	if want := []string{"e"}; !slices.Equal(r.delta.DeletedRelativePaths, want) {
		t.Fatalf("revert DeletedRelativePaths = %v, want %v", r.delta.DeletedRelativePaths, want)
	}
}

type chainDepthStubResolver struct {
	*stubBaselineResolver
	depth    int
	depthErr error
}

func (r *chainDepthStubResolver) DeltaChainDepth(_ context.Context, _ string) (int, error) {
	return r.depth, r.depthErr
}

func TestSyncGitRepositoriesDeltaChainDepthBound(t *testing.T) {
	for _, tc := range []struct {
		name      string
		depth     int
		wantDelta bool
	}{
		{name: "below bound (31) stays incremental", depth: 31, wantDelta: true},
		{name: "at bound (32) forces full snapshot", depth: 32, wantDelta: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCumulativeFixture(t)
			reposDir := t.TempDir()
			repoPath := f.moveIntoReposDir(t, reposDir)
			baseline := f.chainBaseline()
			resolver := &chainDepthStubResolver{
				stubBaselineResolver: &stubBaselineResolver{baseline: &baseline},
				depth:                tc.depth,
			}
			config := RepoSyncConfig{SourceMode: "explicit", ReposDir: reposDir, GitAuthMethod: "none", CloneDepth: 50}
			synced, err := syncGitRepositoriesWithLogger(context.Background(), config, []string{"github/org/repo"},
				discardLogger(), gitDeltaBaseline{Resolver: resolver})
			if err != nil {
				t.Fatalf("syncGitRepositoriesWithLogger() error = %v", err)
			}
			delta, hasDelta := synced.DeltaByRepoPath[repoPath]
			if tc.wantDelta && (!hasDelta || delta.IsEmpty()) {
				t.Fatalf("expected delta at depth %d, got hasDelta=%v delta=%+v", tc.depth, hasDelta, delta)
			}
			if !tc.wantDelta && (hasDelta && !delta.IsEmpty()) {
				t.Fatalf("expected full fallback at depth %d, got delta=%+v", tc.depth, delta)
			}
		})
	}
}

// TestUpdateRepositoryCumulativeDeltaDecisionTable covers the arms of the
// #8780 baseline decision around the cumulative diff.
func TestUpdateRepositoryCumulativeDeltaDecisionTable(t *testing.T) {
	f := newCumulativeFixture(t)
	const missing = "0000000000000000000000000000000000008780"
	for _, tc := range []struct {
		name         string
		baseline     scope.DeltaSyncBaseline
		wantUpdated  bool
		wantFallback []string
	}{
		{
			name:     "active commit equals remote head",
			baseline: scope.DeltaSyncBaseline{ActiveCommitSHA: f.head, ActiveIsDelta: true, NewestActivatedFullCommitSHA: f.full},
		},
		{
			name:        "no activated full",
			baseline:    scope.DeltaSyncBaseline{ActiveCommitSHA: f.active, ActiveIsDelta: true},
			wantUpdated: true, wantFallback: []string{deltaFallbackNoProjectedFull},
		},
		{
			name:        "union base unreachable",
			baseline:    scope.DeltaSyncBaseline{ActiveCommitSHA: f.active, ActiveIsDelta: true, NewestActivatedFullCommitSHA: missing},
			wantUpdated: true, wantFallback: []string{deltaFallbackBaselineUnreachable},
		},
		{
			name:        "active commit unreachable",
			baseline:    scope.DeltaSyncBaseline{ActiveCommitSHA: missing, ActiveIsDelta: true, NewestActivatedFullCommitSHA: f.full},
			wantUpdated: true, wantFallback: []string{deltaFallbackBaselineUnreachable},
		},
		{
			name:        "no active generation",
			wantUpdated: true, wantFallback: []string{deltaFallbackNoProjectedBaseline},
		},
	} {
		r := f.update(t, tc.baseline)
		if r.err != nil || r.updated != tc.wantUpdated {
			t.Fatalf("%s: updateRepository() updated=%v err=%v; want updated=%v", tc.name, r.updated, r.err, tc.wantUpdated)
		}
		if !slices.Equal(r.fallbacks, tc.wantFallback) {
			t.Fatalf("%s: fallback reasons = %v, want %v", tc.name, r.fallbacks, tc.wantFallback)
		}
		if !r.delta.IsEmpty() || r.delta.BaselineCommitSHA != "" || r.delta.UnionBaseCommitSHA != "" {
			t.Fatalf("%s: delta = %+v, want a full snapshot (no paths, no baseline)", tc.name, r.delta)
		}
	}
}

// TestUpdateRepositoryCumulativeDeltaValveTakesFull proves the growth valve:
// a cumulative delta touching at least half the base's files takes a full
// snapshot with the delta_exceeds_base_half reason.
func TestUpdateRepositoryCumulativeDeltaValveTakesFull(t *testing.T) {
	f := newCumulativeFixture(t)
	for i := range 6 {
		writeFixtureFile(t, filepath.Join(f.src, fmt.Sprintf("g%d", i)), "filler changed\n")
	}
	runGit(t, f.src, "add", "-A")
	runGit(t, f.src, "commit", "-qm", "wide")
	runGit(t, f.remote, "fetch", "-q", f.src, "main:main")
	// b, f, e, and six fillers: 9 touched paths against 14 base files.
	r := f.update(t, f.chainBaseline())
	if r.err != nil || !r.updated {
		t.Fatalf("updateRepository() updated=%v err=%v; want a full update", r.updated, r.err)
	}
	if want := []string{deltaFallbackDeltaExceedsBaseHalf}; !slices.Equal(r.fallbacks, want) {
		t.Fatalf("fallback reasons = %v, want %v", r.fallbacks, want)
	}
	if !r.delta.IsEmpty() || r.delta.UnionBaseCommitSHA != "" {
		t.Fatalf("delta = %+v, want a full snapshot", r.delta)
	}
}

// moveIntoReposDir moves the fixture checkout to the managed path of
// github/org/repo and returns that path.
func (f cumulativeFixture) moveIntoReposDir(t *testing.T, reposDir string) string {
	t.Helper()
	repoPath := filepath.Join(reposDir, "github", "org", "repo")
	if err := os.MkdirAll(filepath.Dir(repoPath), 0o755); err != nil {
		t.Fatalf("create repos dir: %v", err)
	}
	if err := os.Rename(f.checkout, repoPath); err != nil {
		t.Fatalf("move checkout: %v", err)
	}
	return repoPath
}

// TestSweepPathReusesReconcileStateForDeltaBaseline proves the ruling's
// statement budget (#8780): with the sweep on, the reconcile decision's
// FullReconcileState read carries the active and union-base commits, so the
// sync diffs the chained delta without a DeltaSyncBaseline statement.
func TestSweepPathReusesReconcileStateForDeltaBaseline(t *testing.T) {
	f := newCumulativeFixture(t)
	reposDir := t.TempDir()
	repoPath := f.moveIntoReposDir(t, reposDir)
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	resolver := &stubBaselineResolver{state: scope.FullReconcileState{
		HasProjectedFull: true, LastProjectedFullAt: now.Add(-time.Hour), LastStoredFullAt: now.Add(-time.Hour),
		LastProjectedFullCommitSHA: f.full, HasLatestFull: true, LatestFullAt: now.Add(-time.Hour),
		LatestFullStatus: scope.GenerationStatusSuperseded, LatestFullProjected: true,
		ActiveCommitSHA: f.active, ActiveIsDelta: true,
	}}
	config := reconcileTestConfig(reposDir)
	config.CloneDepth = 50
	synced, err := syncGitRepositoriesWithLogger(context.Background(), config, []string{"github/org/repo"}, discardLogger(),
		gitDeltaBaseline{Resolver: resolver, Reconcile: reconcilePolicyFromConfig(config), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("syncGitRepositoriesWithLogger() error = %v", err)
	}
	delta := synced.DeltaByRepoPath[repoPath]
	if delta.UnionBaseCommitSHA != f.full || delta.BaselineCommitSHA != f.active || len(delta.DeletedRelativePaths) != 1 {
		t.Fatalf("delta = %+v, want the chained delta from union base %q with fence %q", delta, f.full, f.active)
	}
	if len(resolver.scopeIDs) != 0 || len(resolver.fullScopeIDs) != 1 {
		t.Fatalf("baseline reads = %d, state reads = %d; want 0 and 1 (the sweep path reuses its state read)",
			len(resolver.scopeIDs), len(resolver.fullScopeIDs))
	}
}

// TestSyncGitRepositoriesDiffsChainedDeltaFromResolver drives the chained
// baseline end to end from the resolver through the sync loop and the
// selection builder into the snapshot's union base.
func TestSyncGitRepositoriesDiffsChainedDeltaFromResolver(t *testing.T) {
	f := newCumulativeFixture(t)
	reposDir := t.TempDir()
	repoPath := f.moveIntoReposDir(t, reposDir)
	baseline := f.chainBaseline()
	resolver := &stubBaselineResolver{baseline: &baseline}
	config := RepoSyncConfig{SourceMode: "explicit", ReposDir: reposDir, GitAuthMethod: "none", CloneDepth: 50}
	synced, err := syncGitRepositoriesWithLogger(context.Background(), config, []string{"github/org/repo"},
		discardLogger(), gitDeltaBaseline{Resolver: resolver})
	if err != nil {
		t.Fatalf("syncGitRepositoriesWithLogger() error = %v", err)
	}
	delta, ok := synced.DeltaByRepoPath[repoPath]
	if !ok {
		t.Fatalf("no delta for %q; deltas = %#v", repoPath, synced.DeltaByRepoPath)
	}
	if delta.UnionBaseCommitSHA != f.full || delta.BaselineCommitSHA != f.active {
		t.Fatalf("delta union base = %q, baseline = %q; want %q and %q", delta.UnionBaseCommitSHA, delta.BaselineCommitSHA, f.full, f.active)
	}
	selected := buildSelectedRepositories(config, synced.SelectedRepoPaths, synced.DeltaByRepoPath, nil, nil, nil, nil, nil)
	if len(selected) != 1 || selected[0].DeltaUnionBaseCommitSHA != f.full || selected[0].DeltaBaselineCommitSHA != f.active {
		t.Fatalf("selected = %+v, want one delta selection with union base %q and baseline %q", selected, f.full, f.active)
	}
	if len(resolver.scopeIDs) != 1 {
		t.Fatalf("baseline reads = %d, want 1 (sweep off: one DeltaSyncBaseline statement)", len(resolver.scopeIDs))
	}
}

// TestSyncGitRepositoriesMultiPRChainedDeltaLifecycle drives a 6-PR webhook
// sequence (add -> modify -> rename -> rename -> delete-only -> re-add+modify)
// through WebhookTriggerRepositorySelector and verifies per-hop targets,
// tombstones, baseline/union-base commits, and delta_incremental propagation.
func TestSyncGitRepositoriesMultiPRChainedDeltaLifecycle(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_AUTHOR_NAME", "eshu")
	t.Setenv("GIT_AUTHOR_EMAIL", "eshu@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "eshu")
	t.Setenv("GIT_COMMITTER_EMAIL", "eshu@example.com")

	root := t.TempDir()
	src := filepath.Join(root, "src")
	remote := filepath.Join(root, "remote.git")
	reposDir := filepath.Join(root, "repos")
	repoPath := filepath.Join(reposDir, "org", "repo")

	runGit(t, root, "init", "-q", "-b", "main", src)
	writeFixtureFile(t, filepath.Join(src, "a.go"), "package p\nfunc a() {}\n")
	writeFixtureFile(t, filepath.Join(src, "b.go"), "package p\nfunc b() {}\n")
	for i := range 10 {
		writeFixtureFile(t, filepath.Join(src, fmt.Sprintf("g%d.go", i)), fmt.Sprintf("package p\nfunc g%d() {}\n", i))
	}
	commitAndPush := func(msg string) string {
		t.Helper()
		runGit(t, src, "add", "-A")
		runGit(t, src, "commit", "-qm", msg)
		sha := runGit(t, src, "rev-parse", "HEAD")
		if _, err := os.Stat(remote); err == nil {
			runGit(t, remote, "fetch", "-q", src, "main:main")
		}
		return sha
	}

	baseSHA := commitAndPush("F")
	runGit(t, root, "clone", "-q", "--bare", src, remote)
	if err := os.MkdirAll(filepath.Dir(repoPath), 0o755); err != nil {
		t.Fatalf("mkdir reposDir: %v", err)
	}
	runGit(t, root, "clone", "-q", "file://"+remote, repoPath)

	type prHop struct {
		name        string
		mutate      func()
		wantChanged []string
		wantDeleted []string
	}
	hops := []prHop{
		{
			name:        "PR1_add_x",
			mutate:      func() { writeFixtureFile(t, filepath.Join(src, "x.go"), "package p\nfunc x() int { return 1 }\n") },
			wantChanged: []string{"x.go"},
		},
		{
			name:        "PR2_modify_x",
			mutate:      func() { writeFixtureFile(t, filepath.Join(src, "x.go"), "package p\nfunc x() int { return 2 }\n") },
			wantChanged: []string{"x.go"},
		},
		{
			name:        "PR3_rename_x_to_y",
			mutate:      func() { runGit(t, src, "mv", "x.go", "y.go") },
			wantChanged: []string{"y.go"},
			wantDeleted: []string{"x.go"},
		},
		{
			name:        "PR4_rename_y_to_z",
			mutate:      func() { runGit(t, src, "mv", "y.go", "z.go") },
			wantChanged: []string{"z.go"},
			wantDeleted: []string{"y.go"},
		},
		{
			name:        "PR5_delete_only_z",
			mutate:      func() { runGit(t, src, "rm", "-q", "z.go") },
			wantDeleted: []string{"z.go"},
		},
		{
			name: "PR6_readd_x_and_modify_b",
			mutate: func() {
				writeFixtureFile(t, filepath.Join(src, "x.go"), "package p\nfunc x() int { return 6 }\n")
				writeFixtureFile(t, filepath.Join(src, "b.go"), "package p\nfunc b() int { return 6 }\n")
			},
			wantChanged: []string{"b.go", "x.go"},
		},
	}

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	config := reconcileTestConfig(reposDir)
	config.CloneDepth = 50
	prevSHA := baseSHA

	for i, hop := range hops {
		hop.mutate()
		headSHA := commitAndPush(hop.name)

		baseline := scope.DeltaSyncBaseline{
			ActiveCommitSHA:              prevSHA,
			ActiveIsDelta:                i > 0,
			NewestActivatedFullCommitSHA: baseSHA,
		}
		// Last projected full is >24h old to prove webhook stays fast-path delta across all hops.
		resolver := &stubBaselineResolver{
			baseline: &baseline,
			state: scope.FullReconcileState{
				HasProjectedFull:           true,
				LastProjectedFullAt:        now.Add(-48 * time.Hour),
				LastStoredFullAt:           now.Add(-48 * time.Hour),
				LastProjectedFullCommitSHA: baseSHA,
				HasLatestFull:              true,
				LatestFullAt:               now.Add(-48 * time.Hour),
				LatestFullStatus:           scope.GenerationStatusSuperseded,
				LatestFullProjected:        true,
				ActiveCommitSHA:            prevSHA,
				ActiveIsDelta:              i > 0,
			},
		}
		store := &stubWebhookTriggerStore{claimed: []webhook.StoredTrigger{{
			TriggerID: fmt.Sprintf("trigger-%d", i+1),
			Trigger: webhook.Trigger{
				Provider:             webhook.ProviderGitHub,
				Decision:             webhook.DecisionAccepted,
				RepositoryExternalID: "77",
				RepositoryFullName:   "org/repo",
				DefaultBranch:        "main",
				TargetSHA:            headSHA,
			},
		}}}
		selector := WebhookTriggerRepositorySelector{
			Config:           config,
			Store:            store,
			Owner:            "collector-git",
			Now:              func() time.Time { return now.Add(time.Duration(i) * time.Minute) },
			Logger:           discardLogger(),
			BaselineResolver: resolver,
		}
		batch, err := selector.SelectRepositories(context.Background())
		if err != nil {
			t.Fatalf("%s: SelectRepositories() error = %v", hop.name, err)
		}
		if len(batch.Repositories) != 1 {
			t.Fatalf("%s: len(Repositories) = %d, want 1", hop.name, len(batch.Repositories))
		}
		got := batch.Repositories[0]
		if got.Reconcile {
			t.Fatalf("%s: forced reconcile (reason=%q), want fast-path delta", hop.name, got.ReconcileReason)
		}
		if !got.Delta || !got.DeltaIncremental {
			t.Fatalf("%s: Delta=%v DeltaIncremental=%v, want true/true", hop.name, got.Delta, got.DeltaIncremental)
		}
		if got.DeltaBaselineCommitSHA != prevSHA || got.DeltaUnionBaseCommitSHA != baseSHA || got.SourceCommitSHA != headSHA {
			t.Fatalf("%s: commits = (baseline=%q, union=%q, source=%q), want (%q, %q, %q)",
				hop.name, got.DeltaBaselineCommitSHA, got.DeltaUnionBaseCommitSHA, got.SourceCommitSHA, prevSHA, baseSHA, headSHA)
		}
		gotChanged := make([]string, 0, len(got.FileTargets))
		for _, target := range got.FileTargets {
			gotChanged = append(gotChanged, filepath.Base(target))
		}
		if !slices.Equal(gotChanged, hop.wantChanged) {
			t.Fatalf("%s: FileTargets = %v, want %v", hop.name, gotChanged, hop.wantChanged)
		}
		if !slices.Equal(got.DeletedRelativePaths, hop.wantDeleted) {
			t.Fatalf("%s: DeletedRelativePaths = %v, want %v", hop.name, got.DeletedRelativePaths, hop.wantDeleted)
		}
		prevSHA = headSHA
	}
}
