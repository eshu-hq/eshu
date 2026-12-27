// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

const gitCommandTimeout = 5 * time.Second

// ResolveWorktreeIdentity derives the canonical git common-dir / worktree
// identity and isolated SQLite database path under ${ESHU_HOME}/local/codegraph/.
func ResolveWorktreeIdentity(worktreeRoot string) (WorktreeIdentity, error) {
	return resolveWorktreeIdentity(worktreeRoot, os.Getenv, os.UserHomeDir, runtime.GOOS)
}

func resolveWorktreeIdentity(
	worktreeRoot string,
	getenv func(string) string,
	userHomeDir func() (string, error),
	goos string,
) (WorktreeIdentity, error) {
	resolvedRoot, err := resolveCanonicalDir(worktreeRoot)
	if err != nil {
		return WorktreeIdentity{}, err
	}

	homeDir, err := eshulocal.ResolveHomeDir(getenv, userHomeDir, goos)
	if err != nil {
		return WorktreeIdentity{}, fmt.Errorf("resolve eshu home dir: %w", err)
	}

	commonDir := resolveGitCommonDir(resolvedRoot)

	normCommon, err := normalizePathForHash(commonDir)
	if err != nil {
		return WorktreeIdentity{}, fmt.Errorf("normalize common dir %q: %w", commonDir, err)
	}
	normRoot, err := normalizePathForHash(resolvedRoot)
	if err != nil {
		return WorktreeIdentity{}, fmt.Errorf("normalize worktree root %q: %w", resolvedRoot, err)
	}

	commonSum := sha256.Sum256([]byte(normCommon))
	commonDirID := hex.EncodeToString(commonSum[:20])

	worktreeSum := sha256.Sum256([]byte(normCommon + "\x00" + normRoot))
	worktreeID := hex.EncodeToString(worktreeSum[:20])

	dbPath := filepath.Join(homeDir, "local", "codegraph", commonDirID, worktreeID, "graph.sqlite")

	return WorktreeIdentity{
		CommonDir:    commonDir,
		WorktreeRoot: resolvedRoot,
		CommonDirID:  commonDirID,
		WorktreeID:   worktreeID,
		DBPath:       dbPath,
	}, nil
}

func resolveGitCommonDir(worktreeRoot string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitCommandTimeout)
	defer cancel()

	out, err := runGitCommand(ctx, worktreeRoot, "rev-parse", "--git-common-dir")
	if err != nil || out == "" {
		return worktreeRoot
	}

	candidate := out
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(worktreeRoot, candidate)
	}
	candidate = filepath.Clean(candidate)

	if resolved, evalErr := filepath.EvalSymlinks(candidate); evalErr == nil {
		return resolved
	}
	return candidate
}

func currentGitHeadSHA(ctx context.Context, worktreeRoot string) string {
	if strings.TrimSpace(worktreeRoot) == "" {
		return ""
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCommandTimeout)
	defer cancel()

	out, err := runGitCommand(cmdCtx, worktreeRoot, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return out
}

func runGitCommand(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := append([]string{"-C", dir}, args...)
	// #nosec G204 -- invokes fixed git binary with -C dir and internal rev-parse arguments.
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = cleanGitEnv(os.Environ())

	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func cleanGitEnv(env []string) []string {
	stripped := map[string]struct{}{
		"GIT_DIR":                          {},
		"GIT_WORK_TREE":                    {},
		"GIT_COMMON_DIR":                   {},
		"GIT_INDEX_FILE":                   {},
		"GIT_OBJECT_DIRECTORY":             {},
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
		"GIT_NAMESPACE":                    {},
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, drop := stripped[key]; drop {
				continue
			}
		}
		out = append(out, entry)
	}
	return out
}

func resolveCanonicalDir(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		trimmed = "."
	}

	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path %q: %w", path, err)
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return "", fmt.Errorf("stat %q: %w", absPath, err)
	}
	if !info.IsDir() {
		absPath = filepath.Dir(absPath)
	}

	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", fmt.Errorf("eval symlinks %q: %w", absPath, err)
	}
	return filepath.Clean(resolved), nil
}

func normalizePathForHash(path string) (string, error) {
	cleaned := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = resolved
	}
	slashed := filepath.ToSlash(cleaned)

	caseInsensitive, err := isCaseInsensitiveFS(cleaned)
	if err != nil {
		return "", err
	}
	if caseInsensitive {
		slashed = strings.ToLower(slashed)
	}
	return slashed, nil
}

func isCaseInsensitiveFS(path string) (bool, error) {
	probeDir, err := nearestExistingDir(path)
	if err != nil {
		return runtime.GOOS == "windows", nil
	}
	resolved, err := filepath.EvalSymlinks(probeDir)
	if err == nil {
		probeDir = resolved
	}

	volume := filepath.VolumeName(probeDir)
	trimmed := strings.TrimPrefix(probeDir, volume)
	trimmed = strings.TrimPrefix(trimmed, string(filepath.Separator))
	if trimmed == "" {
		return runtime.GOOS == "windows", nil
	}

	parts := strings.Split(trimmed, string(filepath.Separator))
	if volume != "" {
		parts = append([]string{volume}, parts...)
	}

	origInfo, err := os.Stat(probeDir)
	if err != nil {
		return false, fmt.Errorf("stat %q: %w", probeDir, err)
	}

	for i := len(parts) - 1; i >= 0; i-- {
		alt, ok := flipFirstASCIIAlpha(parts[i])
		if !ok {
			continue
		}
		altParts := append([]string(nil), parts...)
		altParts[i] = alt
		altPath := joinOSPath(altParts)

		altInfo, altErr := os.Stat(altPath)
		if altErr != nil {
			if os.IsNotExist(altErr) {
				return false, nil
			}
			return false, fmt.Errorf("stat alternate path %q: %w", altPath, altErr)
		}
		return os.SameFile(origInfo, altInfo), nil
	}

	return runtime.GOOS == "windows", nil
}

func flipFirstASCIIAlpha(s string) (string, bool) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			return s[:i] + string(c-'a'+'A') + s[i+1:], true
		}
		if c >= 'A' && c <= 'Z' {
			return s[:i] + string(c-'A'+'a') + s[i+1:], true
		}
	}
	return "", false
}

func joinOSPath(parts []string) string {
	if len(parts) == 0 {
		return string(filepath.Separator)
	}
	if strings.HasSuffix(parts[0], ":") {
		if len(parts) == 1 {
			return parts[0] + string(filepath.Separator)
		}
		return filepath.Join(parts[0]+string(filepath.Separator), filepath.Join(parts[1:]...))
	}
	return string(filepath.Separator) + filepath.Join(parts...)
}

func nearestExistingDir(dir string) (string, error) {
	current := filepath.Clean(dir)
	if current == "" {
		current = "."
	}
	abs, err := filepath.Abs(current)
	if err != nil {
		return "", fmt.Errorf("resolve directory %q: %w", dir, err)
	}

	cur := abs
	for {
		info, statErr := os.Stat(cur)
		if statErr == nil {
			if info.IsDir() {
				return cur, nil
			}
			return filepath.Dir(cur), nil
		}
		if !os.IsNotExist(statErr) {
			return "", fmt.Errorf("stat directory %q: %w", cur, statErr)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur, nil
		}
		cur = parent
	}
}
