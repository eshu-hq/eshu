// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/metric"

	statusdiag "github.com/eshu-hq/eshu/go/cmd/eshu-local-api/diagnostic"
	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const apiRecoveryResponseMargin = time.Minute

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if handled, err := printAPIVersionFlag(args, stdout); handled {
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	bootstrap, err := telemetry.NewBootstrap("eshu-api")
	if err != nil {
		fallback := slog.New(slog.NewJSONHandler(stderr, nil))
		fallback.Error("api bootstrap failed", "event_name", "runtime.startup.failed", "error", err)
		return 1
	}
	logger := newLogger(bootstrap, stderr)
	providers, err := telemetry.NewProviders(ctx, bootstrap)
	if err != nil {
		logger.Error("api telemetry providers failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		return 1
	}
	defer func() {
		if err := providers.Shutdown(context.Background()); err != nil {
			logger.Error("telemetry shutdown failed", telemetry.EventAttr("runtime.shutdown.failed"), "error", err)
		}
	}()
	diagnostics, err := statusdiag.New(os.Getenv, providers.TracerProvider)
	if err != nil {
		logger.Error("status diagnostic startup failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		return 1
	}

	pprofSrv, err := runtimecfg.NewPprofServer(os.Getenv)
	if err != nil {
		logger.Error("pprof server failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		return 1
	}
	if pprofSrv != nil {
		if err := pprofSrv.Start(ctx); err != nil {
			logger.Error("pprof server start failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
			return 1
		}
		logger.Info("pprof server listening", telemetry.EventAttr("runtime.server.listening"), "addr", pprofSrv.Addr())
		defer func() {
			_ = pprofSrv.Stop(context.Background())
		}()
	}

	mux, cleanup, instruments, err := wireAPI(ctx, os.Getenv, logger, providers.PrometheusHandler, diagnostics)
	if err != nil {
		logger.Error("wire api failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		return 1
	}
	defer cleanup()

	// The commit listener is the serving socket for the satellite
	// CommitClaimFacts proxy. Unset ESHU_COMMIT_LISTEN keeps the core
	// dark: wireCommitListener returns nil and nothing below runs.
	commitSrv, commitCleanup, err := wireCommitListener(ctx, os.Getenv, logger)
	if err != nil {
		logger.Error("wire commit listener failed", telemetry.EventAttr("runtime.startup.failed"), "error", err)
		return 1
	}
	commitDone := make(chan struct{})
	if commitSrv != nil {
		defer commitCleanup()
		go func() {
			defer close(commitDone)
			<-ctx.Done()
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), apiShutdownTimeout(os.Getenv))
			defer shutdownCancel()
			if err := commitSrv.Shutdown(shutdownCtx); err != nil {
				logger.Error("commit listener shutdown failed", telemetry.EventAttr("runtime.shutdown.failed"), "error", err)
			}
		}()
		go func() {
			logger.Info("commit listener listening on address", telemetry.EventAttr("runtime.server.listening"), "address", commitSrv.Addr)
			if err := commitSrv.ListenAndServe(); commitServeFailed(err) {
				logger.Error("commit listen failed", telemetry.EventAttr("runtime.server.failed"), "error", err, "address", commitSrv.Addr)
				os.Exit(1)
			}
		}()
	} else {
		close(commitDone)
	}

	addr := os.Getenv("ESHU_API_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	handler := otelhttp.NewHandler(
		mux, "eshu-api",
		otelhttp.WithMessageEvents(otelhttp.ReadEvents, otelhttp.WriteEvents),
	)
	if diagnostics != nil {
		handler = diagnostics.Middleware(handler)
	}

	srv := newAPIServer(addr, handler)

	shutdownTimeout := apiShutdownTimeout(os.Getenv)
	shutdownDone := make(chan struct{})
	go func() {
		<-ctx.Done()
		defer close(shutdownDone)
		start := time.Now()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer shutdownCancel()
		err := srv.Shutdown(shutdownCtx)
		duration := time.Since(start).Seconds()
		result := "success"
		if err != nil {
			if shutdownCtx.Err() == context.DeadlineExceeded {
				result = "timeout"
			} else {
				result = "error"
			}
		}
		instruments.APIShutdownDuration.Record(context.Background(), duration,
			metric.WithAttributes(telemetry.AttrResult(result)))
	}()

	logger.Info("eshu-api listening on address", telemetry.EventAttr("runtime.server.listening"), "address", addr)
	serveErr := srv.ListenAndServe()
	mainFailed := awaitCommitShutdown(ctx, cancel, serveErr, commitDone)
	waitForDiagnosticShutdown(diagnostics != nil, shutdownDone)
	if diagnostics != nil {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := diagnostics.Flush(flushCtx); err != nil {
			logger.Error("status diagnostic flush failed", telemetry.EventAttr("runtime.shutdown.failed"), "error", err)
		}
		flushCancel()
	}
	if mainFailed {
		logger.Error("api listen failed", telemetry.EventAttr("runtime.server.failed"), "error", serveErr, "address", addr)
		return 1
	}
	logger.Info("eshu-api shutdown complete", telemetry.EventAttr("runtime.server.stopped"))
	return 0
}

func waitForDiagnosticShutdown(enabled bool, shutdownDone <-chan struct{}) {
	if enabled {
		<-shutdownDone
	}
}

// newAPIServer keeps the response budget longer than the recovery drain fence.
// A hard-killed reducer can hold its lease until claim_until; the recovery
// handler waits safely for that lease instead of retiring its generation. The
// server must still be able to return the transaction's eventual result.
// ReadTimeout bounds the whole request read, body included (#10203 L1), so
// a client that stalls mid-body cannot hold a connection past 30 seconds.
func newAPIServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout: reset.DefaultRefinalizeDrainTimeout +
			apiRecoveryResponseMargin,
		IdleTimeout: 120 * time.Second,
	}
}

func printAPIVersionFlag(args []string, stdout io.Writer) (bool, error) {
	return buildinfo.PrintVersionFlag(args, stdout, "eshu-api")
}

func newLogger(bootstrap telemetry.Bootstrap, writer io.Writer) *slog.Logger {
	return telemetry.NewLoggerWithWriter(bootstrap, "api", "api", writer)
}
