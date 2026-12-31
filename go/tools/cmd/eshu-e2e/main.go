// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/e2e/corpus"
	"github.com/eshu-hq/eshu/go/tools/internal/e2e/evaluate"
	"github.com/eshu-hq/eshu/go/tools/internal/e2e/pipeline"
	"github.com/eshu-hq/eshu/go/tools/internal/e2e/stack"
	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

type cliOptions struct {
	repoRoot         string
	manifestPath     string
	snapshotPath     string
	updateManifest   bool
	verifyCorpusOnly bool

	noDocker                bool
	allowExternalDBMutation bool
	keep                    bool
	postgresImage           string
	neo4jImage              string
	postgresDSN             string
	neo4jURI                string
	neo4jUser               string
	neo4jPassword           string
	neo4jDatabase           string

	skipSatellites  bool
	localSatellites bool
	satellitesRoot  string

	bootstrapBin    string
	ingesterBin     string
	reducerBin      string
	gitCollectorBin string
	apiBin          string
	mcpBin          string
	cliBin          string

	drainTimeout     time.Duration
	budgetSeconds    int
	budgetMultiplier float64
	jsonOutput       bool
}

func parseFlags(args []string, stderr io.Writer) (cliOptions, error) {
	fs := flag.NewFlagSet("eshu-e2e", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var o cliOptions
	fs.StringVar(&o.repoRoot, "repo-root", "", "Path to the Eshu repository root (auto-detected if omitted)")
	fs.StringVar(&o.manifestPath, "manifest", "testdata/e2e/fixture-manifest.json", "Path to the pinned corpus digest manifest")
	fs.StringVar(&o.snapshotPath, "snapshot", "testdata/e2e/expected-snapshot.json", "Path to the expected end-to-end assertion snapshot")
	fs.BoolVar(&o.updateManifest, "update-manifest", false, "Update the fixture manifest digests for controlled maintenance (never use during normal verification)")
	fs.BoolVar(&o.verifyCorpusOnly, "verify-corpus-only", false, "Verify (or update) the corpus manifest and exit without starting backing services")

	fs.BoolVar(&o.noDocker, "no-docker", false, "Connect to externally managed disposable Postgres and Neo4j services instead of starting Docker containers (requires -allow-external-db-mutation)")
	fs.BoolVar(&o.allowExternalDBMutation, "allow-external-db-mutation", false, "Acknowledge that -no-docker mutates the target Postgres schema and roles (creates eshu_api_read and revokes CREATE on schema public); only use against a disposable test database")
	fs.BoolVar(&o.keep, "keep", false, "Keep Docker containers and working directory on exit for debugging")
	fs.StringVar(&o.postgresImage, "postgres-image", envOrDefault("POSTGRES_IMAGE", stack.DefaultPostgresImage), "Postgres Docker image for isolated runs")
	fs.StringVar(&o.neo4jImage, "neo4j-image", envOrDefault("NEO4J_IMAGE", stack.DefaultNeo4jImage), "Neo4j Docker image for isolated runs")
	fs.StringVar(&o.postgresDSN, "postgres-dsn", "", "External Postgres DSN (required with -no-docker)")
	fs.StringVar(&o.neo4jURI, "neo4j-uri", "", "External Neo4j Bolt URI (required with -no-docker)")
	fs.StringVar(&o.neo4jUser, "neo4j-user", stack.DefaultNeo4jUser, "Neo4j username")
	fs.StringVar(&o.neo4jPassword, "neo4j-password", stack.DefaultNeo4jPassword, "Neo4j password")
	fs.StringVar(&o.neo4jDatabase, "neo4j-database", stack.DefaultNeo4jDatabase, "Neo4j database name")

	fs.BoolVar(&o.skipSatellites, "skip-satellites", false, "Skip starting eshu-api, eshu-mcp, and running eshu-cli verification")
	fs.BoolVar(&o.localSatellites, "local-satellites", false, "Build satellite binaries from sibling checkouts under -satellites-root instead of cloning pinned refs")
	fs.StringVar(&o.satellitesRoot, "satellites-root", "", "Parent directory containing sibling eshu-{api,mcp,cli,collector-git} checkouts when -local-satellites is set")

	fs.StringVar(&o.bootstrapBin, "bootstrap-bin", "", "Pre-built bootstrap-index binary path override")
	fs.StringVar(&o.ingesterBin, "ingester-bin", "", "Pre-built ingester binary path override")
	fs.StringVar(&o.reducerBin, "reducer-bin", "", "Pre-built reducer binary path override")
	fs.StringVar(&o.gitCollectorBin, "git-collector-bin", "", "Pre-built eshu-collector-git-satellite binary path override")
	fs.StringVar(&o.apiBin, "api-bin", "", "Pre-built eshu-api binary path override")
	fs.StringVar(&o.mcpBin, "mcp-bin", "", "Pre-built eshu-mcp binary path override")
	fs.StringVar(&o.cliBin, "cli-bin", "", "Pre-built eshu-cli binary path override")

	fs.DurationVar(&o.drainTimeout, "drain-timeout", 5*time.Minute, "Maximum time to wait for each queue drain pass")
	fs.IntVar(&o.budgetSeconds, "budget-seconds", 600, "Baseline pipeline wall-time budget in seconds")
	fs.Float64Var(&o.budgetMultiplier, "budget-multiplier", 2.0, "Multiplier applied to -budget-seconds for timing ceiling")
	fs.BoolVar(&o.jsonOutput, "json", false, "Emit structured JSON assertion report to stdout")

	if err := fs.Parse(args); err != nil {
		return cliOptions{}, err
	}
	if o.updateManifest && !o.verifyCorpusOnly {
		return cliOptions{}, errors.New("-update-manifest is only permitted with -verify-corpus-only so a live gating run cannot self-update its pinned corpus digests")
	}
	if o.noDocker && !o.verifyCorpusOnly && !o.allowExternalDBMutation {
		return cliOptions{}, errors.New("-no-docker mutates Postgres schema and roles (creates eshu_api_read and revokes public CREATE); target a disposable database and pass -allow-external-db-mutation to confirm")
	}
	return o, nil
}

func main() {
	os.Exit(mainExit())
}

func mainExit() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(os.Stderr, "eshu-e2e: %v\n", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	opts, err := parseFlags(args, stderr)
	if err != nil {
		return err
	}

	repoRoot, err := resolveRepoRoot(opts.repoRoot)
	if err != nil {
		return err
	}
	manifestPath := resolvePath(repoRoot, opts.manifestPath)
	snapshotPath := resolvePath(repoRoot, opts.snapshotPath)

	progress := stderr
	if opts.verifyCorpusOnly {
		bundle, err := corpus.VerifyAndBuild(corpus.BuildOptions{
			RepoRoot:       repoRoot,
			ManifestPath:   manifestPath,
			UpdateManifest: opts.updateManifest,
		})
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "eshu-e2e: corpus verified (%d git repos, %d fixturepack groups, %d synthetic GCP facts)\n",
			len(bundle.Manifest.GitRepositories),
			len(bundle.Manifest.FixturePackGroups),
			bundle.Manifest.SyntheticGCP.FactCount)
		return nil
	}

	// Fail closed immediately if the expected snapshot is missing or invalid.
	snap, err := gg.LoadSnapshot(snapshotPath)
	if err != nil {
		return fmt.Errorf("load snapshot: %w", err)
	}

	workDir, err := os.MkdirTemp("", "eshu-e2e-*")
	if err != nil {
		return fmt.Errorf("create work directory: %w", err)
	}
	if !opts.keep {
		defer func() { _ = os.RemoveAll(workDir) }()
	} else {
		_, _ = fmt.Fprintf(progress, "e2e: keeping working directory %s\n", workDir)
	}

	stageDir := filepath.Join(workDir, "corpus")
	_, _ = fmt.Fprintf(progress, "e2e: verifying fixture manifest %s and staging curated corpus\n", manifestPath)
	bundle, err := corpus.VerifyAndBuild(corpus.BuildOptions{
		RepoRoot:       repoRoot,
		ManifestPath:   manifestPath,
		StageDir:       stageDir,
		UpdateManifest: opts.updateManifest,
	})
	if err != nil {
		return err
	}

	bins, err := pipeline.ResolveBinaries(ctx, pipeline.BinaryOptions{
		RepoRoot:        repoRoot,
		WorkDir:         workDir,
		SkipSatellites:  opts.skipSatellites,
		LocalSatellites: opts.localSatellites,
		SatellitesRoot:  opts.satellitesRoot,
		NoDocker:        opts.noDocker,
		Progress:        progress,
		BootstrapBin:    opts.bootstrapBin,
		IngesterBin:     opts.ingesterBin,
		ReducerBin:      opts.reducerBin,
		GitCollectorBin: opts.gitCollectorBin,
		APIBin:          opts.apiBin,
		MCPBin:          opts.mcpBin,
		CLIBin:          opts.cliBin,
	})
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(progress, "e2e: starting backing services (docker=%t)\n", !opts.noDocker)
	st, err := stack.Start(ctx, stack.Config{
		NoDocker:      opts.noDocker,
		Keep:          opts.keep,
		PostgresImage: opts.postgresImage,
		Neo4jImage:    opts.neo4jImage,
		PostgresDSN:   opts.postgresDSN,
		Neo4jURI:      opts.neo4jURI,
		Neo4jUser:     opts.neo4jUser,
		Neo4jPassword: opts.neo4jPassword,
		Neo4jDatabase: opts.neo4jDatabase,
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := st.Close(context.Background()); closeErr != nil {
			_, _ = fmt.Fprintf(stderr, "e2e: cleanup warning: %v\n", closeErr)
		}
	}()

	sess, err := pipeline.Run(ctx, pipeline.RunOptions{
		Binaries:         bins,
		Bundle:           bundle,
		Endpoints:        st.Endpoints,
		Snapshot:         snap,
		WorkDir:          workDir,
		SkipSatellites:   opts.skipSatellites,
		DrainTimeout:     opts.drainTimeout,
		PopulatedDomains: "repo_dependency",
		Progress:         progress,
	})
	if sess != nil {
		defer sess.Close()
	}
	if err != nil {
		if sess != nil {
			sess.DumpLogs(stderr, 40)
		}
		return err
	}

	var report gg.Report
	if err := evaluatePillars(ctx, opts, st.Endpoints, bins, sess, snap, &report); err != nil {
		sess.DumpLogs(stderr, 40)
		return err
	}

	if err := evaluate.WriteReport(stdout, snap.CorpusID, sess.Elapsed, &report, opts.jsonOutput); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	if report.Failed() {
		sess.DumpLogs(stderr, 40)
		return errors.New("end-to-end assertions failed")
	}
	return nil
}

func evaluatePillars(
	ctx context.Context,
	opts cliOptions,
	endpoints stack.Endpoints,
	bins pipeline.Binaries,
	sess *pipeline.Session,
	snap gg.Snapshot,
	report *gg.Report,
) error {
	// Pillar 1: Drains.
	drainQuerier, closeDrainQuerier, err := evaluate.OpenDrainQuerier(ctx, endpoints.PostgresDSN, "", "repo_dependency")
	if err != nil {
		return fmt.Errorf("open drain querier: %w", err)
	}
	evaluate.CheckDrains(ctx, drainQuerier, sess.FinalDrains, snap, 1, report)
	closeDrainQuerier()

	// Pillar 2: Graph truth over live Neo4j Bolt.
	graphCounter, closeGraph, err := evaluate.OpenGraphCounter(ctx, endpoints.Neo4jURI, endpoints.Neo4jUser, endpoints.Neo4jPassword, endpoints.Neo4jDatabase)
	if err != nil {
		return fmt.Errorf("open graph counter: %w", err)
	}
	defer closeGraph()
	if err := evaluate.CheckGraph(ctx, graphCounter, snap, report); err != nil {
		return fmt.Errorf("evaluate graph: %w", err)
	}

	// Pillar 3: HTTP API + MCP + CLI query truth and read parity.
	if !opts.skipSatellites {
		httpClient := evaluate.NewHTTPClient(sess.APIBaseURL, sess.APIKey)
		httpBodies, err := evaluate.CheckHTTP(ctx, httpClient, snap, report)
		if err != nil {
			return fmt.Errorf("evaluate HTTP queries: %w", err)
		}

		mcpClient := evaluate.NewMCPClient(sess.MCPBaseURL, sess.APIKey)
		if err := evaluate.CheckMCP(ctx, mcpClient, snap, report); err != nil {
			return fmt.Errorf("evaluate MCP queries: %w", err)
		}

		cliRunner := &evaluate.ExecCLIRunner{
			Binary:     bins.CLI,
			ServiceURL: sess.APIBaseURL,
			APIKey:     sess.APIKey,
			HomeDir:    sess.HomeDir,
		}
		if err := evaluate.CheckCLI(ctx, cliRunner, snap, httpBodies, report); err != nil {
			return fmt.Errorf("evaluate CLI parity: %w", err)
		}
	}

	// Pillar 4: Wall-time timing budget.
	gg.EvaluateTiming(sess.Elapsed, time.Duration(opts.budgetSeconds)*time.Second, opts.budgetMultiplier, report)
	return nil
}

func resolveRepoRoot(explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("determine working directory: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go", "tools", "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate Eshu repository root; pass -repo-root")
		}
		dir = parent
	}
}

func resolvePath(repoRoot, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(repoRoot, path)
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
