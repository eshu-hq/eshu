// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// resolveRepoRoot picks the repository root from the explicit flag, the
// ESHU_TELEMETRY_COVERAGE_REPO_ROOT env var, or by locating the checkout root
// safely even when git hooks export GIT_DIR.
func resolveRepoRoot(explicit, envRoot string) (string, error) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", fmt.Errorf("resolve --repo-root %q: %w", explicit, err)
		}
		return abs, nil
	}
	if envRoot != "" {
		abs, err := filepath.Abs(envRoot)
		if err != nil {
			return "", fmt.Errorf("resolve ESHU_TELEMETRY_COVERAGE_REPO_ROOT %q: %w", envRoot, err)
		}
		return abs, nil
	}
	// Walk up from cwd looking for the coverage doc or go/go.mod so hooks that
	// export GIT_DIR resolve the worktree root instead of <repo>/scripts.
	if wd, err := os.Getwd(); err == nil {
		dir := wd
		for {
			if fileExists(filepath.Join(dir, coverageIndexTarget)) || fileExists(filepath.Join(dir, "go", "go.mod")) {
				return dir, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	out, err := gitOutput("", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("resolve repository root: %w", err)
	}
	return strings.TrimSpace(out), nil
}

func gitCmd(repoRoot string, args ...string) *exec.Cmd {
	fullArgs := args
	if repoRoot != "" {
		fullArgs = append([]string{"-C", repoRoot}, args...)
	}
	// #nosec G204 -- executable is literal "git"; args are internal subcommands and operator-supplied refs/paths.
	cmd := exec.Command("git", fullArgs...)
	// When an explicit repoRoot is targeted, strip GIT_DIR / GIT_WORK_TREE so a
	// hook's ambient GIT_DIR never redirects -C <repoRoot> to another checkout.
	if repoRoot != "" {
		cmd.Env = filterEnv(os.Environ(),
			"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR",
		)
	}
	return cmd
}

func filterEnv(env []string, drop ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		matched := false
		for _, k := range drop {
			if strings.HasPrefix(kv, k+"=") {
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, kv)
		}
	}
	return out
}

func gitOutput(repoRoot string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := gitCmd(repoRoot, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func gitSuccess(repoRoot string, args ...string) bool {
	cmd := gitCmd(repoRoot, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run() == nil
}

// mergeRefParent returns the first parent of a pull_request merge commit HEAD
// when HEAD has two parents and parent 1 is present locally (#10248).
func mergeRefParent(repoRoot, eventName string) string {
	if eventName != "pull_request" {
		return ""
	}
	line, err := gitOutput(repoRoot, "rev-list", "--parents", "-n", "1", "HEAD")
	if err != nil {
		return ""
	}
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return ""
	}
	if !gitSuccess(repoRoot, "cat-file", "-e", fields[1]+"^{commit}") {
		return ""
	}
	return fields[1]
}

// fetchBase fetches a base refspec without shallowing a complete checkout (#8048, #8078).
func fetchBase(repoRoot, refspec string) {
	shallowOut, err := gitOutput(repoRoot, "rev-parse", "--is-shallow-repository")
	if err == nil && strings.TrimSpace(shallowOut) == "false" {
		_ = gitSuccess(repoRoot, "fetch", "--no-tags", "origin", refspec)
		return
	}
	_ = gitSuccess(repoRoot, "fetch", "--no-tags", "--depth=1", "origin", refspec)
}

type baseResolution struct {
	base    string
	skipAll bool
}

// resolveBase implements ci-gates telemetry-coverage's base-commit resolution order.
func resolveBase(repoRoot, explicitBase, envBase, eventName, githubBaseRef string, stdout io.Writer) baseResolution {
	base := explicitBase
	if base == "" {
		base = envBase
	}
	if base == "" {
		base = mergeRefParent(repoRoot, eventName)
	}
	if base == "" && githubBaseRef != "" {
		originRef := "origin/" + githubBaseRef
		if !gitSuccess(repoRoot, "rev-parse", "--verify", originRef) {
			fetchBase(repoRoot, githubBaseRef+":refs/remotes/origin/"+githubBaseRef)
		}
		if gitSuccess(repoRoot, "rev-parse", "--verify", originRef) {
			base = originRef
		}
	}
	if base == "" {
		switch {
		case gitSuccess(repoRoot, "rev-parse", "--verify", "origin/main"):
			if mb, err := gitOutput(repoRoot, "merge-base", "origin/main", "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
				base = strings.TrimSpace(mb)
			} else {
				base = "origin/main"
			}
		case gitSuccess(repoRoot, "rev-parse", "--verify", "HEAD~1"):
			base = "HEAD~1"
		default:
			_, _ = fmt.Fprintln(stdout, "verify-telemetry-coverage: no base commit available, skipping")
			return baseResolution{skipAll: true}
		}
	}
	if !gitSuccess(repoRoot, "rev-parse", "--verify", base) {
		_, _ = fmt.Fprintf(stdout, "verify-telemetry-coverage: base ref %s is not a valid revision in this repo, skipping stage-diff check\n", base)
		return baseResolution{base: ""}
	}
	return baseResolution{base: base}
}

// addedStageFiles returns sorted repo-relative paths of new pipeline-stage *.go
// files added between base and HEAD (pairing renames with renameLimit=20000).
func addedStageFiles(repoRoot, base string) ([]string, error) {
	if base == "" {
		return nil, nil
	}
	out, err := gitOutput(repoRoot, "-c", "diff.renameLimit=20000", "diff", "--find-renames", "--name-only", "--diff-filter=A", base+"...HEAD")
	if err != nil {
		out, err = gitOutput(repoRoot, "-c", "diff.renameLimit=20000", "diff", "--find-renames", "--name-only", "--diff-filter=A", base, "HEAD")
		if err != nil {
			return nil, fmt.Errorf("git diff added stage files against %s: %w", base, err)
		}
	}
	seen := make(map[string]struct{})
	var stages []string
	for _, line := range strings.Split(out, "\n") {
		file := strings.TrimSpace(line)
		if file == "" || !isNewStageFile(file) {
			continue
		}
		if _, dup := seen[file]; dup {
			continue
		}
		seen[file] = struct{}{}
		stages = append(stages, file)
	}
	sort.Strings(stages)
	return stages, nil
}

// isNewStageFile classifies whether a repo-relative path is a pipeline-stage Go
// source file under a stage-owner directory (matching bash `case` semantics
// where `*` crosses `/`).
func isNewStageFile(file string) bool {
	if !strings.HasSuffix(file, ".go") {
		return false
	}
	if strings.HasSuffix(file, "_test.go") ||
		strings.Contains(file, "/testdata/") ||
		strings.Contains(file, "/vendor/") ||
		strings.HasSuffix(file, "/doc.go") {
		return false
	}
	switch {
	case strings.HasPrefix(file, "go/internal/collector/"):
		return true
	case strings.HasPrefix(file, "go/internal/reducer/"):
		return true
	case strings.HasPrefix(file, "go/internal/projector/"):
		return true
	case strings.HasPrefix(file, "go/internal/correlation/"):
		return true
	case strings.HasPrefix(file, "go/internal/content/shape/"):
		return true
	case strings.HasPrefix(file, "go/cmd/collector-"):
		rest := strings.TrimPrefix(file, "go/cmd/collector-")
		return strings.Contains(rest, "/")
	default:
		return false
	}
}

// trackedFilesForEmission returns git-tracked files under go/, sdk/, and
// examples/ excluding go/internal/telemetry/instruments.go and *_test.go files.
func trackedFilesForEmission(repoRoot string) ([]string, error) {
	cmd := gitCmd(repoRoot, "ls-files", "-z", "--",
		"go", "sdk", "examples",
		":(exclude)"+instrumentsRelPath,
		":(exclude,glob)**/*_test.go",
	)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, nil
	}
	raw := stdout.Bytes()
	if len(raw) == 0 {
		return nil, nil
	}
	parts := bytes.Split(raw, []byte{0})
	files := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		files = append(files, string(p))
	}
	return files, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
