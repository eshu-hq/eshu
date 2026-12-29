// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func addUndocumentedParser(t *testing.T, dir, name string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "go/internal/parser", name+".go"), "package parser\nfunc parse"+name+"() {}\n")
	writeFile(t, filepath.Join(dir, "go/internal/parser", name+"_test.go"), "package parser\nfunc Test"+name+"(t interface{}) {}\n")
}

func runCheckWithEnv(t *testing.T, dir, explicitBase, eventName, baseRef string) (string, string, error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	err := Check(Options{
		RepoRoot:             dir,
		Base:                 explicitBase,
		GitHubEventName:      eventName,
		GitHubBaseRef:        baseRef,
		RelocatedRustSrcRoot: fixtureRelocatedRustSrcRoot(t),
	}, &outBuf, &errBuf)
	return outBuf.String(), errBuf.String(), err
}

func TestBaseResolutionRegressions(t *testing.T) {
	t.Parallel()

	t.Run("merge base catches earlier commit parser without docs", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		initFixtureRepoAt(t, repo)
		fixtureGit(t, repo, "branch", "-M", "main")
		origin := filepath.Join(t.TempDir(), "origin.git")
		fixtureGit(t, "", "clone", "-q", "--bare", repo, origin)
		fixtureGit(t, repo, "remote", "add", "origin", origin)
		fixtureGit(t, repo, "fetch", "-q", "origin")
		fixtureGit(t, repo, "checkout", "-q", "-b", "feature")

		addUndocumentedParser(t, repo, "new_language")
		fixtureAddCommit(t, repo, "branch commit A: parser without docs")
		writeFile(t, filepath.Join(repo, "README.md"), "# readme\n")
		fixtureAddCommit(t, repo, "branch commit B: readme touch")

		_, errOut, err := runCheckWithEnv(t, repo, "", "", "")
		if err == nil {
			t.Fatalf("expected failure for undocumented parser in earlier commit")
		}
		if !strings.Contains(errOut, "parser source changed without language/support docs update") {
			t.Fatalf("unexpected stderr:\n%s", errOut)
		}
	})

	t.Run("merge base clean docs-only branch passes", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		initFixtureRepoAt(t, repo)
		fixtureGit(t, repo, "branch", "-M", "main")
		origin := filepath.Join(t.TempDir(), "origin.git")
		fixtureGit(t, "", "clone", "-q", "--bare", repo, origin)
		fixtureGit(t, repo, "remote", "add", "origin", origin)
		fixtureGit(t, repo, "fetch", "-q", "origin")
		fixtureGit(t, repo, "checkout", "-q", "-b", "feature")

		writeFile(t, filepath.Join(repo, "README.md"), "# docs only\n")
		fixtureAddCommit(t, repo, "branch commit A: docs only")
		writeFile(t, filepath.Join(repo, "README.md"), "# docs only, again\n")
		fixtureAddCommit(t, repo, "branch commit B: docs only")

		_, errOut, err := runCheckWithEnv(t, repo, "", "", "")
		if err != nil {
			t.Fatalf("expected docs-only branch to pass under merge-base window: %v\n%s", err, errOut)
		}
	})

	t.Run("CI shallow clone fetches origin/GITHUB_BASE_REF with destination refspec", func(t *testing.T) {
		t.Parallel()
		origin := t.TempDir()
		initFixtureRepoAt(t, origin)
		fixtureGit(t, origin, "branch", "-M", "main")
		ciRepo := filepath.Join(t.TempDir(), "ci-base")
		fixtureGit(t, "", "clone", "-q", "--depth=1", "file://"+origin, ciRepo)
		fixtureGit(t, ciRepo, "config", "user.email", "test@example.invalid")
		fixtureGit(t, ciRepo, "config", "user.name", "Eshu Test")
		fixtureGit(t, ciRepo, "config", "--unset-all", "remote.origin.fetch")
		fixtureGit(t, ciRepo, "config", "--add", "remote.origin.fetch", "+refs/heads/unrelated-pr-branch:refs/remotes/origin/unrelated-pr-branch")
		fixtureGit(t, ciRepo, "update-ref", "-d", "refs/remotes/origin/main")
		fixtureGit(t, ciRepo, "checkout", "-q", "-b", "feature")

		if gitRun(ciRepo, "rev-parse", "--verify", "origin/main") == nil {
			t.Fatalf("fixture setup invalid: origin/main should not exist before check")
		}

		addUndocumentedParser(t, ciRepo, "new_language")
		fixtureAddCommit(t, ciRepo, "PR commit A: parser without docs")
		writeFile(t, filepath.Join(ciRepo, "README.md"), "# readme\n")
		fixtureAddCommit(t, ciRepo, "PR commit B: readme touch")

		_, errOut, err := runCheckWithEnv(t, ciRepo, "", "", "main")
		if err == nil {
			t.Fatalf("expected CI-shaped gate to fail for commit A")
		}
		if gitRun(ciRepo, "rev-parse", "--verify", "origin/main") != nil {
			t.Fatalf("expected verifier fetch to create origin/main via destination refspec")
		}
		if !strings.Contains(errOut, "parser source changed without language/support docs update") {
			t.Fatalf("failed for wrong reason:\n%s", errOut)
		}
	})

	t.Run("single-commit repo skips diff checks gracefully", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		initFixtureRepoAt(t, repo)
		out, errOut, err := runCheckWithEnv(t, repo, "", "", "")
		if err != nil {
			t.Fatalf("expected single-commit repo to pass: %v\n%s", err, errOut)
		}
		if !strings.Contains(out, "no base commit available, skipping diff checks") {
			t.Fatalf("expected skip notice on stdout, got: %q", out)
		}
	})

	t.Run("invalid explicit base fails closed", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		initFixtureRepoAt(t, repo)
		out, errOut, err := runCheckWithEnv(t, repo, "nonexistent-ref-xyz", "", "")
		if err == nil {
			t.Fatalf("expected invalid explicit base to fail closed, got pass:\n%s", out)
		}
		if !strings.Contains(errOut, "nonexistent-ref-xyz") {
			t.Fatalf("expected diagnostic naming invalid base on stderr, got:\n%s", errOut)
		}
	})
}

func buildShallowMergeRef(t *testing.T, prChange, mainChange string) string {
	t.Helper()
	src := t.TempDir()
	initFixtureRepoAt(t, src)
	fixtureGit(t, src, "branch", "-M", "main")
	base := fixtureGit(t, src, "rev-parse", "HEAD")

	fixtureGit(t, src, "checkout", "-q", "-b", "pr")
	if prChange == "parser" {
		addUndocumentedParser(t, src, "new_language")
	} else {
		writeFile(t, filepath.Join(src, "README.md"), "# pr readme\n")
	}
	fixtureAddCommit(t, src, "pr head")

	fixtureGit(t, src, "checkout", "-q", "main")
	if mainChange == "parser" {
		addUndocumentedParser(t, src, "later_language")
	} else {
		writeAppendFile(t, filepath.Join(src, "docs/public/languages/terraform.md"), "\nMain edited this page after the merge ref was built.\n")
	}
	fixtureAddCommit(t, src, "main moves after the merge ref")

	fixtureGit(t, src, "checkout", "-q", "-b", "mergeref", base)
	fixtureGit(t, src, "merge", "-q", "--no-ff", "-m", "merge ref", "pr")

	clone := filepath.Join(t.TempDir(), "merge-ref-clone")
	fixtureGit(t, "", "clone", "-q", "--depth=2", "--branch", "mergeref", "file://"+src, clone)
	fixtureGit(t, clone, "config", "user.email", "test@example.invalid")
	fixtureGit(t, clone, "config", "user.name", "Eshu Test")
	return clone
}

func TestPullRequestMergeRefParentResolution(t *testing.T) {
	t.Parallel()

	const docsMsg = "parser source changed without language/support docs update"

	t.Run("1-moved-base-adds-no-change-and-1b-explicit-override-wins", func(t *testing.T) {
		t.Parallel()
		repo := buildShallowMergeRef(t, "readme", "parser")
		_, errOut, err := runCheckWithEnv(t, repo, "", "pull_request", "main")
		if err != nil {
			t.Fatalf("case 1: expected pass when moved base added parser, got %v\n%s", err, errOut)
		}

		// 1b: explicit override still wins and exposes the moved base tip.
		fixtureGit(t, repo, "fetch", "-q", "--depth=1", "origin", "main:refs/remotes/origin/main")
		_, errOut, err = runCheckWithEnv(t, repo, "origin/main", "pull_request", "main")
		if err == nil {
			t.Fatalf("case 1b: expected explicit override to fail against moved origin/main")
		}
		if !strings.Contains(errOut, docsMsg) {
			t.Fatalf("case 1b: failed for wrong reason:\n%s", errOut)
		}
	})

	t.Run("2-pr-parser-without-docs-still-fails-when-main-edited-docs", func(t *testing.T) {
		t.Parallel()
		repo := buildShallowMergeRef(t, "parser", "docs")
		_, errOut, err := runCheckWithEnv(t, repo, "", "pull_request", "main")
		if err == nil {
			t.Fatalf("case 2: expected failure for PR undocumented parser")
		}
		if !strings.Contains(errOut, docsMsg) {
			t.Fatalf("case 2: failed for wrong reason:\n%s", errOut)
		}
	})

	t.Run("3-local-merge-and-push-event-still-see-parser", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		initFixtureRepoAt(t, repo)
		fixtureGit(t, repo, "branch", "-M", "main")
		fixtureGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
		fixtureGit(t, repo, "checkout", "-q", "-b", "feature")
		addUndocumentedParser(t, repo, "new_language")
		fixtureAddCommit(t, repo, "feature adds an undocumented parser")
		fixtureGit(t, repo, "checkout", "-q", "main")
		writeFile(t, filepath.Join(repo, "README.md"), "# main readme\n")
		fixtureAddCommit(t, repo, "main moves")
		fixtureGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
		fixtureGit(t, repo, "checkout", "-q", "feature")
		fixtureGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge main into feature", "main")

		for _, ev := range []string{"", "push"} {
			_, errOut, err := runCheckWithEnv(t, repo, "", ev, "")
			if err == nil {
				t.Fatalf("event=%q: expected merge commit to still see undocumented parser", ev)
			}
			if !strings.Contains(errOut, docsMsg) {
				t.Fatalf("event=%q: failed for wrong reason:\n%s", ev, errOut)
			}
		}
	})

	t.Run("3-single-parent-head-on-pull-request-still-sees-parser", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		initFixtureRepoAt(t, repo)
		fixtureGit(t, repo, "branch", "-M", "main")
		fixtureGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
		fixtureGit(t, repo, "checkout", "-q", "-b", "feature")
		addUndocumentedParser(t, repo, "new_language")
		fixtureAddCommit(t, repo, "feature adds an undocumented parser")
		writeFile(t, filepath.Join(repo, "README.md"), "# feature readme\n")
		fixtureAddCommit(t, repo, "feature follow-up")

		_, errOut, err := runCheckWithEnv(t, repo, "", "pull_request", "main")
		if err == nil {
			t.Fatalf("expected single-parent HEAD on pull_request to still see parser")
		}
		if !strings.Contains(errOut, docsMsg) {
			t.Fatalf("failed for wrong reason:\n%s", errOut)
		}
	})
}
