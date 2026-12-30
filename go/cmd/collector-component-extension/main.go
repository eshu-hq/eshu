// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/app"
	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
	"github.com/eshu-hq/eshu/go/internal/contract/invariant"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const serviceName = "collector-component-extension"

type launchMode string

const (
	launchModeCassette launchMode = "cassette"
	launchModeLive     launchMode = "live"
)

type launchOptions struct {
	mode         launchMode
	cassetteFile string
}

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-collector-component-extension"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	bootstrap, err := telemetry.NewBootstrap(serviceName)
	if err != nil {
		fallback := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		fallback.Error("collector bootstrap failed", "event_name", "runtime.startup.failed", "error", err)
		os.Exit(1)
	}
	logger := newCanonicalLogger(bootstrap, nil)

	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		logger.Error(serviceName+" argument parsing failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		os.Exit(1)
	}

	if err := run(context.Background(), opts); err != nil {
		logger.Error("collector-component-extension failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		os.Exit(1)
	}
}

// parseArgs parses the collector launch mode. The default mode is live.
// Cassette mode requires a -cassette-file path.
func parseArgs(args []string) (launchOptions, error) {
	flags := flag.NewFlagSet(serviceName, flag.ContinueOnError)
	mode := flags.String("mode", string(launchModeLive), "collector mode: live or cassette")
	cassetteFile := flags.String("cassette-file", "", "path to a cassette JSON file (cassette mode only)")
	if err := flags.Parse(args); err != nil {
		return launchOptions{}, err
	}
	selectedMode := launchMode(strings.TrimSpace(*mode))
	if selectedMode == "" {
		selectedMode = launchModeLive
	}
	switch selectedMode {
	case launchModeLive:
	case launchModeCassette:
		if strings.TrimSpace(*cassetteFile) == "" {
			return launchOptions{}, fmt.Errorf("-cassette-file is required in cassette mode")
		}
	default:
		return launchOptions{}, fmt.Errorf("unsupported -mode %q", selectedMode)
	}
	return launchOptions{mode: selectedMode, cassetteFile: strings.TrimSpace(*cassetteFile)}, nil
}

func run(parent context.Context, opts launchOptions) error {
	bootstrap, err := telemetry.NewBootstrap("collector-component-extension")
	if err != nil {
		return fmt.Errorf("telemetry bootstrap: %w", err)
	}
	providers, err := telemetry.NewProviders(parent, bootstrap)
	if err != nil {
		return fmt.Errorf("telemetry providers: %w", err)
	}
	defer func() {
		_ = providers.Shutdown(context.Background())
	}()

	logger := newCanonicalLogger(bootstrap, nil)
	tracer := providers.TracerProvider.Tracer(telemetry.DefaultSignalName)
	meter := providers.MeterProvider.Meter(telemetry.DefaultSignalName)
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		return fmt.Errorf("telemetry instruments: %w", err)
	}
	// Count invariant violations on eshu_dp_runtime_invariant_violations_total.
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))
	pprofSrv, err := runtimecfg.NewPprofServer(os.Getenv)
	if err != nil {
		return fmt.Errorf("pprof server: %w", err)
	}
	if pprofSrv != nil {
		if err := pprofSrv.Start(parent); err != nil {
			return fmt.Errorf("pprof server start: %w", err)
		}
		logger.Info("pprof server listening", "addr", pprofSrv.Addr())
		defer func() {
			_ = pprofSrv.Stop(context.Background())
		}()
	}

	// Reap adopted process-adapter zombies: component binaries fork helper
	// grandchildren (e.g. detached telemetry sidecars) that can outlive their
	// parent and reparent here; without an init process they accumulate until
	// fork fails (see internal/runtime OrphanReaper).
	runtimecfg.StartOrphanReaper(parent, logger)

	db, err := runtimecfg.OpenPostgresForWorkload(parent, os.Getenv, runtimecfg.PostgresWorkloadRuntime)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	storeDB := &postgres.InstrumentedDB{
		Inner:       postgres.SQLDB{DB: db},
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "collector_component_extension",
	}
	var runner app.Runner
	switch opts.mode {
	case launchModeCassette:
		runner, err = buildCassetteService(storeDB, opts.cassetteFile, tracer, instruments, logger)
	default:
		runner, err = buildClaimedService(storeDB, os.Getenv, tracer, instruments, logger)
	}
	if err != nil {
		return err
	}
	service, err := app.NewHostedWithStatusServer(
		"collector-component-extension",
		runner,
		postgres.NewInstrumentedStatusStore(postgres.SQLQueryer{DB: db}, instruments),
		runtimecfg.WithPrometheusHandler(providers.PrometheusHandler),
	)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	return service.Run(ctx)
}

// newCanonicalLogger builds the canonical JSON logger and binds it as
// slog.Default, so package-level slog calls and helpers that fall back
// to slog.Default emit canonical records instead of Go's plain-text
// handler output (#13579). A nil writer uses the canonical destination;
// tests pass a capture buffer.
func newCanonicalLogger(bootstrap telemetry.Bootstrap, writer io.Writer) *slog.Logger {
	logger := telemetry.NewLogger(bootstrap, serviceName, serviceName)
	if writer != nil {
		logger = telemetry.NewLoggerWithWriter(bootstrap, serviceName, serviceName, writer)
	}
	slog.SetDefault(logger)
	return logger
}
