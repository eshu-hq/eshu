// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package corpus

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	deterministicGitName  = "Eshu E2E Runner"
	deterministicGitEmail = "e2e@eshu.local"
	deterministicGitDate  = "2026-08-04T12:00:00Z"
)

// repoFixtureSpec describes one curated repository staged from an in-repo
// ecosystem fixture tree into a deterministic local Git repository.
type repoFixtureSpec struct {
	Name          string
	SourceRelPath string
	WithSubmodule bool
	WithTags      bool
}

// defaultRepoFixtures is the curated multi-language, infrastructure, and
// cross-repository fixture set staged for end-to-end verification.
var defaultRepoFixtures = []repoFixtureSpec{
	{Name: "api-svc", SourceRelPath: "tests/fixtures/ecosystems/api-svc"},
	{Name: "cloudformation_comprehensive", SourceRelPath: "tests/fixtures/ecosystems/cloudformation_comprehensive"},
	{Name: "container-base-lineage", SourceRelPath: "tests/fixtures/ecosystems/container-base-lineage"},
	{Name: "deployable-config", SourceRelPath: "tests/fixtures/ecosystems/deployable-config", WithSubmodule: true, WithTags: true},
	{Name: "deployable-source", SourceRelPath: "tests/fixtures/ecosystems/deployable-source"},
	{Name: "go_comprehensive", SourceRelPath: "tests/fixtures/ecosystems/go_comprehensive"},
	{Name: "helm_argocd_platform", SourceRelPath: "tests/fixtures/ecosystems/helm_argocd_platform"},
	{Name: "javascript_comprehensive", SourceRelPath: "tests/fixtures/ecosystems/javascript_comprehensive"},
	{Name: "kubernetes_comprehensive", SourceRelPath: "tests/fixtures/ecosystems/kubernetes_comprehensive"},
	{Name: "lib-common", SourceRelPath: "tests/fixtures/ecosystems/lib-common"},
	{Name: "orders-api", SourceRelPath: "tests/fixtures/ecosystems/orders-api"},
	{Name: "python_comprehensive", SourceRelPath: "tests/fixtures/ecosystems/python_comprehensive"},
	{Name: "sql_comprehensive", SourceRelPath: "tests/fixtures/ecosystems/sql_comprehensive"},
	{Name: "terraform_comprehensive", SourceRelPath: "tests/fixtures/ecosystems/terraform_comprehensive"},
}

// gitEnvStrip lists environment variables stripped from every fixture Git
// invocation so developer configuration cannot alter staged trees or hashes.
var gitEnvStrip = map[string]struct{}{
	"GIT_CONFIG_COUNT":                 {},
	"GIT_CONFIG_PARAMETERS":            {},
	"GIT_DIR":                          {},
	"GIT_WORK_TREE":                    {},
	"GIT_INDEX_FILE":                   {},
	"GIT_COMMON_DIR":                   {},
	"GIT_OBJECT_DIRECTORY":             {},
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
	"GIT_DEFAULT_HASH":                 {},
	"GIT_TEMPLATE_DIR":                 {},
	"GIT_ATTR_SOURCE":                  {},
	"GIT_NAMESPACE":                    {},
	"GIT_CEILING_DIRECTORIES":          {},
	"GIT_AUTHOR_NAME":                  {},
	"GIT_AUTHOR_EMAIL":                 {},
	"GIT_AUTHOR_DATE":                  {},
	"GIT_COMMITTER_NAME":               {},
	"GIT_COMMITTER_EMAIL":              {},
	"GIT_COMMITTER_DATE":               {},
}

// SanitizedGitEnv returns an environment slice isolated from developer Git
// configuration and Trace2 hooks.
func SanitizedGitEnv(extra ...string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+len(extra)+5)
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if _, drop := gitEnvStrip[key]; drop {
			continue
		}
		if strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_TRACE2_EVENT=0",
		"GIT_TRACE2_PERF=0",
	)
	out = append(out, extra...)
	return out
}

func runSanitizedGit(dir string, extraEnv []string, args ...string) (string, error) {
	fullArgs := append([]string{"-c", "core.attributesFile=/dev/null"}, args...)
	// #nosec G204 -- fixed git binary with program-constructed arguments.
	cmd := exec.Command("git", fullArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = SanitizedGitEnv(extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s in %q: %w (stderr: %s)", strings.Join(args, " "), dir, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// hashFixtureTree computes a deterministic SHA-256 digest and file count over
// a repository fixture directory, skipping .git metadata and repository-ignored
// paths.
func hashFixtureTree(repoRoot string, spec repoFixtureSpec) (string, int, error) {
	srcDir := filepath.Join(repoRoot, filepath.FromSlash(spec.SourceRelPath))
	info, err := os.Stat(srcDir)
	if err != nil {
		return "", 0, fmt.Errorf("corpus: stat fixture %q (%s): %w", spec.Name, srcDir, err)
	}
	if !info.IsDir() {
		return "", 0, fmt.Errorf("corpus: fixture %q (%s) is not a directory", spec.Name, srcDir)
	}

	ignored, err := listIgnoredPaths(repoRoot, spec.SourceRelPath)
	if err != nil {
		return "", 0, err
	}

	files, err := collectTreeFiles(srcDir, ignored)
	if err != nil {
		return "", 0, fmt.Errorf("corpus: walk fixture %q: %w", spec.Name, err)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "fixture:%s\nwith_submodule:%t\nwith_tags:%t\n", spec.Name, spec.WithSubmodule, spec.WithTags)
	for _, rel := range files {
		fullPath := filepath.Join(srcDir, filepath.FromSlash(rel))
		// #nosec G304 -- path derived from walking a repo-owned fixture directory.
		data, err := os.ReadFile(fullPath)
		if err != nil {
			return "", 0, fmt.Errorf("corpus: read fixture file %s/%s: %w", spec.Name, rel, err)
		}
		fileHash := sha256Hex(data)
		_, _ = fmt.Fprintf(h, "file:%s:%d:%s\n", rel, len(data), fileHash)
	}
	return hex.EncodeToString(h.Sum(nil)), len(files), nil
}

func listIgnoredPaths(repoRoot, srcRel string) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	if _, err := os.Stat(filepath.Join(repoRoot, ".git")); err != nil {
		return out, nil
	}
	cmdArgs := []string{"-c", "core.excludesfile=/dev/null", "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--", srcRel}
	raw, err := runSanitizedGit(repoRoot, nil, cmdArgs...)
	if err != nil {
		return nil, fmt.Errorf("corpus: list ignored paths for %q: %w", srcRel, err)
	}
	prefix := strings.TrimSuffix(filepath.ToSlash(srcRel), "/") + "/"
	for _, item := range strings.Split(raw, "\x00") {
		if item == "" {
			continue
		}
		rel := strings.TrimPrefix(filepath.ToSlash(item), prefix)
		if rel != item && rel != "" {
			out[rel] = struct{}{}
		}
	}
	return out, nil
}

func collectTreeFiles(root string, ignored map[string]struct{}) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("corpus: relative path for %q: %w", path, err)
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if _, skip := ignored[relSlash]; skip {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		files = append(files, relSlash)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("corpus: walk directory %q: %w", root, err)
	}
	sort.Strings(files)
	return files, nil
}

// stageGitFixture copies spec from repoRoot into destDir and initializes a
// deterministic local Git repository, returning the committed HEAD SHA.
func stageGitFixture(repoRoot string, spec repoFixtureSpec, destDir string) (string, error) {
	srcDir := filepath.Join(repoRoot, filepath.FromSlash(spec.SourceRelPath))
	ignored, err := listIgnoredPaths(repoRoot, spec.SourceRelPath)
	if err != nil {
		return "", err
	}
	files, err := collectTreeFiles(srcDir, ignored)
	if err != nil {
		return "", fmt.Errorf("corpus: enumerate files for %q: %w", spec.Name, err)
	}
	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return "", fmt.Errorf("corpus: create stage dir %q: %w", destDir, err)
	}
	for _, rel := range files {
		srcPath := filepath.Join(srcDir, filepath.FromSlash(rel))
		dstPath := filepath.Join(destDir, filepath.FromSlash(rel))
		if err := copyFile(srcPath, dstPath); err != nil {
			return "", fmt.Errorf("corpus: copy %s/%s: %w", spec.Name, rel, err)
		}
	}

	if _, err := runSanitizedGit(destDir, nil, "-c", "init.defaultBranch=main", "-c", "init.templateDir=", "init", "--object-format=sha1"); err != nil {
		return "", err
	}
	configPairs := [][2]string{
		{"user.name", deterministicGitName},
		{"user.email", deterministicGitEmail},
		{"commit.gpgsign", "false"},
		{"core.autocrlf", "false"},
		{"core.excludesfile", "/dev/null"},
		{"core.hooksPath", "/dev/null"},
		{"i18n.commitEncoding", "utf-8"},
		{"tag.gpgSign", "false"},
	}
	for _, kv := range configPairs {
		if _, err := runSanitizedGit(destDir, nil, "config", kv[0], kv[1]); err != nil {
			return "", err
		}
	}

	if spec.WithSubmodule {
		gitmodules := "[submodule \"vendor/deployable-source\"]\n\tpath = vendor/deployable-source\n\turl = https://github.com/acme/deployable-source.git\n"
		// #nosec G306 -- non-secret test fixture file.
		if err := os.WriteFile(filepath.Join(destDir, ".gitmodules"), []byte(gitmodules), 0o644); err != nil {
			return "", fmt.Errorf("corpus: write .gitmodules for %q: %w", spec.Name, err)
		}
	}

	if _, err := runSanitizedGit(destDir, nil, "add", "-A"); err != nil {
		return "", err
	}
	if spec.WithSubmodule {
		if _, err := runSanitizedGit(destDir, nil, "update-index", "--add", "--cacheinfo",
			"160000,5420542054205420542054205420542054205420,vendor/deployable-source"); err != nil {
			return "", err
		}
	}

	commitEnv := []string{
		"GIT_AUTHOR_NAME=" + deterministicGitName,
		"GIT_AUTHOR_EMAIL=" + deterministicGitEmail,
		"GIT_COMMITTER_NAME=" + deterministicGitName,
		"GIT_COMMITTER_EMAIL=" + deterministicGitEmail,
		"GIT_AUTHOR_DATE=" + deterministicGitDate,
		"GIT_COMMITTER_DATE=" + deterministicGitDate,
	}
	if _, err := runSanitizedGit(destDir, commitEnv, "commit", "-m", "initial e2e fixture"); err != nil {
		return "", err
	}
	if spec.WithTags {
		if _, err := runSanitizedGit(destDir, commitEnv, "tag", "-a", "v1.0.0-annotated", "-m", "annotated tag", "HEAD"); err != nil {
			return "", err
		}
		if _, err := runSanitizedGit(destDir, commitEnv, "tag", "lightweight", "HEAD"); err != nil {
			return "", err
		}
	}
	headSHA, err := runSanitizedGit(destDir, nil, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return headSHA, nil
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return fmt.Errorf("corpus: mkdir for %q: %w", dst, err)
	}
	// #nosec G304 -- internal fixture staging path.
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("corpus: open %q: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("corpus: stat %q: %w", src, err)
	}
	// #nosec G304 -- internal fixture staging destination.
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("corpus: create %q: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("corpus: copy %q to %q: %w", src, dst, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("corpus: close %q: %w", dst, err)
	}
	return nil
}
