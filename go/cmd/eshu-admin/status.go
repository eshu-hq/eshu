// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/spf13/cobra"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

const defaultStatusFormat = "text"

// newStatusCmd builds `eshu-admin status`, the one-shot renderer for the
// shared Eshu status report that used to ship as the standalone
// eshu-admin-status binary. It reads Postgres directly, like the
// credential commands, rather than going through the API.
func newStatusCmd() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Render the shared Eshu status report from Postgres",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runStatus(cmd.Context(), format, cmd.OutOrStdout(), os.Getenv)
		},
	}
	cmd.Flags().StringVar(&format, "format", defaultStatusFormat, "output format: text or json")
	return cmd
}

func runStatus(
	ctx context.Context,
	format string,
	stdout io.Writer,
	getenv func(string) string,
) error {
	db, err := runtimecfg.OpenPostgresForWorkload(ctx, getenv, runtimecfg.PostgresWorkloadRuntime)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	statusStore := newAdminStatusStore(statusstore.SQLQueryer{DB: db}, getenv)
	if err := statusStore.StartupError(); err != nil {
		return err
	}

	return renderStatus(
		ctx,
		format,
		stdout,
		statusStore,
		func() time.Time { return time.Now().UTC() },
	)
}

func newAdminStatusStore(queryer statusstore.SQLQueryer, getenv func(string) string) statusstore.StatusStore {
	return statusstore.NewInstrumentedStatusStoreFromEnv(queryer, nil, getenv)
}

func renderStatus(
	ctx context.Context,
	format string,
	stdout io.Writer,
	reader statuspkg.Reader,
	now func() time.Time,
) error {
	report, err := statuspkg.LoadReport(ctx, reader, now(), statuspkg.DefaultOptions())
	if err != nil {
		return err
	}

	switch strings.ToLower(strings.TrimSpace(format)) {
	case "text", "":
		_, err = fmt.Fprintln(stdout, statuspkg.RenderText(report))
		return err
	case "json":
		payload, err := statuspkg.RenderJSON(report)
		if err != nil {
			return fmt.Errorf("render json: %w", err)
		}
		_, err = fmt.Fprintln(stdout, string(payload))
		return err
	default:
		return fmt.Errorf("unsupported format %q", format)
	}
}
