// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/prescancache"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/webhook"
)

const (
	chainedWebhookGoPackages        = 16
	chainedWebhookGoFilesPerPackage = 14 // plus 1 iface.go per package = 15 files/pkg (240 Go files)
	chainedWebhookTSDirs            = 8
	chainedWebhookTSFilesPerDir     = 10 // 80 TypeScript files
	chainedWebhookPyDirs            = 7
	chainedWebhookPyFilesPerDir     = 11 // 77 Python files
	// 1 go.mod + 1 .github/workflows/ci.yml + 1 pkg/dep/dep.go
	// + 16*(1 iface.go + 14 handlers) + 80 TypeScript + 77 Python = 400 files.
	chainedWebhookBaseFileCount = 3 +
		chainedWebhookGoPackages*(1+chainedWebhookGoFilesPerPackage) +
		chainedWebhookTSDirs*chainedWebhookTSFilesPerDir +
		chainedWebhookPyDirs*chainedWebhookPyFilesPerDir
	chainedWebhookPRCount = 20
)

// chainedBenchGit runs git for a benchmark or test fixture with maintenance
// and auto-gc disabled so detached background maintenance never races TempDir
// cleanup or subsequent benchmark iterations.
func chainedBenchGit(tb testing.TB, dir string, args ...string) string {
	tb.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- test/benchmark fixture, controlled args
	cmd.Env = append(append(os.Environ(), scratchGitEnv...),
		"GIT_AUTHOR_NAME=eshu",
		"GIT_AUTHOR_EMAIL=eshu@example.com",
		"GIT_COMMITTER_NAME=eshu",
		"GIT_COMMITTER_EMAIL=eshu@example.com",
	)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		tb.Fatalf("git %v in %s: %v\nstderr: %s", args, dir, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out))
}

func writeChainedFixtureFile(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		tb.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		tb.Fatalf("write %s: %v", path, err)
	}
}

func withChainedDiscoveryWalkCounter(tb testing.TB) *atomic.Int64 {
	tb.Helper()
	var count atomic.Int64
	orig := resolveNativeSnapshotFileSetFn
	resolveNativeSnapshotFileSetFn = func(
		repoPath string,
		registry parser.Registry,
		opts discovery.Options,
	) (discovery.RepoFileSet, discovery.DiscoveryStats, bool, error) {
		count.Add(1)
		return orig(repoPath, registry, opts)
	}
	tb.Cleanup(func() {
		resolveNativeSnapshotFileSetFn = orig
	})
	return &count
}

type chainedWebhookStageCounts struct {
	discoveryWalkSkipped bool
	sawDiscoveryStage    bool
	importPreScanFiles   int
	importCacheHit       bool
	goPass1Scanned       int
	goPass5Scanned       int
	goCacheHit           bool
}

// chainedStageLogHandler captures per-stage snapshot counters emitted via
// NativeRepositorySnapshotter.recordSnapshotStageAt without fragile text parsing.
type chainedStageLogHandler struct {
	mu     sync.Mutex
	counts chainedWebhookStageCounts
}

func (h *chainedStageLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *chainedStageLogHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Message != "collector snapshot stage completed" {
		return nil
	}
	var stage string
	attrs := make(map[string]slog.Value, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value
		if a.Key == "stage" {
			stage = a.Value.String()
		}
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	switch stage {
	case telemetry.SnapshotStageDiscovery:
		h.counts.sawDiscoveryStage = true
		if v, ok := attrs["prescan_discovery_walk_skipped"]; ok {
			h.counts.discoveryWalkSkipped = v.Bool()
		}
	case telemetry.SnapshotStagePreScan:
		if v, ok := attrs["file_count"]; ok {
			h.counts.importPreScanFiles = int(v.Int64())
		}
		if v, ok := attrs["prescan_cache_hit"]; ok {
			h.counts.importCacheHit = v.Bool()
		}
	case telemetry.SnapshotStageGoPackageSemanticPreScan:
		if v, ok := attrs["go_pass1_scanned"]; ok {
			h.counts.goPass1Scanned = int(v.Int64())
		}
		if v, ok := attrs["go_pass5_scanned"]; ok {
			h.counts.goPass5Scanned = int(v.Int64())
		}
		if v, ok := attrs["prescan_cache_hit"]; ok {
			h.counts.goCacheHit = v.Bool()
		}
	}
	return nil
}

func (h *chainedStageLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *chainedStageLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *chainedStageLogHandler) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.counts = chainedWebhookStageCounts{}
}

func (h *chainedStageLogHandler) snapshot() chainedWebhookStageCounts {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.counts
}

type chainedWebhookFixture struct {
	root     string
	src      string
	remote   string
	reposDir string
	repoPath string
	baseSHA  string
}

func goPackageIfaceSource(pkgIdx int) string {
	return fmt.Sprintf(
		"package svc%02d\n\nimport \"example.com/chainedbench/pkg/dep\"\n\ntype Provider interface {\n\tClient() *dep.Client\n}\n",
		pkgIdx,
	)
}

func goHandlerSource(pkgIdx, fileIdx, version int, method string) string {
	return fmt.Sprintf(
		"package svc%02d\n\nfunc Handle%02d_%02d(p Provider) int {\n\treturn p.Client().%s() + %d\n}\n",
		pkgIdx, pkgIdx, fileIdx, method, pkgIdx*100+fileIdx+version,
	)
}

func tsComponentSource(dirIdx, fileIdx, version int) string {
	return fmt.Sprintf(
		"export class Component%02d_%02d {\n  render(): number {\n    return %d;\n  }\n}\n",
		dirIdx, fileIdx, dirIdx*100+fileIdx+version,
	)
}

func pyWorkerSource(dirIdx, fileIdx, version int) string {
	return fmt.Sprintf(
		"class Worker%02d_%02d:\n    def run(self) -> int:\n        return %d\n",
		dirIdx, fileIdx, dirIdx*100+fileIdx+version,
	)
}

func newChainedWebhookFixture(tb testing.TB) chainedWebhookFixture {
	tb.Helper()
	root, err := filepath.EvalSymlinks(tb.TempDir())
	if err != nil {
		tb.Fatalf("resolve temp dir: %v", err)
	}
	f := chainedWebhookFixture{
		root:     root,
		src:      filepath.Join(root, "src"),
		remote:   filepath.Join(root, "remote.git"),
		reposDir: filepath.Join(root, "repos"),
		repoPath: filepath.Join(root, "repos", "org", "repo"),
	}
	chainedBenchGit(tb, root, "init", "-q", "-b", "main", f.src)
	chainedBenchGit(tb, f.src, "config", "maintenance.auto", "false")
	chainedBenchGit(tb, f.src, "config", "gc.auto", "0")

	writeChainedFixtureFile(tb, filepath.Join(f.src, "go.mod"), "module example.com/chainedbench\n\ngo 1.24\n")
	writeChainedFixtureFile(tb, filepath.Join(f.src, ".github", "workflows", "ci.yml"),
		workflowImageDeltaFixture("ghcr.io/acme/chained-ci:v1"))
	writeChainedFixtureFile(tb, filepath.Join(f.src, "pkg", "dep", "dep.go"),
		"package dep\n\ntype Client struct{}\n\nfunc (Client) Ping() int { return 1 }\nfunc (Client) Pong() int { return 2 }\n")

	for pkgIdx := range chainedWebhookGoPackages {
		writeChainedFixtureFile(tb, filepath.Join(f.src, "pkg", fmt.Sprintf("svc%02d", pkgIdx), "iface.go"), goPackageIfaceSource(pkgIdx))
		for fileIdx := range chainedWebhookGoFilesPerPackage {
			p := filepath.Join(f.src, "pkg", fmt.Sprintf("svc%02d", pkgIdx), fmt.Sprintf("handler_%02d.go", fileIdx))
			writeChainedFixtureFile(tb, p, goHandlerSource(pkgIdx, fileIdx, 0, "Ping"))
		}
	}
	for dirIdx := range chainedWebhookTSDirs {
		for fileIdx := range chainedWebhookTSFilesPerDir {
			p := filepath.Join(f.src, "web", fmt.Sprintf("mod%02d", dirIdx), fmt.Sprintf("comp_%02d.ts", fileIdx))
			writeChainedFixtureFile(tb, p, tsComponentSource(dirIdx, fileIdx, 0))
		}
	}
	for dirIdx := range chainedWebhookPyDirs {
		for fileIdx := range chainedWebhookPyFilesPerDir {
			p := filepath.Join(f.src, "py", fmt.Sprintf("mod%02d", dirIdx), fmt.Sprintf("worker_%02d.py", fileIdx))
			writeChainedFixtureFile(tb, p, pyWorkerSource(dirIdx, fileIdx, 0))
		}
	}

	chainedBenchGit(tb, f.src, "add", "-A")
	chainedBenchGit(tb, f.src, "commit", "-qm", "C0_full_seed")
	f.baseSHA = chainedBenchGit(tb, f.src, "rev-parse", "HEAD")

	chainedBenchGit(tb, root, "clone", "-q", "--bare", f.src, f.remote)
	if err := os.MkdirAll(filepath.Dir(f.repoPath), 0o750); err != nil {
		tb.Fatalf("mkdir %s: %v", filepath.Dir(f.repoPath), err)
	}
	chainedBenchGit(tb, root, "clone", "-q", "file://"+f.remote, f.repoPath)
	for _, repo := range []string{f.remote, f.repoPath} {
		chainedBenchGit(tb, repo, "config", "maintenance.auto", "false")
		chainedBenchGit(tb, repo, "config", "gc.auto", "0")
	}
	return f
}

func (f chainedWebhookFixture) commitAndPush(tb testing.TB, msg string) string {
	tb.Helper()
	chainedBenchGit(tb, f.src, "add", "-A")
	chainedBenchGit(tb, f.src, "commit", "-qm", msg)
	sha := chainedBenchGit(tb, f.src, "rev-parse", "HEAD")
	chainedBenchGit(tb, f.remote, "fetch", "-q", f.src, "main:main")
	return sha
}

// TestChainedWebhook20PRSequenceEquivalenceAndConstantWork drives a 20-PR
// sequential webhook lifecycle on a 400-file polyglot repository through
// WebhookTriggerRepositorySelector -> NativeRepositorySnapshotter (with warm
// prescancache v2) -> buildStreamingGeneration and proves:
//  1. Every PR stays fast-path delta even with a >24h-elapsed FullReconcileState.
//  2. Zero full-repo discovery walks occur across all 20 warm fenced PRs.
//  3. Parsed files, pre-scanned files, and emitted facts stay constant O(changed)
//     (including 0 parsed files on the delete-only PR, and PR 20 matching PR 1).
//  4. Folding [F, D1, ..., D20] via facts.OverlayDeltaChain and
//     canonical.BuildMaterialization matches a cold full index at commit 20.
func TestChainedWebhook20PRSequenceEquivalenceAndConstantWork(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")

	walkCount := withChainedDiscoveryWalkCounter(t)
	f := newChainedWebhookFixture(t)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v", err)
	}
	stageHandler := &chainedStageLogHandler{}
	snapshotter := NativeRepositorySnapshotter{
		Engine: engine,
		Logger: slog.New(stageHandler),
	}

	config := reconcileTestConfig(f.reposDir)
	config.CloneDepth = 50
	observedBase := time.Date(2026, time.December, 27, 12, 0, 0, 0, time.UTC)

	// 1. Seed full snapshot F at C0 (warms prescancache v2 under ReposDir).
	seedSelection := buildSelectedRepositories(
		config,
		[]string{f.repoPath},
		nil,
		nil,
		map[string]string{f.repoPath: f.baseSHA},
		nil,
		nil,
		nil,
	)
	if len(seedSelection) != 1 || seedSelection[0].PrescanCacheDir == "" {
		t.Fatalf("seed selection = %+v, want 1 repository with PrescanCacheDir", seedSelection)
	}
	repoMeta, err := repositoryidentity.MetadataFor(filepath.Base(f.repoPath), f.repoPath, seedSelection[0].RemoteURL)
	if err != nil {
		t.Fatalf("MetadataFor() error = %v", err)
	}
	seedSnap, err := snapshotter.SnapshotRepository(context.Background(), seedSelection[0])
	if err != nil {
		t.Fatalf("seed SnapshotRepository(C0) error = %v", err)
	}
	if seedSnap.FileCount != chainedWebhookBaseFileCount {
		t.Fatalf("seed FileCount = %d, want %d", seedSnap.FileCount, chainedWebhookBaseFileCount)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("seed discovery walkCount = %d, want 1", walkCount.Load())
	}
	seedBuilt := buildStreamingGeneration(f.repoPath, repoMeta, "run-C0", observedBase, seedSnap, false, "")
	baseFacts := drainFactChannel(seedBuilt.Facts)

	type prHop struct {
		name              string
		mutate            func()
		wantChanged       []string
		wantDeleted       []string
		wantGoPreScanned  int
		wantImpPreScanned int
	}

	editGo := func(pkgIdx, fileIdx, prNum int) func() {
		return func() {
			p := filepath.Join(f.src, "pkg", fmt.Sprintf("svc%02d", pkgIdx), fmt.Sprintf("handler_%02d.go", fileIdx))
			writeChainedFixtureFile(t, p, goHandlerSource(pkgIdx, fileIdx, prNum, "Pong"))
		}
	}
	editTS := func(dirIdx, fileIdx, prNum int) func() {
		return func() {
			p := filepath.Join(f.src, "web", fmt.Sprintf("mod%02d", dirIdx), fmt.Sprintf("comp_%02d.ts", fileIdx))
			writeChainedFixtureFile(t, p, tsComponentSource(dirIdx, fileIdx, prNum))
		}
	}
	editPy := func(dirIdx, fileIdx, prNum int) func() {
		return func() {
			p := filepath.Join(f.src, "py", fmt.Sprintf("mod%02d", dirIdx), fmt.Sprintf("worker_%02d.py", fileIdx))
			writeChainedFixtureFile(t, p, pyWorkerSource(dirIdx, fileIdx, prNum))
		}
	}

	hops := []prHop{
		{
			name:              "PR01_edit_go_svc00",
			mutate:            editGo(0, 0, 1),
			wantChanged:       []string{"pkg/svc00/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR02_edit_go_svc01",
			mutate:            editGo(1, 0, 2),
			wantChanged:       []string{"pkg/svc01/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR03_edit_ts_mod00",
			mutate:            editTS(0, 0, 3),
			wantChanged:       []string{"web/mod00/comp_00.ts"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR04_edit_py_mod00",
			mutate:            editPy(0, 0, 4),
			wantChanged:       []string{"py/mod00/worker_00.py"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR05_edit_go_svc02",
			mutate:            editGo(2, 0, 5),
			wantChanged:       []string{"pkg/svc02/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name: "PR06_add_go_file",
			mutate: func() {
				p := filepath.Join(f.src, "pkg", "svc03", "added_feature.go")
				writeChainedFixtureFile(t, p, "package svc03\n\nfunc AddedFeature(p Provider) int {\n\treturn p.Client().Pong() + 600\n}\n")
			},
			wantChanged:       []string{"pkg/svc03/added_feature.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR07_edit_ts_mod01",
			mutate:            editTS(1, 0, 7),
			wantChanged:       []string{"web/mod01/comp_00.ts"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR08_edit_go_svc04",
			mutate:            editGo(4, 0, 8),
			wantChanged:       []string{"pkg/svc04/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR09_edit_py_mod01",
			mutate:            editPy(1, 0, 9),
			wantChanged:       []string{"py/mod01/worker_00.py"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name: "PR10_rename_go_file",
			mutate: func() {
				chainedBenchGit(t, f.src, "mv", "pkg/svc03/added_feature.go", "pkg/svc03/renamed_feature.go")
			},
			wantChanged:       []string{"pkg/svc03/renamed_feature.go"},
			wantDeleted:       []string{"pkg/svc03/added_feature.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR11_edit_go_svc05",
			mutate:            editGo(5, 0, 11),
			wantChanged:       []string{"pkg/svc05/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR12_edit_ts_mod02",
			mutate:            editTS(2, 0, 12),
			wantChanged:       []string{"web/mod02/comp_00.ts"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR13_edit_py_mod02",
			mutate:            editPy(2, 0, 13),
			wantChanged:       []string{"py/mod02/worker_00.py"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name: "PR14_delete_only_go_file",
			mutate: func() {
				chainedBenchGit(t, f.src, "rm", "-q", "pkg/svc03/renamed_feature.go")
			},
			wantDeleted:       []string{"pkg/svc03/renamed_feature.go"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 0,
		},
		{
			name:              "PR15_edit_go_svc06",
			mutate:            editGo(6, 0, 15),
			wantChanged:       []string{"pkg/svc06/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR16_edit_go_svc07",
			mutate:            editGo(7, 0, 16),
			wantChanged:       []string{"pkg/svc07/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR17_edit_ts_mod03",
			mutate:            editTS(3, 0, 17),
			wantChanged:       []string{"web/mod03/comp_00.ts"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR18_edit_py_mod03",
			mutate:            editPy(3, 0, 18),
			wantChanged:       []string{"py/mod03/worker_00.py"},
			wantGoPreScanned:  0,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR19_edit_go_svc08",
			mutate:            editGo(8, 0, 19),
			wantChanged:       []string{"pkg/svc08/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
		{
			name:              "PR20_edit_go_svc09",
			mutate:            editGo(9, 0, 20),
			wantChanged:       []string{"pkg/svc09/handler_00.go"},
			wantGoPreScanned:  1,
			wantImpPreScanned: 1,
		},
	}
	if len(hops) != chainedWebhookPRCount {
		t.Fatalf("len(hops) = %d, want %d", len(hops), chainedWebhookPRCount)
	}

	// 2. Drive PR 1..20 through WebhookTriggerRepositorySelector ->
	//    NativeRepositorySnapshotter -> buildStreamingGeneration.
	prevSHA := f.baseSHA
	deltaLayers := make([][]facts.Envelope, 0, len(hops))
	factCounts := make([]int, len(hops))
	var lastScope scope.IngestionScope
	var lastGeneration scope.ScopeGeneration
	var head20SHA string

	for i, hop := range hops {
		hop.mutate()
		commitSHA := f.commitAndPush(t, hop.name)
		head20SHA = commitSHA
		prNow := observedBase.Add(time.Duration(i+1) * time.Minute)

		baseline := scope.DeltaSyncBaseline{
			ActiveCommitSHA:              prevSHA,
			ActiveIsDelta:                i > 0,
			NewestActivatedFullCommitSHA: f.baseSHA,
		}
		// 48h-elapsed FullReconcileState proves webhooks stay fast-path delta across all 20 PRs.
		resolver := &chainDepthStubResolver{
			stubBaselineResolver: &stubBaselineResolver{
				baseline: &baseline,
				state: scope.FullReconcileState{
					HasProjectedFull:           true,
					LastProjectedFullAt:        prNow.Add(-48 * time.Hour),
					LastStoredFullAt:           prNow.Add(-48 * time.Hour),
					LastProjectedFullCommitSHA: f.baseSHA,
					HasLatestFull:              true,
					LatestFullAt:               prNow.Add(-48 * time.Hour),
					LatestFullStatus:           scope.GenerationStatusSuperseded,
					LatestFullProjected:        true,
					ActiveCommitSHA:            prevSHA,
					ActiveIsDelta:              i > 0,
				},
			},
			depth: i,
		}
		store := &stubWebhookTriggerStore{claimed: []webhook.StoredTrigger{{
			TriggerID: fmt.Sprintf("trigger-pr-%02d", i+1),
			Trigger: webhook.Trigger{
				Provider:             webhook.ProviderGitHub,
				Decision:             webhook.DecisionAccepted,
				RepositoryExternalID: "4200",
				RepositoryFullName:   "org/repo",
				DefaultBranch:        "main",
				TargetSHA:            commitSHA,
			},
		}}}
		selector := WebhookTriggerRepositorySelector{
			Config:           config,
			Store:            store,
			Owner:            "collector-git",
			Now:              func() time.Time { return prNow },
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
		repo := batch.Repositories[0]
		if repo.Reconcile {
			t.Fatalf("%s: webhook forced reconcile (reason=%q), want fast-path delta", hop.name, repo.ReconcileReason)
		}
		if !repo.Delta || !repo.DeltaIncremental {
			t.Fatalf("%s: Delta=%v DeltaIncremental=%v, want true/true", hop.name, repo.Delta, repo.DeltaIncremental)
		}
		if repo.DeltaBaselineCommitSHA != prevSHA || repo.DeltaUnionBaseCommitSHA != f.baseSHA || repo.SourceCommitSHA != commitSHA {
			t.Fatalf("%s: commits = (baseline=%q, union=%q, source=%q), want (%q, %q, %q)",
				hop.name, repo.DeltaBaselineCommitSHA, repo.DeltaUnionBaseCommitSHA, repo.SourceCommitSHA, prevSHA, f.baseSHA, commitSHA)
		}

		gotChanged := make([]string, 0, len(repo.FileTargets))
		for _, target := range repo.FileTargets {
			rel, relErr := filepath.Rel(f.repoPath, target)
			if relErr != nil {
				t.Fatalf("%s: rel(%q): %v", hop.name, target, relErr)
			}
			gotChanged = append(gotChanged, filepath.ToSlash(rel))
		}
		if !slices.Equal(gotChanged, hop.wantChanged) {
			t.Fatalf("%s: FileTargets = %v, want %v", hop.name, gotChanged, hop.wantChanged)
		}
		if !slices.Equal(repo.DeletedRelativePaths, hop.wantDeleted) {
			t.Fatalf("%s: DeletedRelativePaths = %v, want %v", hop.name, repo.DeletedRelativePaths, hop.wantDeleted)
		}

		stageHandler.reset()
		walksBefore := walkCount.Load()
		snap, err := snapshotter.SnapshotRepository(context.Background(), repo)
		if err != nil {
			t.Fatalf("%s: SnapshotRepository() error = %v", hop.name, err)
		}
		if walkCount.Load() != walksBefore {
			t.Fatalf("%s: triggered full discovery walk! walks=%d, want 0 new walks", hop.name, walkCount.Load()-walksBefore)
		}
		counts := stageHandler.snapshot()
		if !counts.sawDiscoveryStage || !counts.discoveryWalkSkipped {
			t.Fatalf("%s: discovery stage = %+v, want prescan_discovery_walk_skipped=true", hop.name, counts)
		}
		if snap.FileCount != len(hop.wantChanged) || len(snap.FileData) != len(hop.wantChanged) {
			t.Fatalf("%s: parsed FileCount=%d len(FileData)=%d, want %d", hop.name, snap.FileCount, len(snap.FileData), len(hop.wantChanged))
		}
		if counts.importPreScanFiles != hop.wantImpPreScanned {
			t.Fatalf("%s: import pre-scanned files = %d, want %d", hop.name, counts.importPreScanFiles, hop.wantImpPreScanned)
		}
		if counts.goPass1Scanned != hop.wantGoPreScanned || counts.goPass5Scanned != hop.wantGoPreScanned {
			t.Fatalf("%s: Go pre-scanned = (pass1=%d, pass5=%d), want (%d, %d)",
				hop.name, counts.goPass1Scanned, counts.goPass5Scanned, hop.wantGoPreScanned, hop.wantGoPreScanned)
		}

		built := buildStreamingGeneration(f.repoPath, repoMeta, fmt.Sprintf("run-pr-%02d", i+1), prNow, snap, false, "")
		prFacts := drainFactChannel(built.Facts)
		assertDeltaIncrementalRepoFact(t, hop.name, prFacts)
		if emittedFiles := len(viewOf(prFacts).files); emittedFiles != len(hop.wantChanged) {
			t.Fatalf("%s: emitted non-tombstone file facts = %d, want %d", hop.name, emittedFiles, len(hop.wantChanged))
		}
		for _, delPath := range hop.wantDeleted {
			assertTombstoneEmittedForPath(t, hop.name, prFacts, delPath)
		}

		factCounts[i] = len(prFacts)
		deltaLayers = append(deltaLayers, prFacts)
		lastScope = built.Scope
		lastGeneration = built.Generation
		prevSHA = commitSHA
	}

	// Zero full discovery walks across all 20 PRs (only 1 walk total for C0 seed).
	if walkCount.Load() != 1 {
		t.Fatalf("total discovery walks across seed + 20 PRs = %d, want 1 (0 across 20 PRs)", walkCount.Load())
	}
	// Constant O(changed) emitted facts: PR 20 (single Go handler edit) must match PR 1 (single Go handler edit).
	if factCounts[0] == 0 || factCounts[chainedWebhookPRCount-1] != factCounts[0] {
		t.Fatalf("emitted facts grew across chained PRs: PR1=%d PR20=%d (all=%v), want constant PR20 == PR1",
			factCounts[0], factCounts[chainedWebhookPRCount-1], factCounts)
	}

	// 3. Fold [F, D1, ..., D20] and compare against a cold full index at commit 20.
	folded, err := facts.OverlayDeltaChain(baseFacts, deltaLayers)
	if err != nil {
		t.Fatalf("OverlayDeltaChain(F, D1..D20) error = %v", err)
	}

	coldSelection := buildSelectedRepositories(
		config,
		[]string{f.repoPath},
		nil,
		nil,
		map[string]string{f.repoPath: head20SHA},
		nil,
		nil,
		nil,
	)[0]
	coldSelection.PrescanCacheDir = ""
	coldSnap, err := snapshotter.SnapshotRepository(context.Background(), coldSelection)
	if err != nil {
		t.Fatalf("cold full SnapshotRepository(C20) error = %v", err)
	}
	coldBuilt := buildStreamingGeneration(f.repoPath, repoMeta, "run-cold-C20", observedBase.Add(time.Hour), coldSnap, false, "")
	coldFacts := drainFactChannel(coldBuilt.Facts)

	gotView, wantView := viewOf(folded), viewOf(coldFacts)
	if len(wantView.files) != chainedWebhookBaseFileCount {
		t.Fatalf("cold full at C20 files = %d, want %d", len(wantView.files), chainedWebhookBaseFileCount)
	}
	if !slices.Equal(gotView.files, wantView.files) {
		t.Fatalf("folded files != cold full at C20 (got=%d, want=%d)", len(gotView.files), len(wantView.files))
	}
	if !maps.Equal(gotView.contentDigest, wantView.contentDigest) {
		t.Fatalf("folded content digests != cold full at C20")
	}
	if !maps.EqualFunc(gotView.entityKeys, wantView.entityKeys, slices.Equal[[]string]) {
		t.Fatalf("folded content_entity keys != cold full at C20")
	}
	for key := range wantView.other {
		if !gotView.other[key] {
			t.Errorf("folded chain lacks repository-scoped key %s present in cold full", key)
		}
	}
	for key := range gotView.other {
		if !wantView.other[key] {
			t.Errorf("folded chain carries extra repository-scoped key %s absent in cold full", key)
		}
	}

	lastGeneration.DeltaUnionBaseGenerationID = seedBuilt.Generation.GenerationID
	foldedMat, _, err := canonical.BuildMaterialization(lastScope, lastGeneration, folded)
	if err != nil {
		t.Fatalf("BuildMaterialization(folded) error = %v", err)
	}
	coldMat, _, err := canonical.BuildMaterialization(coldBuilt.Scope, coldBuilt.Generation, coldFacts)
	if err != nil {
		t.Fatalf("BuildMaterialization(cold full) error = %v", err)
	}
	if g, w := materializedFiles(foldedMat), materializedFiles(coldMat); !slices.Equal(g, w) {
		t.Fatalf("materialized files mismatch (got=%d, want=%d)", len(g), len(w))
	}
	if g, w := materializedEntities(foldedMat), materializedEntities(coldMat); !maps.EqualFunc(g, w, slices.Equal[[]string]) {
		t.Fatalf("materialized entities mismatch between folded 20-PR chain and cold full")
	}
	if g, w := materializedDirectories(foldedMat), materializedDirectories(coldMat); !slices.Equal(g, w) {
		t.Fatalf("materialized directories mismatch (got=%d, want=%d)", len(g), len(w))
	}
}

// buildChainedBenchmarkCommits creates 20 sequential PR-merge commits on top of
// f.baseSHA, each modifying 1 distinct Go handler file across packages so
// cumulative fullCommit..Ck touches 1, 2, ..., 20 files (210 parses total)
// while chained activeCommit..Ck touches 1 file per PR (20 parses total).
func buildChainedBenchmarkCommits(b *testing.B, f chainedWebhookFixture) []string {
	b.Helper()
	commits := make([]string, 0, chainedWebhookPRCount+1)
	commits = append(commits, f.baseSHA)
	for pr := 1; pr <= chainedWebhookPRCount; pr++ {
		pkgIdx := (pr - 1) % chainedWebhookGoPackages
		fileIdx := (pr - 1) / chainedWebhookGoPackages
		p := filepath.Join(f.src, "pkg", fmt.Sprintf("svc%02d", pkgIdx), fmt.Sprintf("handler_%02d.go", fileIdx))
		writeChainedFixtureFile(b, p, goHandlerSource(pkgIdx, fileIdx, pr, "Pong"))
		sha := f.commitAndPush(b, fmt.Sprintf("PR%02d", pr))
		commits = append(commits, sha)
	}
	// Pull all 20 commits into the checkout's local object database once so
	// per-step checkout resets are local git operations without network/fetch
	// noise, then reset checkout back to C0.
	chainedBenchGit(b, f.repoPath, "fetch", "-q", "origin", "main")
	chainedBenchGit(b, f.repoPath, "checkout", "-q", f.baseSHA)
	return commits
}

// BenchmarkChainedWebhook20PRSequence compares the pre-change cumulative delta
// + full discovery/pre-scan path against the new chained active..head delta +
// warm prescancache v2 path across 20 sequential 1-file PR merges on a 400-file
// polyglot repository.
func BenchmarkChainedWebhook20PRSequence(b *testing.B) {
	b.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	b.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")

	f := newChainedWebhookFixture(b)
	commits := buildChainedBenchmarkCommits(b, f)

	engine, err := parser.DefaultEngine()
	if err != nil {
		b.Fatalf("DefaultEngine() error = %v", err)
	}
	snapshotter := NativeRepositorySnapshotter{
		Engine: engine,
		Logger: discardLogger(),
	}
	config := reconcileTestConfig(f.reposDir)
	config.CloneDepth = 50
	observedAt := time.Date(2026, time.December, 27, 12, 0, 0, 0, time.UTC)

	seedSel := buildSelectedRepositories(
		config,
		[]string{f.repoPath},
		nil,
		nil,
		map[string]string{f.repoPath: f.baseSHA},
		nil,
		nil,
		nil,
	)[0]
	repoMeta, err := repositoryidentity.MetadataFor(filepath.Base(f.repoPath), f.repoPath, seedSel.RemoteURL)
	if err != nil {
		b.Fatalf("MetadataFor() error = %v", err)
	}
	scopeID := buildScope(repoMeta, seedSel.Ref).ScopeID

	// Seed the C0 prescan cache once and save its pristine JSON bytes so each
	// b.N iteration of after_chained_incremental_prescan resets cleanly to C0.
	seedSnap, err := snapshotter.SnapshotRepository(context.Background(), seedSel)
	if err != nil {
		b.Fatalf("seed SnapshotRepository(C0) error = %v", err)
	}
	if seedSnap.FileCount != chainedWebhookBaseFileCount {
		b.Fatalf("seed FileCount = %d, want %d", seedSnap.FileCount, chainedWebhookBaseFileCount)
	}
	liveCachePath := prescancache.CachePath(seedSel.PrescanCacheDir, scopeID, f.repoPath)
	seedCacheBytes, err := os.ReadFile(liveCachePath)
	if err != nil {
		b.Fatalf("read seeded prescan cache %q: %v", liveCachePath, err)
	}

	b.Run("before_cumulative_full_prescan", func(b *testing.B) {
		walkCount := withChainedDiscoveryWalkCounter(b)
		ctx := context.Background()
		var totalParsedFiles int64
		var totalFacts int64
		var commit1Total time.Duration
		var commit20Total time.Duration

		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			chainedBenchGit(b, f.repoPath, "checkout", "-q", f.baseSHA)
			b.StartTimer()

			prevSHA := f.baseSHA
			for pr := 1; pr <= chainedWebhookPRCount; pr++ {
				commitSHA := commits[pr]
				b.StopTimer()
				chainedBenchGit(b, f.repoPath, "checkout", "-q", commitSHA)
				b.StartTimer()

				stepStart := time.Now()
				delta, diffErr := gitDiffDelta(ctx, config, f.repoPath, "", f.baseSHA, commitSHA)
				if diffErr != nil || delta.IsEmpty() {
					b.Fatalf("PR%02d gitDiffDelta(%s..%s) = (%+v, %v)", pr, f.baseSHA, commitSHA, delta, diffErr)
				}
				delta.BaselineCommitSHA = prevSHA
				delta.UnionBaseCommitSHA = f.baseSHA
				sel := buildSelectedRepositories(
					config,
					[]string{f.repoPath},
					map[string]GitSyncDelta{f.repoPath: delta},
					nil,
					map[string]string{f.repoPath: commitSHA},
					nil,
					nil,
					nil,
				)[0]
				sel.PrescanCacheDir = ""
				sel.DeltaIncremental = false

				snap, snapErr := snapshotter.SnapshotRepository(ctx, sel)
				if snapErr != nil {
					b.Fatalf("PR%02d SnapshotRepository() error = %v", pr, snapErr)
				}
				if snap.FileCount != pr {
					b.Fatalf("PR%02d cumulative FileCount = %d, want %d", pr, snap.FileCount, pr)
				}
				built := buildStreamingGeneration(f.repoPath, repoMeta, fmt.Sprintf("before-%d-%02d", i, pr), observedAt, snap, false, "")
				var prFacts int64
				for range built.Facts {
					prFacts++
				}
				if prFacts == 0 {
					b.Fatalf("PR%02d emitted 0 facts", pr)
				}
				stepDur := time.Since(stepStart)

				totalParsedFiles += int64(snap.FileCount)
				totalFacts += prFacts
				if pr == 1 {
					commit1Total += stepDur
				} else if pr == chainedWebhookPRCount {
					commit20Total += stepDur
				}
				prevSHA = commitSHA
			}
		}
		b.StopTimer()

		iters := float64(b.N)
		commit1Ms := float64(commit1Total.Microseconds()) / 1000.0 / iters
		commit20Ms := float64(commit20Total.Microseconds()) / 1000.0 / iters
		ratio := 0.0
		if commit1Ms > 0 {
			ratio = commit20Ms / commit1Ms
		}
		b.ReportMetric(float64(totalParsedFiles)/iters, "parsed_files/op")
		b.ReportMetric(float64(walkCount.Load())/iters, "discovery_walks/op")
		b.ReportMetric(float64(totalFacts)/iters, "facts_emitted/op")
		b.ReportMetric(commit1Ms, "commit1_ms")
		b.ReportMetric(commit20Ms, "commit20_ms")
		b.ReportMetric(ratio, "commit20_over_commit1_ratio")
	})

	b.Run("after_chained_incremental_prescan", func(b *testing.B) {
		walkCount := withChainedDiscoveryWalkCounter(b)
		ctx := context.Background()
		var totalParsedFiles int64
		var totalFacts int64
		var commit1Total time.Duration
		var commit20Total time.Duration

		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			chainedBenchGit(b, f.repoPath, "checkout", "-q", f.baseSHA)
			if err := os.WriteFile(liveCachePath, seedCacheBytes, 0o600); err != nil {
				b.Fatalf("restore seeded prescan cache: %v", err)
			}
			b.StartTimer()

			prevSHA := f.baseSHA
			for pr := 1; pr <= chainedWebhookPRCount; pr++ {
				commitSHA := commits[pr]
				b.StopTimer()
				chainedBenchGit(b, f.repoPath, "checkout", "-q", commitSHA)
				b.StartTimer()

				stepStart := time.Now()
				delta, reason, diffErr := cumulativeGitDelta(ctx, config, f.repoPath, "", prevSHA, f.baseSHA, commitSHA)
				if diffErr != nil || reason != "" || delta.IsEmpty() {
					b.Fatalf("PR%02d cumulativeGitDelta(%s..%s) = (%+v, reason=%q, err=%v)", pr, prevSHA, commitSHA, delta, reason, diffErr)
				}
				delta.BaselineCommitSHA = prevSHA
				delta.UnionBaseCommitSHA = f.baseSHA
				sel := buildSelectedRepositories(
					config,
					[]string{f.repoPath},
					map[string]GitSyncDelta{f.repoPath: delta},
					nil,
					map[string]string{f.repoPath: commitSHA},
					nil,
					nil,
					nil,
				)[0]

				snap, snapErr := snapshotter.SnapshotRepository(ctx, sel)
				if snapErr != nil {
					b.Fatalf("PR%02d SnapshotRepository() error = %v", pr, snapErr)
				}
				if snap.FileCount != 1 {
					b.Fatalf("PR%02d chained FileCount = %d, want 1", pr, snap.FileCount)
				}
				built := buildStreamingGeneration(f.repoPath, repoMeta, fmt.Sprintf("after-%d-%02d", i, pr), observedAt, snap, false, "")
				var prFacts int64
				for range built.Facts {
					prFacts++
				}
				if prFacts == 0 {
					b.Fatalf("PR%02d emitted 0 facts", pr)
				}
				stepDur := time.Since(stepStart)

				totalParsedFiles += int64(snap.FileCount)
				totalFacts += prFacts
				if pr == 1 {
					commit1Total += stepDur
				} else if pr == chainedWebhookPRCount {
					commit20Total += stepDur
				}
				prevSHA = commitSHA
			}
		}
		b.StopTimer()

		if walkCount.Load() != 0 {
			b.Fatalf("after_chained_incremental_prescan triggered %d discovery walks, want 0", walkCount.Load())
		}
		iters := float64(b.N)
		commit1Ms := float64(commit1Total.Microseconds()) / 1000.0 / iters
		commit20Ms := float64(commit20Total.Microseconds()) / 1000.0 / iters
		ratio := 0.0
		if commit1Ms > 0 {
			ratio = commit20Ms / commit1Ms
		}
		b.ReportMetric(float64(totalParsedFiles)/iters, "parsed_files/op")
		b.ReportMetric(float64(walkCount.Load())/iters, "discovery_walks/op")
		b.ReportMetric(float64(totalFacts)/iters, "facts_emitted/op")
		b.ReportMetric(commit1Ms, "commit1_ms")
		b.ReportMetric(commit20Ms, "commit20_ms")
		b.ReportMetric(ratio, "commit20_over_commit1_ratio")
	})
}
