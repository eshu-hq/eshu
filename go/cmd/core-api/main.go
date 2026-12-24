// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command eshu-core-api is the headless core lifecycle and commit-intake
// binary. It opens bounded Postgres and telemetry only, seeds bootstrap
// identities and declarative providers, runs optional OIDC session refresh,
// serves POST /workflow.v1/CommitClaimFacts on ESHU_COMMIT_LISTEN when
// configured, and exposes only GET /health, GET /readyz (Postgres ping), and
// /metrics on --addr.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/core/auth"
	"github.com/eshu-hq/eshu/go/internal/invariant"
	"github.com/eshu-hq/eshu/go/internal/query"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	defaultCoreAPIAddr       = ":8080"
	defaultShutdown          = 30 * time.Second
	coreAPIReadHeaderTimeout = 10 * time.Second
	coreAPIReadTimeout       = 30 * time.Second
	coreAPIIdleTimeout       = 120 * time.Second
)

// coreStores bundles the long-lived backend handles serve opens once.
type coreStores struct {
	postgres  *sql.DB
	telemetry *telemetry.Providers
	shutdown  func()
}

// openCorePostgres opens core-api's bounded Postgres pool (#12064) so driver
// errors recorded onto OTel spans and HTTP responses carry only fixed per-Kind
// strings without request parameter leakage.
func openCorePostgres(
	ctx context.Context,
	getenv func(string) string,
	logger *slog.Logger,
) (*sql.DB, error) {
	return internalruntime.OpenBoundedPostgres(ctx, getenv, logger)
}

// openCoreStores bootstraps telemetry and opens bounded Postgres. The caller
// owns the returned cleanup.
func openCoreStores(
	ctx context.Context,
	getenv func(string) string,
	logger *slog.Logger,
) (*coreStores, error) {
	bootstrap, err := telemetry.NewBootstrap("eshu-core-api")
	if err != nil {
		return nil, fmt.Errorf("telemetry bootstrap: %w", err)
	}
	providers, err := telemetry.NewProviders(ctx, bootstrap)
	if err != nil {
		return nil, fmt.Errorf("telemetry providers: %w", err)
	}
	rawDB, err := openCorePostgres(ctx, getenv, logger)
	if err != nil {
		_ = providers.Shutdown(context.Background())
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	logger.Info("backends connected",
		telemetry.EventAttr("runtime.backends.connected"),
		slog.Bool("graph_skipped", true))
	return &coreStores{
		postgres:  rawDB,
		telemetry: providers,
		shutdown: func() {
			_ = rawDB.Close()
			_ = providers.Shutdown(context.Background())
		},
	}, nil
}

// close releases every backend handle.
func (s *coreStores) close() {
	if s == nil {
		return
	}
	s.shutdown()
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stderr))
}

func run(args []string, getenv func(string) string, stderr *os.File) int {
	fs := flag.NewFlagSet("eshu-core-api", flag.ContinueOnError)
	addr := fs.String("addr", defaultCoreAPIAddr, "listen address (host:port)")
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		printCoreAPIVersion(stderr)
		return 0
	}

	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := serve(ctx, getenv, logger, *addr); err != nil {
		logger.Error("core api failed", telemetry.EventAttr("runtime.startup.failed"), slog.String("error", err.Error()))
		return 1
	}
	return 0
}

// printCoreAPIVersion prints the build-time version for --version.
func printCoreAPIVersion(stderr *os.File) {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		_, _ = fmt.Fprintln(stderr, "eshu-core-api "+info.Main.Version)
		return
	}
	_, _ = fmt.Fprintln(stderr, "eshu-core-api dev")
}

// serve runs eshu-core-api in its sole headless mode: bounded Postgres and
// telemetry, admin bootstrap seeding and declarative provider reconciliation,
// OIDC session refresh, the optional :8089 CommitClaimFacts listener, and
// GET /health, GET /readyz (Postgres ping), and /metrics on addr.
func serve(ctx context.Context, getenv func(string) string, logger *slog.Logger, addr string) error {
	stores, err := openCoreStores(ctx, getenv, logger)
	if err != nil {
		return err
	}
	defer stores.close()
	rawDB := stores.postgres
	providers := stores.telemetry

	instruments, err := telemetry.NewInstruments(otel.Meter(telemetry.DefaultSignalName))
	if err != nil {
		return fmt.Errorf("register query instruments: %w", err)
	}
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))

	auditStore := query.CoreGovernanceAuditStore(rawDB, instruments, logger)
	appender := query.CoreGovernanceAuditAppender(auditStore)

	if err := seedCoreIdentities(ctx, rawDB, getenv, instruments, logger, appender); err != nil {
		return err
	}

	listenerCtx, stopListener := context.WithCancel(ctx)
	defer stopListener()

	if err := startCoreOIDCSessionRefresh(listenerCtx, getenv, rawDB, instruments, logger); err != nil {
		return err
	}

	commitErrCh, err := startCoreCommitListener(listenerCtx, getenv, rawDB, instruments, logger)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		stopListener()
		_ = awaitCommitResult(commitErrCh)
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	handler := newCoreProbeMetricsMux(rawDB, providers.PrometheusHandler)
	server := newCoreAPIServer(ln.Addr().String(), handler)
	logger.Info("core api listening",
		telemetry.EventAttr("runtime.server.listening"),
		slog.String("addr", ln.Addr().String()),
	)
	primaryErrCh := make(chan error, 1)
	go func() { primaryErrCh <- server.Serve(ln) }()
	return joinCoreServers(ctx, stopListener, server, primaryErrCh, commitErrCh, coreShutdownTimeout(getenv), instruments)
}

// startCoreOIDCSessionRefresh starts the background OIDC active-session
// revocation refresh worker when configured. A nil worker (the feature is
// off) starts nothing and reports no error.
func startCoreOIDCSessionRefresh(
	ctx context.Context,
	getenv func(string) string,
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	worker, err := auth.NewOIDCSessionRefreshWorker(getenv, rawDB, instruments, logger)
	if err != nil {
		return fmt.Errorf("configure oidc session refresh: %w", err)
	}
	if worker == nil {
		return nil
	}
	go worker.Run(ctx)
	logger.Info("oidc session refresh worker started",
		telemetry.EventAttr("auth.oidc.session_refresh.started"))
	return nil
}

// coreShutdownTimeout reads the graceful shutdown timeout, defaulting to
// 30 s on unset or invalid input.
func coreShutdownTimeout(getenv func(string) string) time.Duration {
	if getenv != nil {
		if raw := strings.TrimSpace(getenv("ESHU_API_SHUTDOWN_TIMEOUT")); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil {
				return d
			}
		}
	}
	return defaultShutdown
}

// newCoreAPIServer constructs the :8080 probe/metrics HTTP server with
// bounded read and idle timeouts (#13181).
func newCoreAPIServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: coreAPIReadHeaderTimeout,
		ReadTimeout:       coreAPIReadTimeout,
		WriteTimeout:      0,
		IdleTimeout:       coreAPIIdleTimeout,
	}
}

// coreServeFailed reports whether a Serve/ListenAndServe return must fail the
// process. http.ErrServerClosed is the clean shutdown path.
func coreServeFailed(err error) bool {
	return err != nil && !errors.Is(err, http.ErrServerClosed)
}

// shutdownCoreServer drains the primary server under the shared shutdown
// deadline so in-flight requests complete instead of truncating, recording
// eshu_dp_shutdown_duration_seconds when instruments are wired.
func shutdownCoreServer(primary *http.Server, shutdownTimeout time.Duration, instruments *telemetry.Instruments) error {
	start := time.Now()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()
	err := primary.Shutdown(shutdownCtx)
	if instruments != nil && instruments.APIShutdownDuration != nil {
		result := "success"
		if err != nil {
			if errors.Is(shutdownCtx.Err(), context.DeadlineExceeded) {
				result = "timeout"
			} else {
				result = "error"
			}
		}
		instruments.APIShutdownDuration.Record(context.Background(), time.Since(start).Seconds(),
			metric.WithAttributes(telemetry.AttrResult(result)))
	}
	return err
}

// awaitCommitResult waits for the commit listener to finish. A nil channel
// means the lane is dark (no listener configured), so there is nothing to
// wait for and the join continues with the primary result alone.
func awaitCommitResult(commitErrCh <-chan error) error {
	if commitErrCh == nil {
		return nil
	}
	return <-commitErrCh
}

// joinCoreServers joins the primary server and the commit listener after
// the first of them — or the process context — finishes, so no return
// abandons the other server mid-flight.
func joinCoreServers(
	ctx context.Context,
	cancel context.CancelFunc,
	primary *http.Server,
	primaryErrCh <-chan error,
	commitErrCh <-chan error,
	shutdownTimeout time.Duration,
	instruments *telemetry.Instruments,
) error {
	select {
	case <-ctx.Done():
		primaryErr := shutdownCoreServer(primary, shutdownTimeout, instruments)
		commitErr := awaitCommitResult(commitErrCh)
		if coreServeFailed(primaryErr) {
			return primaryErr
		}
		if coreServeFailed(commitErr) {
			return commitErr
		}
		return nil
	case err := <-primaryErrCh:
		if coreServeFailed(err) {
			cancel()
		}
		commitErr := awaitCommitResult(commitErrCh)
		if coreServeFailed(err) {
			return err
		}
		return commitErr
	case err := <-commitErrCh:
		cancel()
		primaryErr := shutdownCoreServer(primary, shutdownTimeout, instruments)
		if coreServeFailed(err) {
			return err
		}
		return primaryErr
	}
}
