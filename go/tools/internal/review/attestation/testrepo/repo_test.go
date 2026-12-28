// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testrepo_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
)

func TestNew(t *testing.T) {
	t.Parallel()

	repo := testrepo.New(t)
	if got := testrepo.RealPath(t, repo.Root); got != repo.Root {
		t.Fatalf("Root = %q, want resolved path %q", repo.Root, got)
	}
	if got := repo.Git(t, "symbolic-ref", "--short", "HEAD"); got != "feat/example" {
		t.Fatalf("branch = %q, want feat/example", got)
	}
	mainSHA := repo.Git(t, "rev-parse", "main")
	originMainSHA := repo.Git(t, "rev-parse", "refs/remotes/origin/main")
	if originMainSHA != mainSHA {
		t.Fatalf("origin/main = %s, want main %s", originMainSHA, mainSHA)
	}
	headSHA := repo.Head(t)
	if len(headSHA) != 40 || headSHA == mainSHA {
		t.Fatalf("Head = %q (main = %q), want 40-char SHA distinct from main", headSHA, mainSHA)
	}
	if got := repo.Git(t, "rev-list", "--count", "main..HEAD"); got != "1" {
		t.Fatalf("commits ahead of main = %q, want 1", got)
	}
	if got := repo.Git(t, "show", "main:product.txt"); got != "base" {
		t.Fatalf("main:product.txt = %q, want base", got)
	}
	if got := repo.Git(t, "show", "HEAD:product.txt"); got != "feature" {
		t.Fatalf("HEAD:product.txt = %q, want feature", got)
	}
	if got := repo.Git(t, "status", "--porcelain"); got != "" {
		t.Fatalf("working tree not clean: %q", got)
	}
	if got := repo.Git(t, "config", "--local", "--get", "gc.auto"); got != "0" {
		t.Fatalf("gc.auto = %q, want 0", got)
	}
	if got := repo.Git(t, "config", "--local", "--get", "maintenance.auto"); got != "false" {
		t.Fatalf("maintenance.auto = %q, want false", got)
	}
}

func TestNewWith(t *testing.T) {
	t.Parallel()

	baseFiles := map[string]string{
		"a.txt":        "alpha\n",
		"nested/b.txt": "beta\n",
	}
	repo := testrepo.NewWith(t, baseFiles)

	for name, want := range baseFiles {
		for _, ref := range []string{"main", "refs/remotes/origin/main", "HEAD"} {
			got := repo.Git(t, "show", ref+":"+name)
			if got != strings.TrimSpace(want) {
				t.Fatalf("%s:%s = %q, want %q", ref, name, got, strings.TrimSpace(want))
			}
		}
	}
	if got := repo.Git(t, "show", "main:product.txt"); got != "base" {
		t.Fatalf("main:product.txt = %q, want base", got)
	}
}

func TestCommitWriteAndWriteFile(t *testing.T) {
	t.Parallel()

	repo := testrepo.New(t)
	before := repo.Head(t)

	repo.Commit(t, "dir/added.txt", "hello\n", "add nested file")
	after := repo.Head(t)
	if after == before {
		t.Fatalf("Head did not advance after Commit: still %s", after)
	}
	if got := repo.Git(t, "log", "-1", "--format=%s"); got != "add nested file" {
		t.Fatalf("commit subject = %q, want %q", got, "add nested file")
	}
	if got := repo.Git(t, "show", "HEAD:dir/added.txt"); got != "hello" {
		t.Fatalf("HEAD:dir/added.txt = %q, want hello", got)
	}
	if got := repo.Git(t, "status", "--porcelain"); got != "" {
		t.Fatalf("working tree not clean after Commit: %q", got)
	}

	repo.Write(t, "scratch/note.txt", "untracked\n")
	raw, err := os.ReadFile(filepath.Join(repo.Root, "scratch/note.txt"))
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if string(raw) != "untracked\n" {
		t.Fatalf("written content = %q, want %q", string(raw), "untracked\n")
	}

	standalone := filepath.Join(t.TempDir(), "a", "b", "file.txt")
	testrepo.WriteFile(t, standalone, "payload")
	raw, err = os.ReadFile(standalone)
	if err != nil {
		t.Fatalf("read standalone file: %v", err)
	}
	if string(raw) != "payload" {
		t.Fatalf("standalone content = %q, want payload", string(raw))
	}
}

func TestRealPath(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	target := filepath.Join(base, "real-dir")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	link := filepath.Join(base, "link-dir")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	want := testrepo.RealPath(t, target)
	if got := testrepo.RealPath(t, link); got != want {
		t.Fatalf("RealPath(symlink) = %q, want %q", got, want)
	}
}

func TestCommandAndGitInStripAmbientGitEnv(t *testing.T) {
	repo1 := testrepo.New(t)
	repo2 := testrepo.New(t)
	repo2.Commit(t, "second.txt", "two\n", "second repo commit")

	head1 := repo1.Head(t)
	head2 := repo2.Head(t)
	if head1 == head2 {
		t.Fatalf("expected distinct HEADs, both were %s", head1)
	}

	t.Setenv("GIT_DIR", filepath.Join(repo1.Root, ".git"))
	t.Setenv("GIT_WORK_TREE", repo1.Root)

	if got := testrepo.GitIn(t, repo2.Root, "rev-parse", "HEAD"); got != head2 {
		t.Fatalf("GitIn(repo2) = %s, want %s (ambient GIT_DIR leaked %s)", got, head2, head1)
	}

	cmd := testrepo.Command(repo2.Root, "rev-parse", "HEAD")
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "GIT_DIR=") || strings.HasPrefix(kv, "GIT_WORK_TREE=") {
			t.Fatalf("Command kept ambient env entry %q", kv)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Command(rev-parse HEAD): %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != head2 {
		t.Fatalf("Command output = %s, want %s", got, head2)
	}

	err = testrepo.Command(repo2.Root, "rev-parse", "--verify", "refs/heads/does-not-exist").Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("expected non-zero *exec.ExitError for missing ref, got %v", err)
	}
}

func TestSeedInputs(t *testing.T) {
	t.Parallel()

	repo := testrepo.New(t)
	paths := repo.SeedInputs(t)

	wantPaths, err := attestation.DefaultPaths(repo.Root)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	if paths != wantPaths {
		t.Fatalf("SeedInputs paths = %+v, want %+v", paths, wantPaths)
	}

	wantContents := map[string]string{
		paths.Claims:  "title\x00body\n",
		paths.Packet:  "review packet\n",
		paths.Verdict: "P0=0 P1=0 P2-blocking=0\n",
	}
	for path, want := range wantContents {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if string(raw) != want {
			t.Fatalf("%s = %q, want %q", path, string(raw), want)
		}
	}
}
