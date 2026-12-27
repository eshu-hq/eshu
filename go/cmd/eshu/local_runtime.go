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
	"strings"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/cli/procexec"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

const (
	localMCPBinEnv         = "ESHU_MCP_BIN"
	localMCPDefaultBinary  = "eshu-mcp"
	localIndexerBinEnv     = "ESHU_LOCAL_INDEXER_BIN"
	localMCPSteerStderrCap = 4096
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
	if e.code == 0 {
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

	resolved, err := exec.LookPath(localMCPDefaultBinary)
	if err != nil {
		return "", fmt.Errorf(
			"%w: %q was not found in PATH (%w); install or upgrade eshu-mcp (https://github.com/eshu-hq/eshu-mcp) or set %s=/path/to/eshu-mcp",
			ErrLocalMCPBinaryNotFound,
			localMCPDefaultBinary,
			err,
			localMCPBinEnv,
		)
	}
	return resolved, nil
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

func localMCPRejectedLocalSQLite(stderrText string) bool {
	lower := strings.ToLower(stderrText)
	if !strings.Contains(lower, "local-sqlite") {
		return false
	}
	return strings.Contains(lower, "flag provided but not defined") ||
		strings.Contains(lower, "unknown flag") ||
		strings.Contains(lower, "unknown shorthand flag")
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

	args := []string{
		"--transport", "stdio",
		"--local-sqlite",
		"--worktree", identity.WorktreeRoot,
		"--surface", string(opts.Surface),
		"--shape", string(opts.Shape),
		fmt.Sprintf("--compact=%t", opts.Compact),
		fmt.Sprintf("--auto-index=%t", opts.AutoIndex),
	}

	// Stdout carries JSON-RPC 2.0 exclusively; operator logs go to stderr.
	logger := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))

	var stderrTail boundedBuffer
	stderrTail.max = localMCPSteerStderrCap

	// #nosec G204 -- invokes operator-selected eshu-mcp binary with validated local stdio flags.
	child := exec.CommandContext(ctx, binPath, args...)
	child.Env = buildLocalMCPEnv()
	child.Stdin = cmd.InOrStdin()
	child.Stdout = cmd.OutOrStdout()
	child.Stderr = io.MultiWriter(cmd.ErrOrStderr(), &stderrTail)

	if err := child.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitCode()
			if localMCPRejectedLocalSQLite(stderrTail.buf.String()) {
				logger.Warn("eshu-mcp rejected --local-sqlite flag", "binary", binPath, "exit_code", code)
				return &localMCPExitError{
					code: code,
					message: fmt.Sprintf(
						"eshu-mcp (%s) rejected --local-sqlite (exit %d); upgrade eshu-mcp to a release supporting --transport stdio --local-sqlite or point %s at a compatible binary",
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
		return fmt.Errorf("run eshu-mcp (%s): %w", binPath, err)
	}
	return nil
}
