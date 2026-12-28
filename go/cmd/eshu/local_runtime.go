// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
	"github.com/eshu-hq/eshu/go/internal/cli/procexec"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

const (
	localMCPBinEnv          = "ESHU_MCP_BIN"
	localMCPDefaultBinary   = "eshu-mcp"
	localMCPFallbackBinary  = "eshu-mcp-server"
	localIndexerBinEnv      = "ESHU_LOCAL_INDEXER_BIN"
	localMCPStderrHeadCap   = 4096
	localMCPCancelWaitDelay = 5 * time.Second
)

// ErrLocalMCPBinaryNotFound reports that no executable eshu-mcp binary could be
// resolved via ESHU_MCP_BIN or PATH.
var ErrLocalMCPBinaryNotFound = errors.New("eshu-mcp binary not found")

type localMCPExitError struct {
	code    int
	message string
	err     error
}

func (e *localMCPExitError) Error() string {
	return e.message
}

func (e *localMCPExitError) ExitCode() int {
	if e.code <= 0 {
		return 1
	}
	return e.code
}

func (e *localMCPExitError) Unwrap() error {
	return e.err
}

type boundedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	remaining := b.max - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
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

// openLocalGraphStore opens the rebuildable local SQLite store bound to a
// resolved worktree identity with CLI warn-level structured logging.
func openLocalGraphStore(ctx context.Context, cmd *cobra.Command, identity localgraph.WorktreeIdentity) (*localgraph.Store, error) {
	logger := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	store, err := localgraph.Open(
		ctx,
		identity.DBPath,
		localgraph.WithWorktreeIdentity(identity),
		localgraph.WithAutoRebuild(true),
		localgraph.WithLogger(logger),
	)
	if err != nil {
		return nil, fmt.Errorf("open local SQLite code graph: %w", err)
	}
	return store, nil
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
	store, err := openLocalGraphStore(ctx, cmd, identity)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	stats, err := store.IndexWorktree(ctx, localgraph.IndexOptions{
		WorktreeRoot:       identity.WorktreeRoot,
		Full:               opts.Full,
		GoTypeCheck:        opts.GoTypeCheck,
		GoTypeCheckTimeout: localgraph.DefaultGoAnalyzeTimeout,
	})
	if err != nil {
		return fmt.Errorf("index local code graph: %w", err)
	}

	var scipStats *localgraph.SCIPImportStats
	if scipPath := strings.TrimSpace(opts.SCIP); scipPath != "" {
		imported, scipErr := store.IngestSCIP(ctx, localgraph.SCIPImportOptions{
			WorktreeRoot: identity.WorktreeRoot,
			IndexPath:    scipPath,
		})
		if scipErr != nil {
			return fmt.Errorf("ingest SCIP index: %w", scipErr)
		}
		scipStats = &imported
		stats.EdgesTotal = imported.EdgesTotal
	}

	if opts.Quiet {
		return nil
	}
	if opts.JSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(struct {
			localgraph.IndexStats
			SCIP                  *localgraph.SCIPImportStats `json:"scip,omitempty"`
			ParityProvenLanguages []string                    `json:"parity_proven_languages,omitempty"`
		}{
			IndexStats:            stats,
			SCIP:                  scipStats,
			ParityProvenLanguages: localgraph.ParityProvenTreeSitterLanguages(),
		})
	}
	scipSuffix := ""
	if scipStats != nil {
		scipSuffix = fmt.Sprintf(
			" scip_files=%d scip_edges=%d scip_unmatched=%d",
			scipStats.CoveredFiles,
			scipStats.EdgesWritten,
			scipStats.UnmatchedSymbols,
		)
	}
	if stats.GoTypeCheck != nil {
		scipSuffix += fmt.Sprintf(
			" go_typecheck_files=%d go_typecheck_edges=%d go_typecheck_blockers=%d",
			stats.GoTypeCheck.CoveredFiles,
			stats.GoTypeCheck.EdgesWritten,
			stats.GoTypeCheck.BlockersDetected,
		)
	}
	_, err = fmt.Fprintf(
		cmd.OutOrStdout(),
		"local sqlite index ready worktree=%s files=%d (indexed=%d skipped=%d deleted=%d) nodes=%d edges=%d duration=%dms%s\n",
		identity.WorktreeID[:12],
		stats.FilesScanned,
		stats.FilesIndexed,
		stats.FilesSkipped,
		stats.FilesDeleted,
		stats.NodesTotal,
		stats.EdgesTotal,
		stats.DurationMS,
		scipSuffix,
	)
	return err
}

// defaultRunLocalDeadCode evaluates dead code over the existing local
// index, auto-indexing once when the index is empty. With GoTypeCheck it
// indexes and runs compiler-exact Go analysis before evaluating.
func defaultRunLocalDeadCode(cmd *cobra.Command, opts localDeadCodeOptions) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	identity, err := resolveLocalWorktreeIdentity(opts.Worktree)
	if err != nil {
		return err
	}
	store, err := openLocalGraphStore(ctx, cmd, identity)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	evalOpts := localgraph.DeadCodeOptions{
		WorktreeRoot: identity.WorktreeRoot,
		Options: exactdeadcode.Options{
			ScopePrefix:      opts.Scope,
			IncludeGenerated: opts.IncludeGenerated,
			ClosedWorld:      opts.ClosedWorld,
			Limit:            opts.Limit,
			Offset:           opts.Offset,
		},
	}

	var report exactdeadcode.Report
	if opts.GoTypeCheck {
		if _, indexErr := store.IndexWorktree(ctx, localgraph.IndexOptions{
			WorktreeRoot:       identity.WorktreeRoot,
			GoTypeCheck:        true,
			GoTypeCheckTimeout: localgraph.DefaultGoAnalyzeTimeout,
		}); indexErr != nil {
			return fmt.Errorf("index local code graph: %w", indexErr)
		}
		report, err = store.EvaluateDeadCode(ctx, evalOpts)
	} else {
		report, err = store.EvaluateDeadCode(ctx, evalOpts)
		if err == nil && report.Analysis.Coverage.TotalFiles == 0 {
			// Empty index (or empty scope): index once, then re-evaluate
			// so a fresh worktree works without a separate index call.
			if _, indexErr := store.IndexWorktree(ctx, localgraph.IndexOptions{
				WorktreeRoot: identity.WorktreeRoot,
			}); indexErr != nil {
				return fmt.Errorf("index local code graph: %w", indexErr)
			}
			report, err = store.EvaluateDeadCode(ctx, evalOpts)
		}
	}
	if err != nil {
		return fmt.Errorf("evaluate local dead code: %w", err)
	}

	if opts.JSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(report)
	}
	return writeLocalDeadCodeText(cmd.OutOrStdout(), report)
}

// writeLocalDeadCodeText renders a concise human summary: truth level,
// certification, dead and test-only counts, blockers, and dead symbols.
func writeLocalDeadCodeText(out io.Writer, report exactdeadcode.Report) error {
	scope := report.ScopePrefix
	if scope == "" {
		scope = "(worktree)"
	}
	if _, err := fmt.Fprintf(
		out,
		"dead-code scope=%s truth.level=%s exactness_certified=%t dead=%d test_only_consumers=%d truncated=%t\n",
		scope, report.Truth.Level, report.Analysis.ExactnessCertified,
		report.TotalDead, report.TotalTestOnly, report.Truncated,
	); err != nil {
		return err
	}
	if report.Truth.Reason != "" {
		if _, err := fmt.Fprintf(out, "truth.reason=%s\n", report.Truth.Reason); err != nil {
			return err
		}
	}
	for _, b := range report.Analysis.ObservedBlockers {
		if _, err := fmt.Fprintf(out, "blocker %s %s:%d %s\n", b.Kind, b.Path, b.Line, b.Detail); err != nil {
			return err
		}
	}
	for _, d := range report.Dead {
		if _, err := fmt.Fprintf(out, "dead %s %s:%d %s\n", d.Classification, d.Path, d.StartLine, d.Qualified); err != nil {
			return err
		}
	}
	for _, d := range report.TestOnlyConsumers {
		if _, err := fmt.Fprintf(out, "test_only %s:%d %s\n", d.Path, d.StartLine, d.Qualified); err != nil {
			return err
		}
	}
	return nil
}

func resolveLocalMCPBinary() (string, error) {
	if override := strings.TrimSpace(os.Getenv(localMCPBinEnv)); override != "" {
		resolved, err := exec.LookPath(override)
		if err != nil {
			return "", fmt.Errorf(
				"%w: %s=%q is not executable (%w); verify the binary path or install %s in PATH",
				ErrLocalMCPBinaryNotFound,
				localMCPBinEnv,
				override,
				err,
				localMCPDefaultBinary,
			)
		}
		return resolved, nil
	}

	var lastErr error
	for _, candidate := range []string{localMCPDefaultBinary, localMCPFallbackBinary} {
		resolved, err := exec.LookPath(candidate)
		if err == nil {
			return resolved, nil
		}
		lastErr = err
	}
	return "", fmt.Errorf(
		"%w: neither %q nor %q was found in PATH (%w); install or upgrade eshu-mcp (https://github.com/eshu-hq/eshu-mcp) or set %s=/path/to/eshu-mcp",
		ErrLocalMCPBinaryNotFound,
		localMCPDefaultBinary,
		localMCPFallbackBinary,
		lastErr,
		localMCPBinEnv,
	)
}

func buildLocalMCPEnv() []string {
	base := procexec.Environ()
	if strings.TrimSpace(os.Getenv(localIndexerBinEnv)) != "" {
		return base
	}
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return base
	}
	return procexec.MergeEnvironment(base, map[string]string{
		localIndexerBinEnv: exe,
	})
}

// localMCPRejectedLocalSQLite reports whether stderr from an eshu-mcp child
// invoked with --local-sqlite --transport stdio indicates an older binary that
// does not support local SQLite mode. A binary supporting --local-sqlite enters
// local stdio mode before any Postgres pool initialization or HTTP-only
// --core-base-url check, so those startup errors only occur when an older
// monolith/hosted-only binary ignores --local-sqlite and falls through.
func localMCPRejectedLocalSQLite(stderrText string) bool {
	lower := strings.ToLower(stderrText)
	if strings.Contains(lower, "local-sqlite") &&
		(strings.Contains(lower, "flag provided but not defined") ||
			strings.Contains(lower, "unknown flag") ||
			strings.Contains(lower, "unknown shorthand flag")) {
		return true
	}
	return strings.Contains(lower, "load postgres pool config") ||
		strings.Contains(lower, "set eshu_fact_store_dsn") ||
		strings.Contains(lower, "set eshu_postgres_dsn") ||
		strings.Contains(lower, "eshu_postgres_dsn must be set") ||
		strings.Contains(lower, "--core-base-url is required")
}

func classifyLocalMCPExitError(binPath string, exitErr *exec.ExitError, stderrHead string, logger *slog.Logger) *localMCPExitError {
	code := exitErr.ExitCode()
	if code < 0 {
		if exitErr.ProcessState != nil {
			if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				sig := ws.Signal()
				sigCode := 128 + int(sig)
				if sigCode <= 0 {
					sigCode = 1
				}
				logger.Warn("eshu-mcp terminated by signal", "binary", binPath, "signal", sig.String(), "exit_code", sigCode)
				return &localMCPExitError{
					code:    sigCode,
					message: fmt.Sprintf("eshu-mcp (%s) terminated by signal %s (exit %d)", binPath, sig.String(), sigCode),
					err:     exitErr,
				}
			}
		}
		code = 1
	}
	if code <= 0 {
		code = 1
	}
	if localMCPRejectedLocalSQLite(stderrHead) {
		logger.Warn("eshu-mcp does not support --local-sqlite", "binary", binPath, "exit_code", code)
		return &localMCPExitError{
			code: code,
			message: fmt.Sprintf(
				"eshu-mcp (%s) does not support --local-sqlite (exit %d); upgrade eshu-mcp to a release supporting --local-sqlite --transport stdio or point %s at a compatible binary",
				binPath,
				code,
				localMCPBinEnv,
			),
			err: exitErr,
		}
	}
	logger.Warn("eshu-mcp exited with non-zero status", "binary", binPath, "exit_code", code)
	return &localMCPExitError{
		code:    code,
		message: fmt.Sprintf("eshu-mcp (%s) exited with status %d", binPath, code),
		err:     exitErr,
	}
}

func defaultRunLocalMCP(cmd *cobra.Command, opts localMCPOptions) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	binPath, err := resolveLocalMCPBinary()
	if err != nil {
		return err
	}

	identity, err := resolveLocalWorktreeIdentity(opts.Worktree)
	if err != nil {
		return err
	}

	// Pass --local-sqlite first so older stdlib-flag eshu-mcp binaries reject it
	// immediately and trigger localMCPRejectedLocalSQLite upgrade guidance.
	args := []string{
		"--local-sqlite",
		"--transport", "stdio",
		"--worktree", identity.WorktreeRoot,
		"--surface", string(opts.Surface),
		"--shape", string(opts.Shape),
		fmt.Sprintf("--compact=%t", opts.Compact),
		fmt.Sprintf("--auto-index=%t", opts.AutoIndex),
	}

	// Stdout carries JSON-RPC 2.0 exclusively; operator logs go to stderr.
	logger := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))

	var stderrHead boundedBuffer
	stderrHead.max = localMCPStderrHeadCap

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// #nosec G204 -- invokes operator-selected eshu-mcp binary with validated local stdio flags.
	child := exec.CommandContext(sigCtx, binPath, args...)
	child.Cancel = func() error {
		if child.Process == nil {
			return nil
		}
		return child.Process.Signal(syscall.SIGTERM)
	}
	child.WaitDelay = localMCPCancelWaitDelay
	child.Env = buildLocalMCPEnv()
	child.Stdin = cmd.InOrStdin()
	child.Stdout = cmd.OutOrStdout()
	child.Stderr = io.MultiWriter(cmd.ErrOrStderr(), &stderrHead)

	if err := child.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return classifyLocalMCPExitError(binPath, exitErr, stderrHead.buf.String(), logger)
		}
		return fmt.Errorf("run eshu-mcp (%s): %w", binPath, err)
	}
	return nil
}
