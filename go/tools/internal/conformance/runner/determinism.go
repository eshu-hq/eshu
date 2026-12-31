// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
	concurrentreplay "github.com/eshu-hq/eshu/go/tools/internal/replay/concurrent"
	gcpsynth "github.com/eshu-hq/eshu/go/tools/internal/synth/gcp"
)

// DeterminismOptions configures the multi-worker determinism matrix.
type DeterminismOptions struct {
	RepoRoot      string
	Workers       []int
	Projects      int
	Resources     int
	Seed          uint64
	Contention    bool
	DeadLetters   bool
	Teeth         bool
	NoDocker      bool
	PostgresDSN   string
	Neo4jURI      string
	Neo4jUser     string
	Neo4jPassword string
	Neo4jDatabase string
	DrainTimeout  time.Duration
	Keep          bool
	Progress      io.Writer
}

func (o *DeterminismOptions) applyDefaults() error {
	if len(o.Workers) == 0 {
		o.Workers = []int{1, 2, 4}
	}
	for _, w := range o.Workers {
		if w <= 0 {
			return fmt.Errorf("worker count must be positive, got %d", w)
		}
	}
	if o.Teeth && len(o.Workers) < 2 {
		return errors.New("determinism-teeth verification requires at least two worker counts")
	}
	if !o.NoDocker && len(o.Workers) < 2 {
		return fmt.Errorf("cross-worker determinism requires at least two worker counts, got %d", len(o.Workers))
	}
	if o.NoDocker && (len(o.Workers) > 1 || o.DeadLetters) {
		return errors.New("-no-docker cannot run multi-cell determinism matrices (external Postgres/Neo4j state is not wiped between cells, which would make cross-worker comparisons vacuous); omit -no-docker for isolated Docker cells or pass a single -workers value with -dead-letters=false")
	}
	if o.Projects <= 0 {
		o.Projects = 8
	}
	if o.Resources <= 0 {
		o.Resources = 64
	}
	if o.Seed == 0 {
		o.Seed = 4580
	}
	if o.DrainTimeout <= 0 {
		o.DrainTimeout = 3 * time.Minute
	}
	if o.Progress == nil {
		o.Progress = io.Discard
	}
	return nil
}

// RunDeterminism drives identical synthetic multi-scope workloads across every
// configured worker count against freshly provisioned Postgres + Neo4j stacks
// and asserts byte-identical canonical graph digests and (when enabled)
// identical dead-letter sets.
func RunDeterminism(ctx context.Context, opts DeterminismOptions) (SuiteReport, error) {
	suiteStart := time.Now()
	report := SuiteReport{Suite: "determinism"}

	if err := opts.applyDefaults(); err != nil {
		return report, fmt.Errorf("determinism options: %w", err)
	}
	repoRoot := opts.RepoRoot
	if repoRoot == "" {
		var err error
		repoRoot, err = stack.FindRepoRoot("")
		if err != nil {
			return report, fmt.Errorf("locate repository root: %w", err)
		}
	}

	workDir, err := os.MkdirTemp("", "eshu-conformance-determinism-*")
	if err != nil {
		return report, fmt.Errorf("create scratch dir: %w", err)
	}
	if !opts.Keep {
		defer func() { _ = os.RemoveAll(workDir) }()
	}

	cassettes, synthBytes, err := generateDeterminismCassettes(workDir, opts)
	if err != nil {
		return report, err
	}

	logf(opts.Progress, "building ingester and reducer binaries...")
	bins, err := stack.BuildBinaries(ctx, repoRoot, filepath.Join(workDir, "bin"), stack.BuildOptions{
		NeedStandardReducer: !opts.Teeth,
		NeedTeethReducer:    opts.Teeth,
	})
	if err != nil {
		return report, fmt.Errorf("build host binaries: %w", err)
	}

	reducerBin := bins.Reducer
	if opts.Teeth {
		reducerBin = bins.ReducerTeeth
	}

	matrixChecks, err := runGraphDeterminismMatrix(ctx, workDir, opts, bins.Ingester, reducerBin, cassettes)
	for _, c := range matrixChecks {
		report.Add(c)
	}
	if err == nil && opts.DeadLetters && !opts.Teeth {
		dlChecks := runDeadLetterDeterminismMatrix(ctx, workDir, opts, bins.Ingester, bins.Reducer, synthBytes)
		for _, c := range dlChecks {
			report.Add(c)
		}
	}

	report.Finalize(suiteStart)
	if !report.Passed() {
		return report, fmt.Errorf("determinism conformance failed (%d check(s) failed)", failedCount(report))
	}
	return report, nil
}

func generateDeterminismCassettes(workDir string, opts DeterminismOptions) ([]string, []byte, error) {
	synthBytes, err := gcpsynth.GenerateMultiScope(gcpsynth.MultiScopeOptions{
		Seed:          opts.Seed,
		Scopes:        opts.Projects,
		ResourceCount: opts.Resources,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("generate multi-scope GCP cassette: %w", err)
	}
	synthPath := filepath.Join(workDir, "synth-multiscope.json")
	if err := os.WriteFile(synthPath, synthBytes, 0o600); err != nil {
		return nil, nil, fmt.Errorf("write multi-scope cassette: %w", err)
	}
	paths := []string{synthPath}

	if opts.Contention {
		scopes := opts.Projects
		if scopes < 2 {
			scopes = 2
		}
		if scopes > 4 {
			scopes = 4
		}
		overlapBytes, err := gcpsynth.GenerateOverlappingScope(gcpsynth.OverlappingScopeOptions{
			Seed:          opts.Seed,
			Scopes:        scopes,
			ResourceCount: opts.Resources,
			Divergent:     true,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("generate overlapping-scope cassette: %w", err)
		}
		overlapPath := filepath.Join(workDir, "synth-contention.json")
		if err := os.WriteFile(overlapPath, overlapBytes, 0o600); err != nil {
			return nil, nil, fmt.Errorf("write overlapping-scope cassette: %w", err)
		}
		paths = append(paths, overlapPath)
	}
	return paths, synthBytes, nil
}

type cellSnapshot struct {
	workers int
	snap    stack.GraphSnapshot
}

func runGraphDeterminismMatrix(
	ctx context.Context,
	workDir string,
	opts DeterminismOptions,
	ingesterBin, reducerBin string,
	cassettes []string,
) ([]CheckResult, error) {
	var checks []CheckResult
	var snapshots []cellSnapshot

	for _, workers := range opts.Workers {
		cellStart := time.Now()
		name := fmt.Sprintf("graph-cell-workers-%d", workers)
		logf(opts.Progress, "running determinism cell workers=%d...", workers)

		snap, err := executeGraphCell(ctx, workDir, fmt.Sprintf("det-n%d", workers), opts, ingesterBin, reducerBin, cassettes, workers)
		if err != nil {
			checks = append(checks, CheckResult{
				Name:       name,
				Status:     StatusFailed,
				DurationMs: time.Since(cellStart).Milliseconds(),
				Error:      err.Error(),
			})
			return checks, err
		}
		if snap.NodeCount == 0 {
			err := fmt.Errorf("workers=%d produced empty graph (0 nodes)", workers)
			checks = append(checks, CheckResult{
				Name:       name,
				Status:     StatusFailed,
				DurationMs: time.Since(cellStart).Milliseconds(),
				Error:      err.Error(),
			})
			return checks, err
		}
		snapshots = append(snapshots, cellSnapshot{workers: workers, snap: snap})
		checks = append(checks, CheckResult{
			Name:       name,
			Status:     StatusPassed,
			DurationMs: time.Since(cellStart).Milliseconds(),
			Detail:     fmt.Sprintf("digest=%s nodes=%d edges=%d", snap.Digest, snap.NodeCount, snap.EdgeCount),
		})
	}

	if opts.NoDocker && len(snapshots) == 1 {
		checks = append(checks, CheckResult{
			Name:   "single-cell-smoke",
			Status: StatusPassed,
			Detail: fmt.Sprintf("single-cell smoke run completed for workers=%d (cross-worker determinism comparison is disabled under -no-docker)", snapshots[0].workers),
		})
		return checks, nil
	}
	checks = append(checks, compareDeterminismSnapshots(snapshots, opts.Teeth))
	return checks, nil
}

func compareDeterminismSnapshots(snapshots []cellSnapshot, teeth bool) CheckResult {
	start := time.Now()
	if len(snapshots) < 2 {
		name := "graph-digest-comparison"
		if teeth {
			name = "determinism-teeth-detection"
		}
		return CheckResult{
			Name:       name,
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("cross-worker comparison requires at least 2 snapshots, got %d", len(snapshots)),
		}
	}

	ref := snapshots[0]
	var mismatches []string
	var firstDiff string
	for _, cur := range snapshots[1:] {
		if cur.snap.Digest != ref.snap.Digest {
			mismatches = append(mismatches, fmt.Sprintf("workers=%d (%s) != workers=%d (%s)",
				cur.workers, cur.snap.Digest[:16], ref.workers, ref.snap.Digest[:16]))
			if firstDiff == "" {
				firstDiff = stack.UnifiedDiff(
					fmt.Sprintf("workers=%d", ref.workers), ref.snap.Canonical,
					fmt.Sprintf("workers=%d", cur.workers), cur.snap.Canonical,
					120,
				)
			}
		}
	}

	if teeth {
		if len(mismatches) == 0 {
			return CheckResult{
				Name:       "determinism-teeth-detection",
				Status:     StatusFailed,
				DurationMs: time.Since(start).Milliseconds(),
				Error:      fmt.Sprintf("all %d worker counts produced identical digest %s; non-idempotent write went undetected", len(snapshots), ref.snap.Digest),
			}
		}
		return CheckResult{
			Name:       "determinism-teeth-detection",
			Status:     StatusPassed,
			DurationMs: time.Since(start).Milliseconds(),
			Detail:     fmt.Sprintf("detected injected non-idempotence as expected: %s", strings.Join(mismatches, ", ")),
		}
	}

	if len(mismatches) > 0 {
		return CheckResult{
			Name:       "graph-digest-comparison",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("digest mismatch across worker counts (%s):\n%s", strings.Join(mismatches, ", "), firstDiff),
		}
	}
	return CheckResult{
		Name:       "graph-digest-comparison",
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("all %d worker counts converged to identical SHA-256 %s", len(snapshots), ref.snap.Digest),
	}
}

func runDeadLetterDeterminismMatrix(
	ctx context.Context,
	workDir string,
	opts DeterminismOptions,
	ingesterBin, reducerBin string,
	synthBytes []byte,
) []CheckResult {
	var checks []CheckResult
	srcFile, err := cassette.ParseAndValidate(synthBytes)
	if err != nil {
		return []CheckResult{{
			Name:   "dead-letter-mutation",
			Status: StatusFailed,
			Error:  fmt.Sprintf("parse base cassette: %v", err),
		}}
	}
	mutated, targets, err := ifa.MutateCassette(srcFile, ifa.MutateOptions{
		FactKind:    "gcp_cloud_resource",
		Kind:        ifa.MutationSchemaMajor,
		SchemaMajor: "99.0.0",
		Count:       1,
	})
	if err != nil {
		return []CheckResult{{
			Name:   "dead-letter-mutation",
			Status: StatusFailed,
			Error:  fmt.Sprintf("mutate cassette: %v", err),
		}}
	}
	mutatedBytes, err := json.MarshalIndent(mutated, "", "  ")
	if err != nil {
		return []CheckResult{{
			Name:   "dead-letter-mutation",
			Status: StatusFailed,
			Error:  fmt.Sprintf("marshal mutated cassette: %v", err),
		}}
	}
	mutatedPath := filepath.Join(workDir, "synth-mutated-dead-letter.json")
	if err := os.WriteFile(mutatedPath, mutatedBytes, 0o600); err != nil {
		return []CheckResult{{
			Name:   "dead-letter-mutation",
			Status: StatusFailed,
			Error:  fmt.Sprintf("write mutated cassette: %v", err),
		}}
	}
	logf(opts.Progress, "prepared mutated cassette for dead-letter determinism (%d fact mutated: %s)", len(targets), targets[0].StableFactKey)

	var results []deadLetterCellResult
	for _, workers := range opts.Workers {
		cellStart := time.Now()
		name := fmt.Sprintf("dead-letter-cell-workers-%d", workers)
		logf(opts.Progress, "running dead-letter determinism cell workers=%d...", workers)

		records, err := executeDeadLetterCell(ctx, workDir, fmt.Sprintf("dl-n%d", workers), opts, ingesterBin, reducerBin, mutatedPath, workers)
		if err != nil {
			checks = append(checks, CheckResult{
				Name:       name,
				Status:     StatusFailed,
				DurationMs: time.Since(cellStart).Milliseconds(),
				Error:      err.Error(),
			})
			return checks
		}
		if len(records) == 0 {
			checks = append(checks, CheckResult{
				Name:       name,
				Status:     StatusFailed,
				DurationMs: time.Since(cellStart).Milliseconds(),
				Error:      "mutated cassette produced zero durable dead-letter rows (vacuous check)",
			})
			return checks
		}
		results = append(results, deadLetterCellResult{workers: workers, records: records})
		checks = append(checks, CheckResult{
			Name:       name,
			Status:     StatusPassed,
			DurationMs: time.Since(cellStart).Milliseconds(),
			Detail:     fmt.Sprintf("%d durable dead-letter row(s)", len(records)),
		})
	}

	checks = append(checks, compareDeadLetterResults(results))
	return checks
}

type deadLetterCellResult struct {
	workers int
	records []ifa.DeadLetterRecord
}

func compareDeadLetterResults(results []deadLetterCellResult) CheckResult {
	cmpStart := time.Now()
	if len(results) < 2 {
		return CheckResult{
			Name:       "dead-letter-set-comparison",
			Status:     StatusFailed,
			DurationMs: time.Since(cmpStart).Milliseconds(),
			Error:      fmt.Sprintf("dead-letter comparison requires at least 2 worker counts, got %d", len(results)),
		}
	}
	ref := results[0]
	for _, cur := range results[1:] {
		if !ifa.DeadLetterSetsEqual(ref.records, cur.records) {
			return CheckResult{
				Name:       "dead-letter-set-comparison",
				Status:     StatusFailed,
				DurationMs: time.Since(cmpStart).Milliseconds(),
				Error:      fmt.Sprintf("dead-letter sets differ between workers=%d (%+v) and workers=%d (%+v)", ref.workers, ref.records, cur.workers, cur.records),
			}
		}
	}
	return CheckResult{
		Name:       "dead-letter-set-comparison",
		Status:     StatusPassed,
		DurationMs: time.Since(cmpStart).Milliseconds(),
		Detail:     fmt.Sprintf("identical dead-letter set (%d row(s)) across all %d worker counts", len(ref.records), len(results)),
	}
}

func executeGraphCell(
	ctx context.Context,
	workDir, label string,
	opts DeterminismOptions,
	ingesterBin, reducerBin string,
	cassettes []string,
	workers int,
) (stack.GraphSnapshot, error) {
	st, err := stack.Start(ctx, stack.Config{
		Label:         label,
		NoDocker:      opts.NoDocker,
		PostgresDSN:   opts.PostgresDSN,
		Neo4jURI:      opts.Neo4jURI,
		Neo4jUser:     opts.Neo4jUser,
		Neo4jPassword: opts.Neo4jPassword,
		Neo4jDatabase: opts.Neo4jDatabase,
		Keep:          opts.Keep,
	})
	if err != nil {
		return stack.GraphSnapshot{}, fmt.Errorf("start stack: %w", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.ApplySchema(ctx); err != nil {
		return stack.GraphSnapshot{}, fmt.Errorf("apply schema: %w", err)
	}
	db, err := st.OpenPostgres(ctx)
	if err != nil {
		return stack.GraphSnapshot{}, fmt.Errorf("open postgres: %w", err)
	}
	defer func() { _ = db.Close() }()

	for _, path := range cassettes {
		if err := driveCassetteFile(ctx, db, path, workers); err != nil {
			return stack.GraphSnapshot{}, fmt.Errorf("drive cassette %s: %w", filepath.Base(path), err)
		}
	}

	env := st.Env("ESHU_REDUCER_WORKERS=" + strconv.Itoa(workers))
	logDir := filepath.Join(workDir, "logs", label)
	projector, err := stack.StartProcess("projector", ingesterBin, []string{"--role=project"}, env, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return stack.GraphSnapshot{}, fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", reducerBin, nil, env, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return stack.GraphSnapshot{}, fmt.Errorf("start reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	if _, err := stack.WaitForCleanDrain(ctx, db, opts.DrainTimeout, projector, reducerProc); err != nil {
		return stack.GraphSnapshot{}, fmt.Errorf("drain failed: %w\n--- projector tail ---\n%s\n--- reducer tail ---\n%s",
			err, projector.TailLog(25), reducerProc.TailLog(25))
	}

	_ = projector.Stop()
	_ = reducerProc.Stop()

	snap, err := st.SnapshotGraph(ctx)
	if err != nil {
		return stack.GraphSnapshot{}, fmt.Errorf("snapshot graph: %w", err)
	}
	return snap, nil
}

func executeDeadLetterCell(
	ctx context.Context,
	workDir, label string,
	opts DeterminismOptions,
	ingesterBin, reducerBin, cassettePath string,
	workers int,
) ([]ifa.DeadLetterRecord, error) {
	st, err := stack.Start(ctx, stack.Config{
		Label:         label,
		NoDocker:      opts.NoDocker,
		PostgresDSN:   opts.PostgresDSN,
		Neo4jURI:      opts.Neo4jURI,
		Neo4jUser:     opts.Neo4jUser,
		Neo4jPassword: opts.Neo4jPassword,
		Neo4jDatabase: opts.Neo4jDatabase,
		Keep:          opts.Keep,
	})
	if err != nil {
		return nil, fmt.Errorf("start stack: %w", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.ApplySchema(ctx); err != nil {
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	db, err := st.OpenPostgres(ctx)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	defer func() { _ = db.Close() }()

	if err := driveCassetteFile(ctx, db, cassettePath, workers); err != nil {
		return nil, fmt.Errorf("drive mutated cassette: %w", err)
	}

	env := st.Env("ESHU_REDUCER_WORKERS=" + strconv.Itoa(workers))
	logDir := filepath.Join(workDir, "logs", label)
	projector, err := stack.StartProcess("projector", ingesterBin, []string{"--role=project"}, env, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return nil, fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", reducerBin, nil, env, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return nil, fmt.Errorf("start reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	if _, err := stack.WaitForTerminalDrain(ctx, db, opts.DrainTimeout, projector, reducerProc); err != nil {
		return nil, fmt.Errorf("terminal drain failed: %w\n--- projector tail ---\n%s\n--- reducer tail ---\n%s",
			err, projector.TailLog(25), reducerProc.TailLog(25))
	}

	_ = projector.Stop()
	_ = reducerProc.Stop()

	records, err := stack.ReadDeadLetters(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("read dead letters: %w", err)
	}
	return records, nil
}

func driveCassetteFile(ctx context.Context, db *sql.DB, cassettePath string, workers int) error {
	src, err := cassette.NewSource(cassettePath)
	if err != nil {
		return fmt.Errorf("load cassette %s: %w", cassettePath, err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	committer := pgingestion.NewIngestionStore(postgres.SQLDB{DB: db})
	committer.Logger = logger

	driver := concurrentreplay.Driver{
		Source:    concurrentreplay.NewSource(src),
		Committer: committer,
		Workers:   workers,
		Logger:    logger,
	}
	if _, err := driver.Run(ctx); err != nil {
		return fmt.Errorf("concurrent replay drive: %w", err)
	}
	return nil
}

func logf(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "[conformance] "+format+"\n", args...)
}
