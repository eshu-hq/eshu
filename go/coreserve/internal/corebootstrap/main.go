// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

const (
	dsnEnv           = "ESHU_POSTGRES_DSN"
	parentModule     = "github.com/eshu-hq/eshu/go"
	bootstrapTimeout = 3 * time.Minute
)

var (
	errNotDisposable = errors.New("refusing to bootstrap: pass -disposable to declare the database disposable")
	errMissingDSN    = errors.New(dsnEnv + " is not set")
)

// applyFunc applies core's Postgres bootstrap to the database dsn names.
type applyFunc func(ctx context.Context, dsn string) error

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, applyCoreBootstrap)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "corebootstrap: %v\n", err)
		os.Exit(1)
	}
}

// run parses args, reads the DSN through getenv, and applies the bootstrap
// only when -disposable is set and the DSN is non-empty.
func run(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, apply applyFunc) error {
	flags := flag.NewFlagSet("corebootstrap", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	disposable := flags.Bool("disposable", false, "declare the target database disposable (required)")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse arguments: %w", err)
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %q", flags.Args())
	}
	if !*disposable {
		return errNotDisposable
	}
	dsn := strings.TrimSpace(getenv(dsnEnv))
	if dsn == "" {
		return errMissingDSN
	}
	if err := apply(ctx, dsn); err != nil {
		return fmt.Errorf("apply core bootstrap: %w", err)
	}
	if _, err := fmt.Fprintf(stdout, "corebootstrap: applied core bootstrap parent=%s\n", parentVersion()); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}

// applyCoreBootstrap opens dsn through pgx and runs postgres.ApplyBootstrap,
// the same entry core's bootstrap-data-plane binary uses for Postgres.
func applyCoreBootstrap(ctx context.Context, dsn string) error {
	ctx, cancel := context.WithTimeout(ctx, bootstrapTimeout)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open postgres: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		return errors.Join(fmt.Errorf("ping postgres: %w", err), db.Close())
	}
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		return errors.Join(err, db.Close())
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("close postgres: %w", err)
	}
	return nil
}

// parentVersion reports the parent module version linked into this binary,
// which is the version go.mod pins.
func parentVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, dep := range info.Deps {
		if dep.Path == parentModule {
			if dep.Replace != nil {
				return dep.Version + "=>" + dep.Replace.Path + "@" + dep.Replace.Version
			}
			return dep.Version
		}
	}
	return "unknown"
}
