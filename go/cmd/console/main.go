// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
)

const (
	appName = "eshu-console"

	defaultListenAddr = ":8080"
	defaultDistDir    = "/srv/console"

	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 5 * time.Second
)

type config struct {
	addr    string
	distDir string
}

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, appName); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := parseConfig(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		logger.Error("invalid console configuration", "error", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = run(ctx, cfg, logger, nil)
	stop()
	if err != nil {
		logger.Error("eshu-console exited with error", "error", err)
		os.Exit(1)
	}
}

func parseConfig(args []string, errOut io.Writer) (config, error) {
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)
	fs.SetOutput(errOut)

	var cfg config
	fs.StringVar(&cfg.addr, "addr", defaultListenAddr, "TCP address to listen on")
	fs.StringVar(&cfg.distDir, "dist", defaultDistDir, "Directory containing built console static assets")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	cfg.addr = strings.TrimSpace(cfg.addr)
	cfg.distDir = strings.TrimSpace(cfg.distDir)
	if cfg.addr == "" {
		return config{}, errors.New("-addr must not be empty")
	}
	if cfg.distDir == "" {
		return config{}, errors.New("-dist must not be empty")
	}
	return cfg, nil
}

// run validates the asset directory, binds the listener, and serves requests
// until ctx is canceled. If onListen is non-nil it receives the bound address.
func run(ctx context.Context, cfg config, logger *slog.Logger, onListen func(net.Addr)) error {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	info, err := os.Stat(cfg.distDir)
	if err != nil {
		return fmt.Errorf("stat console dist dir %q: %w", cfg.distDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("console dist path %q is not a directory", cfg.distDir)
	}

	handler, err := NewHandler(os.DirFS(cfg.distDir), logger)
	if err != nil {
		return fmt.Errorf("init console handler from %q: %w", cfg.distDir, err)
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.addr)
	if err != nil {
		return fmt.Errorf("listen on %q: %w", cfg.addr, err)
	}
	if onListen != nil {
		onListen(ln.Addr())
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("eshu-console listening",
			"addr", ln.Addr().String(),
			"dist", cfg.distDir,
			"version", buildinfo.AppVersion(),
		)
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case serveErr := <-errCh:
		return serveErr
	case <-ctx.Done():
		logger.Info("eshu-console shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
			return fmt.Errorf("graceful shutdown: %w", shutdownErr)
		}
		return <-errCh
	}
}
