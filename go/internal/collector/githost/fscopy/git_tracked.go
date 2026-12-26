// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fscopy

import (
	"context"
	"encoding/hex"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// NewGitCommand constructs a process-group-isolated git subprocess command.
func NewGitCommand(ctx context.Context, args ...string) *exec.Cmd {
	return runtimecfg.NewProcessGroupCommand(ctx, "git", args...) // #nosec G204 -- git binary is fixed; args are internally constructed
}

// GitTrackedFiles resolves the set of slash-separated relative paths git tracks
// in the repository rooted at gitDir.
func GitTrackedFiles(ctx context.Context, gitDir string) (map[string]struct{}, bool) {
	command := NewGitCommand(ctx, "-C", gitDir, "ls-files", "-z")
	output, err := command.Output()
	if err != nil {
		return nil, false
	}
	return parseGitTrackedPaths(output), true
}

// GitTrackedFilesAtCommit resolves tracked paths at a specific commit SHA.
func GitTrackedFilesAtCommit(ctx context.Context, gitDir, commitSHA string) (map[string]struct{}, bool) {
	commitSHA = strings.TrimSpace(commitSHA)
	if commitSHA == "" {
		return GitTrackedFiles(ctx, gitDir)
	}
	command := NewGitCommand(ctx, "-C", gitDir, "ls-tree", "-r", "-z", "--name-only", commitSHA)
	output, err := command.Output()
	if err != nil {
		return nil, false
	}
	return parseGitTrackedPaths(output), true
}

func parseGitTrackedPaths(output []byte) map[string]struct{} {
	tracked := make(map[string]struct{})
	for _, rel := range strings.Split(string(output), "\x00") {
		if rel == "" {
			continue
		}
		tracked[filepath.ToSlash(rel)] = struct{}{}
	}
	return tracked
}

// HasGitDirMarker reports whether dir contains a .git directory, file, or symlink.
func HasGitDirMarker(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	return info.IsDir() || info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0
}

// CleanWorktreeCommitSHA returns HEAD's full commit SHA iff the repository at
// repoPath has a clean working tree with no untracked files or dirty submodules.
func CleanWorktreeCommitSHA(ctx context.Context, repoPath string) string {
	if !HasGitDirMarker(repoPath) {
		return ""
	}
	command := NewGitCommand(
		ctx,
		"-C", repoPath,
		"status",
		"--porcelain=v2",
		"--branch",
		"--untracked-files=all",
		"--ignore-submodules=none",
		"--",
		".",
	)
	output, err := command.Output()
	if err != nil {
		return ""
	}
	commitSHA := ""
	for _, rawLine := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "# ") {
			return ""
		}
		const branchOIDPrefix = "# branch.oid "
		if !strings.HasPrefix(line, branchOIDPrefix) {
			continue
		}
		if commitSHA != "" {
			return ""
		}
		candidate := strings.TrimSpace(strings.TrimPrefix(line, branchOIDPrefix))
		if len(candidate) != 40 && len(candidate) != 64 {
			return ""
		}
		if _, err := hex.DecodeString(candidate); err != nil {
			return ""
		}
		commitSHA = candidate
	}
	return commitSHA
}

func warnGitTrackedFilesUnavailable(ctx context.Context, logger *slog.Logger, gitDir string) {
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(
		ctx, "git tracked-files resolution unavailable; falling back to pure gitignore filtering",
		log.RepoPath(filepath.Base(gitDir)),
	)
}

func logTrackedFileSkippedByEshuIgnore(
	ctx context.Context,
	logger *slog.Logger,
	source string,
	repoPath string,
	relativePath string,
) {
	if logger == nil {
		logger = slog.Default()
	}
	logger.InfoContext(
		ctx, "tracked file skipped by eshuignore",
		slog.String("source", source),
		log.RepoPath(filepath.Base(repoPath)),
		slog.String("relative_path", relativePath),
	)
}
