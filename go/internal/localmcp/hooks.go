// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const gitHooksCmdTimeout = 10 * time.Second

func stripHookGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
			continue
		default:
			out = append(out, kv)
		}
	}
	return out
}

// Fenced markers bracketing Eshu's managed snippet inside git hook files.
const (
	HookFenceBegin = "# BEGIN ESHU LOCAL CODEGRAPH"
	HookFenceEnd   = "# END ESHU LOCAL CODEGRAPH"

	defaultHookShebang = "#!/usr/bin/env sh"
)

var managedGitHooks = []string{"post-commit", "post-checkout"}

// HookOptions configures git hook installation.
type HookOptions struct {
	DryRun bool
	Sync   bool
	Binary string
}

// HookFileResult reports the outcome for a single git hook file.
type HookFileResult struct {
	Hook   string `json:"hook"`
	Path   string `json:"path"`
	Action string `json:"action"`
}

// HookInstallResult summarizes an InstallHooks or UninstallHooks operation.
type HookInstallResult struct {
	WorktreeRoot string           `json:"worktree_root"`
	HooksDir     string           `json:"hooks_dir"`
	DryRun       bool             `json:"dry_run"`
	Hooks        []HookFileResult `json:"hooks"`
}

// ResolveGitHooksDir resolves the git hooks directory for worktreeRoot via
// `git -C <worktreeRoot> rev-parse --git-path hooks`.
func ResolveGitHooksDir(worktreeRoot string) (string, error) {
	root, err := normalizeWorktreeRoot(worktreeRoot)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitHooksCmdTimeout)
	defer cancel()

	// #nosec G204 -- invokes fixed git binary with -C root and literal rev-parse arguments.
	cmd := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--git-path", "hooks")
	cmd.Env = stripHookGitEnv(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", fmt.Errorf("resolve git hooks dir for %s (%s): %w", root, detail, err)
		}
		return "", fmt.Errorf("resolve git hooks dir for %s: %w", root, err)
	}
	hooksPath := strings.TrimSpace(stdout.String())
	if hooksPath == "" {
		return "", fmt.Errorf("git rev-parse --git-path hooks returned empty path for %s", root)
	}
	if !filepath.IsAbs(hooksPath) {
		hooksPath = filepath.Join(root, hooksPath)
	}
	return filepath.Clean(hooksPath), nil
}

// InstallHooks installs idempotent fenced post-commit and post-checkout hook
// blocks into the resolved git hooks directory for worktreeRoot while
// preserving any pre-existing user hook content.
func InstallHooks(worktreeRoot string, opts HookOptions) (HookInstallResult, error) {
	root, err := normalizeWorktreeRoot(worktreeRoot)
	if err != nil {
		return HookInstallResult{}, err
	}
	hooksDir, err := ResolveGitHooksDir(root)
	if err != nil {
		return HookInstallResult{}, err
	}

	if strings.ContainsAny(opts.Binary, "\r\n\x00") {
		return HookInstallResult{}, fmt.Errorf("invalid --binary value: control characters are not permitted")
	}

	block := renderHookBlock(opts)
	result := HookInstallResult{
		WorktreeRoot: root,
		HooksDir:     hooksDir,
		DryRun:       opts.DryRun,
		Hooks:        make([]HookFileResult, 0, len(managedGitHooks)),
	}

	if !opts.DryRun {
		if err := os.MkdirAll(hooksDir, 0o750); err != nil {
			return HookInstallResult{}, fmt.Errorf("create git hooks dir %s: %w", hooksDir, err)
		}
	}

	for _, name := range managedGitHooks {
		hookPath := filepath.Join(hooksDir, name)
		action, err := installSingleHook(hookPath, block, opts.DryRun)
		if err != nil {
			return HookInstallResult{}, err
		}
		result.Hooks = append(result.Hooks, HookFileResult{
			Hook:   name,
			Path:   hookPath,
			Action: action,
		})
	}
	return result, nil
}

// UninstallHooks removes Eshu's fenced block from post-commit and
// post-checkout hooks while preserving any user-authored hook content.
func UninstallHooks(worktreeRoot string, dryRun bool) (HookInstallResult, error) {
	root, err := normalizeWorktreeRoot(worktreeRoot)
	if err != nil {
		return HookInstallResult{}, err
	}
	hooksDir, err := ResolveGitHooksDir(root)
	if err != nil {
		return HookInstallResult{}, err
	}

	result := HookInstallResult{
		WorktreeRoot: root,
		HooksDir:     hooksDir,
		DryRun:       dryRun,
		Hooks:        make([]HookFileResult, 0, len(managedGitHooks)),
	}

	for _, name := range managedGitHooks {
		hookPath := filepath.Join(hooksDir, name)
		action, err := uninstallSingleHook(hookPath, dryRun)
		if err != nil {
			return HookInstallResult{}, err
		}
		result.Hooks = append(result.Hooks, HookFileResult{
			Hook:   name,
			Path:   hookPath,
			Action: action,
		})
	}
	return result, nil
}

func normalizeWorktreeRoot(worktreeRoot string) (string, error) {
	target := strings.TrimSpace(worktreeRoot)
	if target == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolve working directory: %w", err)
		}
		target = wd
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("resolve absolute worktree root %s: %w", target, err)
	}
	return filepath.Clean(abs), nil
}

func renderHookBlock(opts HookOptions) string {
	binary := strings.TrimSpace(opts.Binary)
	if binary == "" {
		binary = "eshu"
	} else {
		binary = shellQuoteToken(binary)
	}
	cmdLine := fmt.Sprintf(`%s local index --quiet --worktree "$(git rev-parse --show-toplevel)"`, binary)
	if opts.Sync {
		cmdLine += " >/dev/null 2>&1 || true"
	} else {
		cmdLine = "(" + cmdLine + " >/dev/null 2>&1 &)"
	}
	return HookFenceBegin + "\n" + cmdLine + "\n" + HookFenceEnd
}

func shellQuoteToken(token string) string {
	if token == "" {
		return "''"
	}
	safe := true
	for _, r := range token {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '/' || r == '.' || r == '_' || r == '-' {
			continue
		}
		safe = false
		break
	}
	if safe {
		return token
	}
	return "'" + strings.ReplaceAll(token, "'", `'\''`) + "'"
}

func installSingleHook(hookPath, block string, dryRun bool) (string, error) {
	// #nosec G304 -- hookPath joins git rev-parse hooks dir with constant managed hook name.
	raw, err := os.ReadFile(hookPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read git hook %s: %w", hookPath, err)
	}
	existed := err == nil

	var updated string
	var action string
	if !existed {
		updated = defaultHookShebang + "\n\n" + block + "\n"
		action = "installed"
		if dryRun {
			return "would_install", nil
		}
	} else {
		existing := string(raw)
		next, replaced, hasFence := upsertFencedBlock(existing, block)
		if hasFence && next == existing {
			if !dryRun {
				// #nosec G302 -- git hook script requires executable permission bit.
				if chmodErr := os.Chmod(hookPath, 0o755); chmodErr != nil {
					return "", fmt.Errorf("chmod git hook %s: %w", hookPath, chmodErr)
				}
			}
			return "unchanged", nil
		}
		updated = next
		if replaced {
			action = "updated"
			if dryRun {
				return "would_update", nil
			}
		} else {
			action = "installed"
			if dryRun {
				return "would_install", nil
			}
		}
	}

	// #nosec G306,G703 -- hookPath is git hooks dir + constant hook name and requires 0755 execute permission.
	if err := os.WriteFile(hookPath, []byte(updated), 0o755); err != nil {
		return "", fmt.Errorf("write git hook %s: %w", hookPath, err)
	}
	// #nosec G302 -- git hook script requires executable permission bit.
	if err := os.Chmod(hookPath, 0o755); err != nil {
		return "", fmt.Errorf("chmod git hook %s: %w", hookPath, err)
	}
	return action, nil
}

func uninstallSingleHook(hookPath string, dryRun bool) (string, error) {
	// #nosec G304 -- hookPath joins git rev-parse hooks dir with constant managed hook name.
	raw, err := os.ReadFile(hookPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "skipped", nil
		}
		return "", fmt.Errorf("read git hook %s: %w", hookPath, err)
	}

	remaining, found := removeFencedBlock(string(raw))
	if !found {
		return "skipped", nil
	}
	if dryRun {
		return "would_remove", nil
	}

	trimmed := strings.TrimSpace(remaining)
	if trimmed == "" || trimmed == defaultHookShebang {
		if err := os.Remove(hookPath); err != nil {
			return "", fmt.Errorf("remove empty git hook %s: %w", hookPath, err)
		}
		return "removed", nil
	}

	// #nosec G306,G703 -- hookPath is git hooks dir + constant hook name and requires 0755 execute permission.
	if err := os.WriteFile(hookPath, []byte(remaining), 0o755); err != nil {
		return "", fmt.Errorf("rewrite git hook %s: %w", hookPath, err)
	}
	return "removed", nil
}

func upsertFencedBlock(existing, block string) (string, bool, bool) {
	startIdx := strings.Index(existing, HookFenceBegin)
	if startIdx >= 0 {
		endRel := strings.Index(existing[startIdx:], HookFenceEnd)
		if endRel >= 0 {
			endIdx := startIdx + endRel + len(HookFenceEnd)
			updated := existing[:startIdx] + block + existing[endIdx:]
			return updated, true, true
		}
	}

	var b strings.Builder
	b.WriteString(existing)
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n") {
		b.WriteByte('\n')
	}
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n\n") {
		b.WriteByte('\n')
	}
	b.WriteString(block)
	b.WriteByte('\n')
	return b.String(), false, false
}

func removeFencedBlock(existing string) (string, bool) {
	startIdx := strings.Index(existing, HookFenceBegin)
	if startIdx < 0 {
		return existing, false
	}
	endRel := strings.Index(existing[startIdx:], HookFenceEnd)
	if endRel < 0 {
		return existing, false
	}
	endIdx := startIdx + endRel + len(HookFenceEnd)
	if endIdx < len(existing) && existing[endIdx] == '\n' {
		endIdx++
	}

	prefix := strings.TrimRight(existing[:startIdx], "\n")
	suffix := strings.TrimLeft(existing[endIdx:], "\n")
	if prefix == "" && suffix == "" {
		return "", true
	}
	if prefix == "" {
		return suffix, true
	}
	if suffix == "" {
		return prefix + "\n", true
	}
	return prefix + "\n\n" + suffix, true
}
