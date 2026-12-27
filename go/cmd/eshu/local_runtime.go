// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/eshulocal"
	"github.com/eshu-hq/eshu/go/internal/localgraphquery"
	"github.com/eshu-hq/eshu/go/internal/localmcp"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

type localAutoIndexer struct {
	store        *localgraph.Store
	worktreeRoot string
}

func (a *localAutoIndexer) EnsureFresh(ctx context.Context) error {
	report, err := a.store.CheckFreshness(ctx, a.worktreeRoot)
	if err == nil && report.State == "fresh" {
		return nil
	}
	_, err = a.store.IndexWorktree(ctx, localgraph.IndexOptions{
		WorktreeRoot: a.worktreeRoot,
	})
	if err != nil {
		return fmt.Errorf("auto-index worktree %q: %w", a.worktreeRoot, err)
	}
	return nil
}

func resolveLocalWorktreeIdentity(explicitRoot string) (localgraph.WorktreeIdentity, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return localgraph.WorktreeIdentity{}, fmt.Errorf("resolve working directory: %w", err)
	}
	root, err := eshulocal.ResolveWorkspaceRoot(cwd, strings.TrimSpace(explicitRoot))
	if err != nil {
		return localgraph.WorktreeIdentity{}, fmt.Errorf("resolve local worktree root: %w", err)
	}
	identity, err := localgraph.ResolveWorktreeIdentity(root)
	if err != nil {
		return localgraph.WorktreeIdentity{}, fmt.Errorf("resolve worktree identity: %w", err)
	}
	return identity, nil
}

func defaultRunLocalIndex(cmd *cobra.Command, opts localIndexOptions) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	identity, err := resolveLocalWorktreeIdentity(opts.Worktree)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	store, err := localgraph.Open(
		ctx,
		identity.DBPath,
		localgraph.WithWorktreeIdentity(identity),
		localgraph.WithAutoRebuild(true),
		localgraph.WithLogger(logger),
	)
	if err != nil {
		return fmt.Errorf("open local SQLite code graph: %w", err)
	}
	defer func() {
		_ = store.Close()
	}()

	stats, err := store.IndexWorktree(ctx, localgraph.IndexOptions{
		WorktreeRoot: identity.WorktreeRoot,
		Full:         opts.Full,
	})
	if err != nil {
		return fmt.Errorf("index local code graph: %w", err)
	}
	if opts.Quiet {
		return nil
	}
	if opts.JSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(stats)
	}
	_, err = fmt.Fprintf(
		cmd.OutOrStdout(),
		"local sqlite index ready worktree=%s files=%d (indexed=%d skipped=%d deleted=%d) nodes=%d edges=%d duration=%dms\n",
		identity.WorktreeID[:12],
		stats.FilesScanned,
		stats.FilesIndexed,
		stats.FilesSkipped,
		stats.FilesDeleted,
		stats.NodesTotal,
		stats.EdgesTotal,
		stats.DurationMS,
	)
	return err
}

func defaultRunLocalMCP(cmd *cobra.Command, opts localMCPOptions) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	identity, err := resolveLocalWorktreeIdentity(opts.Worktree)
	if err != nil {
		return err
	}

	// Stdout carries JSON-RPC 2.0 exclusively; all structured logs go to stderr.
	logger := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
	store, err := localgraph.Open(
		ctx,
		identity.DBPath,
		localgraph.WithWorktreeIdentity(identity),
		localgraph.WithAutoRebuild(true),
		localgraph.WithLogger(logger),
	)
	if err != nil {
		return fmt.Errorf("open local SQLite code graph: %w", err)
	}
	defer func() {
		_ = store.Close()
	}()

	// Defer auto-indexing to tool calls (via localAutoIndexer.EnsureFresh) so
	// MCP `initialize` answers immediately without blocking on a cold index.
	querySvc := localgraphquery.NewService(
		store,
		localgraphquery.WithWorktreeRoot(identity.WorktreeRoot),
		localgraphquery.WithGoASTExactProven(true),
		localgraphquery.WithLogger(logger),
	)

	serverOpts := []localmcp.Option{
		localmcp.WithSurface(opts.Surface),
		localmcp.WithShape(opts.Shape),
		localmcp.WithCompact(opts.Compact),
		localmcp.WithLogger(logger),
	}
	if opts.AutoIndex {
		serverOpts = append(serverOpts, localmcp.WithAutoIndexer(&localAutoIndexer{
			store:        store,
			worktreeRoot: identity.WorktreeRoot,
		}))
	}

	srv := localmcp.NewServer(querySvc, serverOpts...)
	defer func() {
		snap := srv.MetricsSnapshot()
		logger.Info(
			"local mcp server stopped",
			"calls_total", snap.CallsTotal,
			"errors_total", snap.ErrorsTotal,
			"budget_cuts_total", snap.BudgetCutsTotal,
			"auto_index_runs", snap.AutoIndexRuns,
		)
	}()
	return srv.ServeStdio(ctx, cmd.InOrStdin(), cmd.OutOrStdout())
}
