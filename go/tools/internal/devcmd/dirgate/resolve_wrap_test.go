// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func installGitShim(t *testing.T, realGit, scriptBody string) {
	t.Helper()
	binDir := t.TempDir()
	shimPath := filepath.Join(binDir, "git")
	script := fmt.Sprintf("#!/bin/sh\nREAL_GIT=%q\n%s\nexec \"$REAL_GIT\" \"$@\"\n", realGit, scriptBody)
	if err := os.WriteFile(shimPath, []byte(script), 0o755); err != nil { // #nosec G306 -- test executable shim in t.TempDir
		t.Fatalf("WriteFile(git shim) error = %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestResolvePrePushMergeBaseErrors(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git) error = %v", err)
	}

	makeRepo := func(t *testing.T) *scratchRepo {
		t.Helper()
		r := newScratchRepo(t)
		r.write("go/a/a.go", "package a\n")
		r.git("add", ".")
		r.git("commit", "-q", "-m", "base")
		return r
	}

	t.Run("wraps gitError when merge-base fails", func(t *testing.T) {
		r := makeRepo(t)
		installGitShim(t, realGit, `
for arg in "$@"; do
  if [ "$arg" = "merge-tree" ]; then
    exit 1
  fi
  if [ "$arg" = "merge-base" ]; then
    echo "no merge base" >&2
    exit 1
  fi
done
`)
		_, err := resolvePrePush(gitRepo{dir: r.root}, "main")
		if err == nil {
			t.Fatal("resolvePrePush() error = nil, want merge-base error")
		}
		var ge *gitError
		if !errors.As(err, &ge) {
			t.Fatalf("resolvePrePush() error = %v, want wrapped *gitError", err)
		}
	})

	t.Run("empty merge-base without error has clean message without nil", func(t *testing.T) {
		r := makeRepo(t)
		installGitShim(t, realGit, `
for arg in "$@"; do
  if [ "$arg" = "merge-tree" ]; then
    exit 1
  fi
  if [ "$arg" = "merge-base" ]; then
    exit 0
  fi
done
`)
		_, err := resolvePrePush(gitRepo{dir: r.root}, "main")
		if err == nil {
			t.Fatal("resolvePrePush() error = nil, want empty merge-base error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("resolvePrePush() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}

func TestResolvePreCommitMergeBaseErrors(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git) error = %v", err)
	}

	makeRepo := func(t *testing.T) *scratchRepo {
		t.Helper()
		r := newScratchRepo(t)
		r.write("go/a/a.go", "package a\n")
		r.git("add", ".")
		r.git("commit", "-q", "-m", "base")
		return r
	}

	t.Run("wraps gitError when merge-base fails", func(t *testing.T) {
		r := makeRepo(t)
		r.git("checkout", "-q", "--orphan", "unrelated")
		r.git("rm", "-rf", "-q", ".")
		r.write("go/b/b.go", "package b\n")
		r.git("add", ".")
		r.git("commit", "-q", "-m", "orphan")

		_, err := resolvePreCommit(gitRepo{dir: r.root}, "main", []string{"go/b/b.go"})
		if err == nil {
			t.Fatal("resolvePreCommit() error = nil, want merge-base error")
		}
		var ge *gitError
		if !errors.As(err, &ge) {
			t.Fatalf("resolvePreCommit() error = %v, want wrapped *gitError", err)
		}
	})

	t.Run("empty merge-base without error has clean message without nil", func(t *testing.T) {
		r := makeRepo(t)
		installGitShim(t, realGit, `
for arg in "$@"; do
  if [ "$arg" = "merge-base" ]; then
    exit 0
  fi
done
`)
		_, err := resolvePreCommit(gitRepo{dir: r.root}, "main", []string{"go/a/a.go"})
		if err == nil {
			t.Fatal("resolvePreCommit() error = nil, want empty merge-base error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("resolvePreCommit() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}
