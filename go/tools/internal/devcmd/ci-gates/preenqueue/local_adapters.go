// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

func defaultDeps(getenv func(string) string) Deps {
	ghBin := getenv("GH")
	if ghBin == "" {
		ghBin = "gh"
	}
	gitBin := getenv("GIT")
	if gitBin == "" {
		gitBin = "git"
	}
	gitClient := &execGitClient{bin: gitBin}
	ghClient := &execGHClient{bin: ghBin}
	return Deps{
		GH:       ghClient,
		Git:      gitClient,
		Contexts: &execContextLoader{getenv: getenv},
		Shape:    &execShapeChecker{getenv: getenv, git: gitClient},
		Patterns: &execPatternLoader{},
		Getenv:   getenv,
		RepoRootFn: func(explicit string) (string, error) {
			return defaultResolveRepoRoot(gitBin, explicit)
		},
		PreflightFn: func() error {
			for _, tool := range []string{ghBin, gitBin} {
				if _, err := exec.LookPath(tool); err != nil {
					return fmt.Errorf("pre-enqueue-check: %s is required", tool)
				}
			}
			return nil
		},
	}
}

func defaultResolveRepoRoot(gitBin, explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	// #nosec G204 -- gitBin defaults to "git" or test override GIT.
	out, err := exec.Command(gitBin, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("resolve repo root: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// --- Git exec adapter ---

type execGitClient struct {
	bin string
	dir string
}

func (g *execGitClient) bindDefaultDir(dir string) {
	if g.dir == "" {
		g.dir = dir
	}
}

func stripAmbientGitEnv(env []string) []string {
	drop := [...]string{
		"GIT_DIR=",
		"GIT_WORK_TREE=",
		"GIT_INDEX_FILE=",
		"GIT_OBJECT_DIRECTORY=",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=",
		"GIT_COMMON_DIR=",
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		skip := false
		for _, prefix := range drop {
			if strings.HasPrefix(kv, prefix) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	return out
}

func (g *execGitClient) cmd(args ...string) *exec.Cmd {
	// #nosec G204 -- g.bin is "git" or test override GIT; args are read-only subcommands.
	cmd := exec.Command(g.bin, args...)
	if g.dir != "" {
		cmd.Dir = g.dir
		cmd.Env = stripAmbientGitEnv(os.Environ())
	}
	return cmd
}

func (g *execGitClient) EnsureCommit(remote, sha string) error {
	if g.cmd("cat-file", "-e", sha+"^{commit}").Run() == nil {
		return nil
	}
	if err := g.cmd("fetch", "--quiet", "--no-tags", remote, sha).Run(); err != nil {
		return err
	}
	return g.cmd("cat-file", "-e", sha+"^{commit}").Run()
}

func (g *execGitClient) FetchMain(remote string) error {
	return g.cmd("fetch", "--quiet", "--no-tags", remote, "main").Run()
}

func (g *execGitClient) RevParse(ref string) (string, error) {
	out, err := g.cmd("rev-parse", ref).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (g *execGitClient) MergeBase(a, b string) (string, error) {
	out, err := g.cmd("merge-base", a, b).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (g *execGitClient) MergeTree(base, head string) (string, error) {
	out, err := g.cmd("merge-tree", "--write-tree", "--name-only", base, head).CombinedOutput()
	return string(out), err
}

func (g *execGitClient) RevListCount(rangeSpec string) (int, error) {
	out, err := g.cmd("rev-list", "--count", rangeSpec).Output()
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

func (g *execGitClient) DiffNameOnly(from, to string) ([]string, error) {
	out, err := g.cmd("diff", "--name-only", from, to).Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

func (g *execGitClient) LogMessages(rangeSpec string) ([]CommitMessage, error) {
	out, err := g.cmd("log", "--format=%H%x1f%B%x1e", rangeSpec).Output()
	if err != nil {
		return nil, err
	}
	var commits []CommitMessage
	for _, rec := range strings.Split(string(out), "\x1e") {
		rec = strings.TrimPrefix(rec, "\n")
		if rec == "" {
			continue
		}
		sep := strings.IndexByte(rec, '\x1f')
		if sep < 0 {
			continue
		}
		sha := rec[:sep]
		body := rec[sep+1:]
		subject := body
		if nl := strings.IndexByte(subject, '\n'); nl >= 0 {
			subject = subject[:nl]
		}
		commits = append(commits, CommitMessage{SHA: sha, Subject: subject, Body: body})
	}
	return commits, nil
}

func (g *execGitClient) CommonDir(repoRoot string) (string, error) {
	// #nosec G204 -- g.bin is "git" or test override GIT.
	cmd := exec.Command(g.bin, "-C", repoRoot, "rev-parse", "--git-common-dir")
	if repoRoot != "" {
		cmd.Env = stripAmbientGitEnv(os.Environ())
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// --- Context loader ---

type execContextLoader struct {
	getenv func(string) string
}

func (l *execContextLoader) Load(repoRoot string) ([]string, []string, error) {
	registry := l.getenv("PRE_ENQUEUE_REGISTRY")
	if registry == "" {
		registry = filepath.Join(repoRoot, "specs", "ci-gates.v1.yaml")
	}
	if override := strings.TrimSpace(l.getenv("PRE_ENQUEUE_CI_GATES")); override != "" {
		return loadContextsViaCommand(strings.Fields(override), registry)
	}
	return loadContextsFromRegistry(registry)
}

func loadContextsFromRegistry(registryPath string) ([]string, []string, error) {
	reg, err := cigates.Load(registryPath)
	if err != nil {
		return nil, nil, fmt.Errorf("load registry %s: %w", registryPath, err)
	}
	if errs := reg.ValidateRequiredStatusChecks(); len(errs) > 0 {
		return nil, nil, fmt.Errorf("invalid required status contract: %v", errs)
	}
	var ruleset, manifest []string
	for _, chk := range reg.RequiredStatusChecks {
		manifest = append(manifest, chk.Context)
		if chk.RulesetRequired {
			ruleset = append(ruleset, chk.Context)
		}
	}
	return normalizeContexts(ruleset, manifest)
}

func loadContextsViaCommand(cmdParts []string, registry string) ([]string, []string, error) {
	runCmd := func(extra ...string) ([]string, error) {
		args := append(append([]string{}, cmdParts[1:]...), extra...)
		// #nosec G204 -- operator-configured PRE_ENQUEUE_CI_GATES override.
		out, err := exec.Command(cmdParts[0], args...).Output()
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				return nil, fmt.Errorf("ci-gates %s exited %d", strings.Join(extra, " "), exitErr.ExitCode())
			}
			return nil, err
		}
		var lines []string
		for _, line := range strings.Split(string(out), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
		return lines, nil
	}
	ruleset, err := runCmd("contexts", "--registry", registry, "--ruleset-only")
	if err != nil {
		return nil, nil, err
	}
	manifest, err := runCmd("contexts", "--registry", registry)
	if err != nil {
		return nil, nil, err
	}
	return normalizeContexts(ruleset, manifest)
}

func normalizeContexts(ruleset, manifest []string) ([]string, []string, error) {
	if len(ruleset) == 0 {
		return nil, nil, fmt.Errorf("ci-gates printed no ruleset-required context")
	}
	manifestSet := make(map[string]struct{}, len(manifest))
	for _, m := range manifest {
		manifestSet[m] = struct{}{}
	}
	for _, r := range ruleset {
		if _, ok := manifestSet[r]; !ok {
			manifest = append(manifest, r)
			manifestSet[r] = struct{}{}
		}
	}
	return ruleset, manifest, nil
}

// --- Shape checker ---

type execShapeChecker struct {
	getenv func(string) string
	git    GitClient
}

func (s *execShapeChecker) Resolve(repoRoot string) (string, error) {
	if override := s.getenv("PRE_ENQUEUE_CHECK_SHAPE"); override != "" {
		if isRegularFile(override) {
			return override, nil
		}
		return "", fmt.Errorf("PRE_ENQUEUE_CHECK_SHAPE=%s is not a file", override)
	}
	roots := []string{repoRoot}
	if common, err := s.git.CommonDir(repoRoot); err == nil && common != "" {
		if !filepath.IsAbs(common) {
			common = filepath.Join(repoRoot, common)
		}
		mainRoot := filepath.Clean(filepath.Dir(common))
		if mainRoot != "" && mainRoot != repoRoot {
			roots = append(roots, mainRoot)
		}
	}
	rels := []string{
		".claude/skills/eshu-publish/scripts/check-shape.sh",
		".codex/skills/eshu-publish/scripts/check-shape.sh",
		".agents/skills/eshu-publish/scripts/check-shape.sh",
		".agents/skills/publish/scripts/check-shape.sh",
	}
	for _, root := range roots {
		for _, rel := range rels {
			p := filepath.Join(root, filepath.FromSlash(rel))
			if isRegularFile(p) {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("the publish skill's check-shape.sh is not installed under .claude/skills/eshu-publish or .agents/skills in %s; install the eshu-agent-kit this repo pins (scripts/ci/install-eshu-agent-kit.sh, or the kit's install.sh --repo --aliases) or set PRE_ENQUEUE_CHECK_SHAPE to a check-shape.sh", strings.Join(roots, " "))
}

func (s *execShapeChecker) Run(scriptPath, body string) (string, int, error) {
	tmp, err := os.CreateTemp("", "pre-enqueue-shape-*")
	if err != nil {
		return "", 1, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(body + "\n"); err != nil {
		_ = tmp.Close()
		return "", 1, err
	}
	if err := tmp.Close(); err != nil {
		return "", 1, err
	}
	// #nosec G204 -- scriptPath was validated by Resolve; tmp.Name() is a temp file created here.
	cmd := exec.Command("bash", scriptPath, "--pr", tmp.Name())
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return string(out), exitErr.ExitCode(), nil
	}
	return string(out), 1, err
}

// --- Pattern loader (reads canonical scripts/lib/*-pattern.sh) ---

type execPatternLoader struct{}

func (p *execPatternLoader) LoadPatterns(repoRoot string) (string, string, error) {
	ai, err := evalShellVar(filepath.Join(repoRoot, "scripts", "lib", "common", "ai-attribution-pattern.sh"), "AI_ATTRIBUTION_PATTERN")
	if err != nil {
		return "", "", fmt.Errorf("load AI_ATTRIBUTION_PATTERN: %w", err)
	}
	priv, err := evalShellVar(filepath.Join(repoRoot, "scripts", "lib", "common", "private-identifier-pattern.sh"), "PRIVATE_IDENTIFIER_PATTERN")
	if err != nil {
		return "", "", fmt.Errorf("load PRIVATE_IDENTIFIER_PATTERN: %w", err)
	}
	return ai, priv, nil
}

func evalShellVar(scriptPath, varName string) (string, error) {
	// #nosec G204 -- scriptPath is repo-confined scripts/lib/*-pattern.sh; varName is an internal literal.
	cmd := exec.Command("bash", "-c", fmt.Sprintf(`. "$1" && printf '%%s' "${%s:-}"`, varName), "_", scriptPath)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
