// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // pgx stdlib driver for direct fact ingestion

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/tools/internal/e2e/corpus"
	"github.com/eshu-hq/eshu/go/tools/internal/e2e/evaluate"
	"github.com/eshu-hq/eshu/go/tools/internal/e2e/stack"
	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
	concurrentreplay "github.com/eshu-hq/eshu/go/tools/internal/replay/concurrent"
)

// RunOptions configures a full end-to-end pipeline execution.
type RunOptions struct {
	Binaries          Binaries
	Bundle            *corpus.Bundle
	Endpoints         stack.Endpoints
	Snapshot          gg.Snapshot
	WorkDir           string
	APIKey            string
	SkipSatellites    bool
	DrainTimeout      time.Duration
	MaintenancePasses int
	ReplayWorkers     int
	PopulatedDomains  string
	Progress          io.Writer
}

// Session holds the live query endpoints, final drain counts, and managed
// background processes for an active E2E run. Call Close to stop all services.
type Session struct {
	APIBaseURL  string
	MCPBaseURL  string
	APIKey      string
	HomeDir     string
	LogDir      string
	FinalDrains gg.DrainCounts
	Elapsed     time.Duration

	mu    sync.Mutex
	procs []*managedProcess
}

type managedProcess struct {
	name    string
	cmd     *exec.Cmd
	logFile *os.File
	done    chan struct{}
}

// Run executes all pipeline stages in order:
//  1. bootstrap-index over staged local Git repositories
//  2. direct concurrentreplay.Driver ingestion of verified fixturepack + GCP facts
//  3. background projector + reducer drain (with populated-then-drained guard)
//  4. deferred maintenance re-index + strict drain convergence passes
//  5. live eshu-api and eshu-mcp startup and readiness verification
func Run(ctx context.Context, opts RunOptions) (*Session, error) {
	if opts.Bundle == nil {
		return nil, errors.New("pipeline: corpus bundle is required")
	}
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = DefaultAPIKey
	}
	drainTimeout := opts.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = 5 * time.Minute
	}
	maintPasses := opts.MaintenancePasses
	if maintPasses <= 0 {
		maintPasses = 2
	}
	replayWorkers := opts.ReplayWorkers
	if replayWorkers <= 0 {
		replayWorkers = 4
	}
	populatedDomains := opts.PopulatedDomains
	if populatedDomains == "" {
		populatedDomains = "repo_dependency"
	}
	expectedPopulated := countCSVItems(populatedDomains)

	logDir := filepath.Join(opts.WorkDir, "logs")
	homeDir := filepath.Join(opts.WorkDir, "home")
	reposDir := filepath.Join(opts.WorkDir, "repos")
	for _, dir := range []string{logDir, homeDir, reposDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("pipeline: create work subdir %q: %w", dir, err)
		}
	}

	baseEnv := BuildRuntimeEnv(EnvOptions{
		Endpoints:       opts.Endpoints,
		WorkDir:         opts.WorkDir,
		StagedRepoDir:   opts.Bundle.StagedRepoDir,
		GitCollectorBin: opts.Binaries.GitCollector,
		APIKey:          apiKey,
	})

	session := &Session{
		APIKey:  apiKey,
		HomeDir: homeDir,
		LogDir:  logDir,
	}

	startTime := time.Now()

	// Stage 1: bootstrap-index (schema + Git discovery/parse/fact emission + initial projection).
	logProgress(opts.Progress, "stage 1/5: running bootstrap-index over %d curated Git repositories", len(opts.Bundle.Manifest.GitRepositories))
	if err := runForeground(ctx, opts.Binaries.Bootstrap, nil, MergeProcessEnv(baseEnv, nil), filepath.Join(logDir, "bootstrap-index.log")); err != nil {
		return session, fmt.Errorf("pipeline: bootstrap-index failed: %w", err)
	}

	// Stage 2: direct ingestion of digest-verified SDK fixturepack + synthetic GCP generations.
	logProgress(opts.Progress, "stage 2/5: ingesting %d verified SDK fixturepack + synthetic GCP scope generations", len(opts.Bundle.Generations))
	if err := ingestGenerations(ctx, opts.Endpoints.PostgresDSN, opts.Bundle, replayWorkers, filepath.Join(logDir, "replay-ingest.log")); err != nil {
		return session, fmt.Errorf("pipeline: direct fact ingestion failed: %w", err)
	}

	drainQuerier, closeDrainQuerier, err := evaluate.OpenDrainQuerier(ctx, opts.Endpoints.PostgresDSN, "", populatedDomains)
	if err != nil {
		return session, fmt.Errorf("pipeline: open drain querier: %w", err)
	}
	defer closeDrainQuerier()

	// Stage 3: first drain pass (projector + reducer).
	logProgress(opts.Progress, "stage 3/5: draining projector + reducer (pass 1)")
	if _, err := runDrainPass(ctx, opts, baseEnv, logDir, drainQuerier, expectedPopulated, drainTimeout, "pass-1"); err != nil {
		return session, fmt.Errorf("pipeline: initial drain pass failed: %w", err)
	}

	// Stage 4: deferred maintenance passes so cross-scope correlations converge.
	var finalDrains gg.DrainCounts
	for pass := 1; pass <= maintPasses; pass++ {
		logProgress(opts.Progress, "stage 4/5: deferred maintenance pass %d/%d", pass, maintPasses)
		maintLog := filepath.Join(logDir, fmt.Sprintf("bootstrap-index-maint-%d.log", pass))
		if err := runForeground(ctx, opts.Binaries.Bootstrap, nil, MergeProcessEnv(baseEnv, nil), maintLog); err != nil {
			return session, fmt.Errorf("pipeline: maintenance bootstrap pass %d failed: %w", pass, err)
		}
		counts, err := runDrainPass(ctx, opts, baseEnv, logDir, drainQuerier, expectedPopulated, drainTimeout, fmt.Sprintf("maint-%d", pass))
		if err != nil {
			return session, fmt.Errorf("pipeline: maintenance drain pass %d failed: %w", pass, err)
		}
		finalDrains = counts
	}
	session.FinalDrains = finalDrains
	session.Elapsed = time.Since(startTime)

	// Stage 5: live eshu-api + eshu-mcp serving endpoints.
	if !opts.SkipSatellites {
		logProgress(opts.Progress, "stage 5/5: starting live eshu-api and eshu-mcp services")
		if err := session.startQueryServices(ctx, opts, baseEnv); err != nil {
			session.Close()
			return session, err
		}
	}

	return session, nil
}

func (s *Session) startQueryServices(ctx context.Context, opts RunOptions, baseEnv map[string]string) error {
	apiReadDSN, err := provisionAPIReadRole(ctx, opts.Endpoints.PostgresDSN, opts.Binaries.APIRolesDocPath)
	if err != nil {
		return fmt.Errorf("pipeline: provision least-privilege eshu-api read role: %w", err)
	}

	apiPort, err := stack.ReserveFreePort()
	if err != nil {
		return fmt.Errorf("pipeline: reserve eshu-api port: %w", err)
	}
	apiAddr := fmt.Sprintf("127.0.0.1:%d", apiPort)
	apiURL := "http://" + apiAddr
	apiEnv := MergeProcessEnv(baseEnv, map[string]string{
		"ESHU_API_ADDR":     apiAddr,
		"ESHU_API_READ_DSN": apiReadDSN,
	})

	apiProc, err := startBackground("api", opts.Binaries.API, []string{"--addr=" + apiAddr}, apiEnv, filepath.Join(s.LogDir, "api.log"))
	if err != nil {
		return fmt.Errorf("pipeline: start eshu-api: %w", err)
	}
	s.trackProcess(apiProc)

	if err := waitHTTPOrExit(ctx, apiURL+"/readyz", apiProc, 45*time.Second); err != nil {
		return fmt.Errorf("pipeline: eshu-api /readyz failed: %w", err)
	}
	s.APIBaseURL = apiURL

	mcpPort, err := stack.ReserveFreePort()
	if err != nil {
		return fmt.Errorf("pipeline: reserve eshu-mcp port: %w", err)
	}
	mcpAddr := fmt.Sprintf("127.0.0.1:%d", mcpPort)
	mcpURL := "http://" + mcpAddr
	mcpEnv := MergeProcessEnv(baseEnv, map[string]string{
		"ESHU_MCP_TRANSPORT":     "http",
		"ESHU_MCP_QUERY_PROFILE": baseEnv["ESHU_QUERY_PROFILE"],
	})

	mcpProc, err := startBackground("mcp", opts.Binaries.MCP,
		[]string{"-addr=" + mcpAddr, "-core-base-url=" + apiURL},
		mcpEnv, filepath.Join(s.LogDir, "mcp.log"))
	if err != nil {
		return fmt.Errorf("pipeline: start eshu-mcp: %w", err)
	}
	s.trackProcess(mcpProc)

	if err := waitHTTPOrExit(ctx, mcpURL+"/health", mcpProc, 45*time.Second); err != nil {
		return fmt.Errorf("pipeline: eshu-mcp /health failed: %w", err)
	}
	s.MCPBaseURL = mcpURL
	return nil
}

func waitHTTPOrExit(ctx context.Context, url string, proc *managedProcess, timeout time.Duration) error {
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	exited := make(chan struct{})
	go func() {
		select {
		case <-proc.done:
			close(exited)
			cancel()
		case <-waitCtx.Done():
		}
	}()

	err := stack.WaitHTTP(waitCtx, url, timeout)
	if err != nil {
		select {
		case <-exited:
			return fmt.Errorf("%s process exited before %s became ready", proc.name, url)
		default:
			return fmt.Errorf("pipeline: wait HTTP readiness %s: %w", url, err)
		}
	}
	return nil
}

func runDrainPass(
	ctx context.Context,
	opts RunOptions,
	baseEnv map[string]string,
	logDir string,
	querier evaluate.DrainQuerier,
	expectedPopulated int,
	timeout time.Duration,
	label string,
) (gg.DrainCounts, error) {
	env := MergeProcessEnv(baseEnv, nil)
	projProc, err := startBackground("projector-"+label, opts.Binaries.Ingester, []string{"--role=project"}, env, filepath.Join(logDir, "projector-"+label+".log"))
	if err != nil {
		return gg.DrainCounts{}, fmt.Errorf("start projector: %w", err)
	}
	defer projProc.stop()

	redProc, err := startBackground("reducer-"+label, opts.Binaries.Reducer, nil, env, filepath.Join(logDir, "reducer-"+label+".log"))
	if err != nil {
		return gg.DrainCounts{}, fmt.Errorf("start reducer: %w", err)
	}
	defer redProc.stop()

	counts, ok, err := evaluate.PollUntilDrained(ctx, querier, opts.Snapshot.DrainAssertions, expectedPopulated, timeout, 2*time.Second, opts.Progress)
	if err != nil {
		return counts, fmt.Errorf("pipeline: poll drain %s: %w", label, err)
	}
	if !ok {
		detail := fmt.Sprintf("drain %s timed out: fact_residual=%d dead_letter=%d shared_intents=%d completion_events=%d populated_domains=%d/%d",
			label, counts.FactWorkItemsResidual, counts.FactWorkItemsDeadLetter,
			counts.SharedIntentsRequiredNonterminal, counts.CrossScopeCompletionEventsNonterminal,
			counts.PopulatedDomainsPresent, expectedPopulated)
		if rows, bErr := querier.ResidualBreakdown(ctx); bErr == nil && len(rows) > 0 {
			detail += " [" + evaluate.FormatResidualBreakdown(rows) + "]"
		}
		return counts, errors.New(detail)
	}
	return counts, nil
}

func ingestGenerations(ctx context.Context, dsn string, bundle *corpus.Bundle, workers int, logPath string) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open postgres for ingestion: %w", err)
	}
	defer func() { _ = db.Close() }()

	// #nosec G304 -- internal E2E log file under runner work directory.
	logFile, err := os.Create(logPath)
	if err != nil {
		return fmt.Errorf("create replay log %q: %w", logPath, err)
	}
	defer func() { _ = logFile.Close() }()

	logger := slog.New(slog.NewJSONHandler(logFile, nil))
	committer := pgingestion.NewIngestionStore(postgres.SQLDB{DB: db})
	committer.Logger = logger

	driver := concurrentreplay.Driver{
		Source:    concurrentreplay.NewSource(corpus.NewSliceSource(bundle.Generations)),
		Committer: committer,
		Workers:   workers,
		Logger:    logger,
	}
	report, err := driver.Run(ctx)
	if err != nil {
		return fmt.Errorf("concurrentreplay driver: %w", err)
	}
	if report.GenerationsCommitted != len(bundle.Generations) {
		return fmt.Errorf("committed %d/%d verified generations", report.GenerationsCommitted, len(bundle.Generations))
	}
	return nil
}

func runForeground(ctx context.Context, bin string, args []string, env []string, logPath string) error {
	// #nosec G304 -- internal E2E log file under runner work directory.
	logFile, err := os.Create(logPath)
	if err != nil {
		return fmt.Errorf("create log %q: %w", logPath, err)
	}
	defer func() { _ = logFile.Close() }()

	// #nosec G204 -- program-built binary path and arguments.
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run %s: %w", filepath.Base(bin), err)
	}
	return nil
}

func startBackground(name, bin string, args []string, env []string, logPath string) (*managedProcess, error) {
	// #nosec G304 -- internal E2E log file under runner work directory.
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, fmt.Errorf("create log %q: %w", logPath, err)
	}
	// #nosec G204 -- program-built binary path and arguments.
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	proc := &managedProcess{
		name:    name,
		cmd:     cmd,
		logFile: logFile,
		done:    make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(proc.done)
	}()
	return proc, nil
}

func (p *managedProcess) stop() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
	if p.logFile != nil {
		_ = p.logFile.Close()
	}
}

func (s *Session) trackProcess(proc *managedProcess) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.procs = append(s.procs, proc)
}

// Close terminates every background process started by Run.
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	procs := append([]*managedProcess(nil), s.procs...)
	s.procs = nil
	s.mu.Unlock()

	for i := len(procs) - 1; i >= 0; i-- {
		procs[i].stop()
	}
}

// DumpLogs writes the last maxLines lines of every service log file in LogDir
// to w so operators can diagnose failures before containers are removed.
func (s *Session) DumpLogs(w io.Writer, maxLines int) {
	if s == nil || s.LogDir == "" || w == nil {
		return
	}
	if maxLines <= 0 {
		maxLines = 40
	}
	entries, err := os.ReadDir(s.LogDir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".log") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(s.LogDir, name)
		// #nosec G304 -- log files enumerated directly from runner LogDir.
		raw, err := os.ReadFile(path)
		if err != nil || len(bytesTrimSpace(raw)) == 0 {
			continue
		}
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
		}
		_, _ = fmt.Fprintf(w, "\n--- log tail: %s (last %d lines) ---\n%s\n", name, len(lines), strings.Join(lines, "\n"))
	}
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func countCSVItems(csv string) int {
	count := 0
	for _, part := range strings.Split(csv, ",") {
		if strings.TrimSpace(part) != "" {
			count++
		}
	}
	return count
}
