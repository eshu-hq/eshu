// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/saturation"
	gcpsynth "github.com/eshu-hq/eshu/go/tools/internal/synth/gcp"
)

// Fault cell names in canonical execution order.
const (
	CellBaseline                    = "baseline"
	CellWorkerKillMidClaim          = "worker-kill-mid-claim"
	CellForcedLeaseExpiry           = "forced-lease-expiry"
	CellTransientGraphWriteFailure  = "transient-graph-write-failure"
	CellBackendRestartMidDrain      = "backend-restart-mid-drain"
	CellCompletedUnitRedelivery     = "completed-unit-redelivery"
	CellDeltaRetraction             = "delta-retraction"
	CellPermitPoolSaturation        = "permit-pool-saturation"
	cloudResourceMergeOperationHint = "MERGE (r:CloudResource"
	gcpMaterializationDomain        = "gcp_resource_materialization"
)

var nonBaselineFaultCells = []string{
	CellWorkerKillMidClaim,
	CellForcedLeaseExpiry,
	CellTransientGraphWriteFailure,
	CellBackendRestartMidDrain,
	CellCompletedUnitRedelivery,
	CellDeltaRetraction,
	CellPermitPoolSaturation,
}

// Shard selects a 1-based slice of the fault-injection cell matrix.
type Shard struct {
	Index int
	Total int
}

// IsSet reports whether a shard filter is active.
func (s Shard) IsSet() bool {
	return s.Total > 0
}

// ParseShard parses a strict "k/n" shard specification where 1 <= k <= n.
func ParseShard(raw string) (Shard, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Shard{}, nil
	}
	parts := strings.Split(raw, "/")
	if len(parts) != 2 {
		return Shard{}, fmt.Errorf("invalid shard %q: expected k/n (for example 1/4)", raw)
	}
	k, errK := strconv.Atoi(strings.TrimSpace(parts[0]))
	n, errN := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errK != nil || errN != nil {
		return Shard{}, fmt.Errorf("invalid shard %q: k and n must be integers", raw)
	}
	if n < 1 || k < 1 || k > n {
		return Shard{}, fmt.Errorf("invalid shard %q: require 1 <= k <= n and n >= 1", raw)
	}
	return Shard{Index: k, Total: n}, nil
}

// SelectFaultCells returns the ordered fault cell list for shard. When shard
// is unset, all eight cells are returned. When shard is set, baseline always
// runs first to establish the reference canonical graph digest, followed by
// the non-baseline cells assigned to shard via round-robin partitioning.
func SelectFaultCells(shard Shard) []string {
	if !shard.IsSet() {
		out := make([]string, 0, 1+len(nonBaselineFaultCells))
		out = append(out, CellBaseline)
		out = append(out, nonBaselineFaultCells...)
		return out
	}
	out := []string{CellBaseline}
	for i, cell := range nonBaselineFaultCells {
		if i%shard.Total == shard.Index-1 {
			out = append(out, cell)
		}
	}
	return out
}

// FaultInjectionOptions configures RunFaultInjection.
type FaultInjectionOptions struct {
	RepoRoot      string
	Shard         Shard
	Seed          uint64
	Projects      int
	Resources     int
	DrainTimeout  time.Duration
	Keep          bool
	NoDocker      bool
	PostgresDSN   string
	Neo4jURI      string
	Neo4jUser     string
	Neo4jPassword string
	Neo4jDatabase string
	Progress      io.Writer
}

func (o *FaultInjectionOptions) applyDefaults() {
	if o.Seed == 0 {
		o.Seed = 4580
	}
	if o.Projects <= 0 {
		o.Projects = 4
	}
	if o.Resources <= 0 {
		o.Resources = 24
	}
	if o.DrainTimeout <= 0 {
		o.DrainTimeout = 3 * time.Minute
	}
	if o.Progress == nil {
		o.Progress = io.Discard
	}
}

type faultRunEnv struct {
	opts             FaultInjectionOptions
	workDir          string
	cassettePath     string
	bins             stack.Binaries
	baselineSnap     stack.GraphSnapshot
	baselineRetried  int64
	baselineCaptured bool
}

// RunFaultInjection executes the selected fault-injection cells and asserts
// fail-closed non-vacuity and convergence to the baseline canonical graph.
func RunFaultInjection(ctx context.Context, opts FaultInjectionOptions) (SuiteReport, error) {
	suiteStart := time.Now()
	opts.applyDefaults()
	report := SuiteReport{Suite: "fault-injection"}

	cells := SelectFaultCells(opts.Shard)
	needsLive, needsFaultBinary := classifySelectedCells(cells)
	if opts.NoDocker && needsLive {
		return report, errors.New("-no-docker is not supported for live fault-injection cells (each cell requires a fresh isolated database and container lifecycle to prevent cross-cell state contamination)")
	}

	env := &faultRunEnv{opts: opts}
	if needsLive {
		repoRoot := opts.RepoRoot
		if repoRoot == "" {
			var err error
			repoRoot, err = stack.FindRepoRoot("")
			if err != nil {
				return report, fmt.Errorf("locate repository root: %w", err)
			}
		}
		workDir, err := os.MkdirTemp("", "eshu-conformance-fault-*")
		if err != nil {
			return report, fmt.Errorf("create scratch dir: %w", err)
		}
		if !opts.Keep {
			defer func() { _ = os.RemoveAll(workDir) }()
		}
		env.workDir = workDir

		synthBytes, err := gcpsynth.GenerateMultiScope(gcpsynth.MultiScopeOptions{
			Seed:          opts.Seed,
			Scopes:        opts.Projects,
			ResourceCount: opts.Resources,
		})
		if err != nil {
			return report, fmt.Errorf("generate synthetic GCP cassette: %w", err)
		}
		env.cassettePath = filepath.Join(workDir, "synth-fault.json")
		if err := os.WriteFile(env.cassettePath, synthBytes, 0o600); err != nil {
			return report, fmt.Errorf("write synthetic cassette: %w", err)
		}

		logf(opts.Progress, "building ingester and reducer binaries (fault-tagged=%v)...", needsFaultBinary)
		bins, err := stack.BuildBinaries(ctx, repoRoot, filepath.Join(workDir, "bin"), stack.BuildOptions{
			NeedStandardReducer: true,
			NeedFaultReducer:    needsFaultBinary,
		})
		if err != nil {
			return report, fmt.Errorf("build host binaries: %w", err)
		}
		env.bins = bins
	}

	for _, cell := range cells {
		logf(opts.Progress, "running fault cell %s...", cell)
		res := env.runCell(ctx, cell)
		report.Add(res)
		if cell == CellBaseline && res.Status != StatusPassed {
			break
		}
	}

	report.Finalize(suiteStart)
	if !report.Passed() {
		return report, fmt.Errorf("fault-injection conformance failed (%d check(s) failed)", failedCount(report))
	}
	return report, nil
}

func classifySelectedCells(cells []string) (needsLive, needsFaultBinary bool) {
	for _, c := range cells {
		if c != CellPermitPoolSaturation {
			needsLive = true
		}
		switch c {
		case CellForcedLeaseExpiry, CellTransientGraphWriteFailure, CellBackendRestartMidDrain:
			needsFaultBinary = true
		}
	}
	return needsLive, needsFaultBinary
}

func (e *faultRunEnv) runCell(ctx context.Context, cell string) CheckResult {
	start := time.Now()
	var detail string
	var err error
	switch cell {
	case CellBaseline:
		detail, err = e.runBaseline(ctx)
	case CellWorkerKillMidClaim:
		detail, err = e.runWorkerKillMidClaim(ctx)
	case CellForcedLeaseExpiry:
		detail, err = e.runForcedLeaseExpiry(ctx)
	case CellTransientGraphWriteFailure:
		detail, err = e.runTransientGraphWriteFailure(ctx)
	case CellBackendRestartMidDrain:
		detail, err = e.runBackendRestartMidDrain(ctx)
	case CellCompletedUnitRedelivery:
		detail, err = e.runCompletedUnitRedelivery(ctx)
	case CellDeltaRetraction:
		detail, err = e.runDeltaRetraction(ctx)
	case CellPermitPoolSaturation:
		detail, err = runPermitPoolSaturation(ctx)
	default:
		err = fmt.Errorf("unknown fault cell %q", cell)
	}

	if err != nil {
		return CheckResult{
			Name:       cell,
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Detail:     detail,
			Error:      err.Error(),
		}
	}
	return CheckResult{
		Name:       cell,
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     detail,
	}
}

func (e *faultRunEnv) startStackAndDrive(ctx context.Context, label, cassettePath string) (*stack.Stack, *sql.DB, error) {
	st, err := stack.Start(ctx, stack.Config{
		Label:         label,
		NoDocker:      e.opts.NoDocker,
		PostgresDSN:   e.opts.PostgresDSN,
		Neo4jURI:      e.opts.Neo4jURI,
		Neo4jUser:     e.opts.Neo4jUser,
		Neo4jPassword: e.opts.Neo4jPassword,
		Neo4jDatabase: e.opts.Neo4jDatabase,
		Keep:          e.opts.Keep,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("start stack: %w", err)
	}
	if err := st.ApplySchema(ctx); err != nil {
		_ = st.Close()
		return nil, nil, fmt.Errorf("apply schema: %w", err)
	}
	db, err := st.OpenPostgres(ctx)
	if err != nil {
		_ = st.Close()
		return nil, nil, fmt.Errorf("open postgres: %w", err)
	}
	if err := driveCassetteFile(ctx, db, cassettePath, 4); err != nil {
		_ = db.Close()
		_ = st.Close()
		return nil, nil, fmt.Errorf("drive cassette: %w", err)
	}
	return st, db, nil
}

func (e *faultRunEnv) assertMatchesBaseline(cell string, snap stack.GraphSnapshot) error {
	if !e.baselineCaptured {
		return errors.New("baseline snapshot was not captured")
	}
	if snap.Digest != e.baselineSnap.Digest {
		diff := stack.UnifiedDiff(CellBaseline, e.baselineSnap.Canonical, cell, snap.Canonical, 120)
		return fmt.Errorf("canonical graph digest mismatch (got %s, baseline %s):\n%s",
			snap.Digest, e.baselineSnap.Digest, diff)
	}
	return nil
}

func (e *faultRunEnv) runBaseline(ctx context.Context) (string, error) {
	st, db, err := e.startStackAndDrive(ctx, "fi-base", e.cassettePath)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(); _ = st.Close() }()

	env := st.Env("ESHU_REDUCER_WORKERS=4")
	logDir := filepath.Join(e.workDir, "logs", CellBaseline)
	projector, err := stack.StartProcess("projector", e.bins.Ingester, []string{"--role=project"}, env, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return "", fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", e.bins.Reducer, nil, env, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return "", fmt.Errorf("start reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc); err != nil {
		return "", fmt.Errorf("baseline drain failed: %w\n--- reducer tail ---\n%s", err, reducerProc.TailLog(25))
	}
	retried, err := stack.CountRetriedReducerRows(ctx, db, gcpMaterializationDomain)
	if err != nil {
		return "", fmt.Errorf("count baseline retried rows: %w", err)
	}
	_ = projector.Stop()
	_ = reducerProc.Stop()

	snap, err := st.SnapshotGraph(ctx)
	if err != nil {
		return "", fmt.Errorf("snapshot baseline graph: %w", err)
	}
	if snap.NodeCount == 0 {
		return "", errors.New("baseline graph is empty (0 nodes)")
	}
	e.baselineSnap = snap
	e.baselineRetried = retried
	e.baselineCaptured = true
	return fmt.Sprintf("digest=%s nodes=%d edges=%d retried=%d", snap.Digest, snap.NodeCount, snap.EdgeCount, retried), nil
}

func (e *faultRunEnv) runWorkerKillMidClaim(ctx context.Context) (string, error) {
	st, db, err := e.startStackAndDrive(ctx, "fi-kill", e.cassettePath)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(); _ = st.Close() }()

	env := st.Env("ESHU_REDUCER_WORKERS=4")
	logDir := filepath.Join(e.workDir, "logs", CellWorkerKillMidClaim)
	projector, err := stack.StartProcess("projector", e.bins.Ingester, []string{"--role=project"}, env, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return "", fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerBefore, err := stack.StartProcess("reducer-before", e.bins.Reducer, nil, env, filepath.Join(logDir, "reducer-before.log"))
	if err != nil {
		return "", fmt.Errorf("start reducer before kill: %w", err)
	}
	defer func() { _ = reducerBefore.Kill() }()

	claimed, err := stack.WaitForClaimedReducerRow(ctx, db, 60*time.Second)
	if err != nil {
		return "", fmt.Errorf("non-vacuity check failed (never observed claimed reducer row before kill): %w", err)
	}
	if err := reducerBefore.Kill(); err != nil {
		return "", fmt.Errorf("SIGKILL reducer: %w", err)
	}

	reducerAfter, err := stack.StartProcess("reducer-after", e.bins.Reducer, nil, env, filepath.Join(logDir, "reducer-after.log"))
	if err != nil {
		return "", fmt.Errorf("start reducer after kill: %w", err)
	}
	defer func() { _ = reducerAfter.Stop() }()

	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerAfter); err != nil {
		return "", fmt.Errorf("drain after SIGKILL failed: %w\n--- reducer-after tail ---\n%s", err, reducerAfter.TailLog(25))
	}
	retried, err := stack.CountRetriedReducerRows(ctx, db, gcpMaterializationDomain)
	if err != nil {
		return "", fmt.Errorf("count retried rows after SIGKILL: %w", err)
	}
	if retried <= e.baselineRetried {
		return "", fmt.Errorf("non-vacuity check failed: observed %d claimed row(s) before SIGKILL, but retried reducer rows did not increase over baseline (%d <= %d)",
			claimed, retried, e.baselineRetried)
	}
	_ = projector.Stop()
	_ = reducerAfter.Stop()

	snap, err := st.SnapshotGraph(ctx)
	if err != nil {
		return "", fmt.Errorf("snapshot graph after worker kill: %w", err)
	}
	if err := e.assertMatchesBaseline(CellWorkerKillMidClaim, snap); err != nil {
		return "", err
	}
	return fmt.Sprintf("observed %d claimed row(s) before SIGKILL; recovered to digest=%s", claimed, snap.Digest), nil
}

func (e *faultRunEnv) runCompletedUnitRedelivery(ctx context.Context) (string, error) {
	st, db, err := e.startStackAndDrive(ctx, "fi-redeliver", e.cassettePath)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(); _ = st.Close() }()

	env := st.Env("ESHU_REDUCER_WORKERS=4")
	logDir := filepath.Join(e.workDir, "logs", CellCompletedUnitRedelivery)
	projector, err := stack.StartProcess("projector", e.bins.Ingester, []string{"--role=project"}, env, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return "", fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", e.bins.Reducer, nil, env, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return "", fmt.Errorf("start reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc); err != nil {
		return "", fmt.Errorf("initial drain failed: %w", err)
	}
	resetCount, err := stack.RedeliverSucceededReducerRows(ctx, db)
	if err != nil {
		return "", fmt.Errorf("redeliver completed reducer rows: %w", err)
	}
	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc); err != nil {
		return "", fmt.Errorf("drain after redelivery failed: %w", err)
	}
	_ = projector.Stop()
	_ = reducerProc.Stop()

	snap, err := st.SnapshotGraph(ctx)
	if err != nil {
		return "", fmt.Errorf("snapshot graph after redelivery: %w", err)
	}
	if err := e.assertMatchesBaseline(CellCompletedUnitRedelivery, snap); err != nil {
		return "", err
	}
	return fmt.Sprintf("redelivered %d completed reducer row(s); idempotent digest=%s", resetCount, snap.Digest), nil
}

func runPermitPoolSaturation(ctx context.Context) (string, error) {
	gatedCfg := saturation.Config{
		WorkItems:         24,
		BackendCapacity:   4,
		PermitPool:        4,
		TransientTimeouts: 4,
	}
	gated, err := saturation.Run(ctx, gatedCfg)
	if err != nil {
		return "", fmt.Errorf("gated saturation run: %w", err)
	}
	if gated.BackpressureEngaged <= 0 {
		return "", fmt.Errorf("expected BackpressureEngaged > 0, got %d", gated.BackpressureEngaged)
	}
	if gated.PeakInFlight > gatedCfg.PermitPool {
		return "", fmt.Errorf("PeakInFlight=%d exceeded PermitPool=%d", gated.PeakInFlight, gatedCfg.PermitPool)
	}
	if gated.Retries <= 0 {
		return "", fmt.Errorf("expected Retries > 0 for transient timeouts, got %d", gated.Retries)
	}
	if len(gated.DeadLetters) != 0 {
		return "", fmt.Errorf("expected 0 dead letters under bounded permit pool, got %d", len(gated.DeadLetters))
	}
	if gated.Residual != 0 || gated.Succeeded != gatedCfg.WorkItems {
		return "", fmt.Errorf("expected Residual=0 Succeeded=%d, got Residual=%d Succeeded=%d",
			gatedCfg.WorkItems, gated.Residual, gated.Succeeded)
	}

	ungatedCfg := saturation.Config{
		WorkItems:         24,
		BackendCapacity:   4,
		PermitPool:        0,
		TransientTimeouts: 0,
	}
	ungated, err := saturation.Run(ctx, ungatedCfg)
	if err != nil {
		return "", fmt.Errorf("ungated negative-control saturation run: %w", err)
	}
	if len(ungated.DeadLetters) == 0 {
		return "", errors.New("negative control failed: ungated oversubscription produced 0 dead letters")
	}
	return fmt.Sprintf("gated(peak=%d/%d waits=%d retries=%d dead_letters=0) ungated_control(peak=%d dead_letters=%d)",
		gated.PeakInFlight, gatedCfg.PermitPool, gated.BackpressureEngaged, gated.Retries, ungated.PeakInFlight, len(ungated.DeadLetters)), nil
}
