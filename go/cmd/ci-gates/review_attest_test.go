// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewAttestCaptureAndVerifyUnchangedInputs(t *testing.T) {
	t.Parallel()
	fixture := newReviewAttestFixture(t)

	fixture.run(t, "capture")
	output := fixture.run(t, "verify")
	if !strings.Contains(output, "PASS: review attestation matches exact inputs") {
		t.Fatalf("verify output = %q", output)
	}
	info, err := os.Stat(fixture.receipt)
	if err != nil {
		t.Fatalf("stat receipt: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("receipt mode = %o, want 600", info.Mode().Perm())
	}
}

func TestReviewAttestRejectsDirtyWorktree(t *testing.T) {
	t.Parallel()
	fixture := newReviewAttestFixture(t)
	fixture.run(t, "capture")
	writeTestFile(t, filepath.Join(fixture.repo, "product.txt"), "dirty\n")

	output, err := fixture.command("verify").CombinedOutput()
	if err == nil || !strings.Contains(string(output), "working tree is not clean") {
		t.Fatalf("verify error = %v, output = %s", err, output)
	}
}

func TestReviewAttestRejectsChangedClaims(t *testing.T) {
	t.Parallel()
	fixture := newReviewAttestFixture(t)
	fixture.run(t, "capture")
	writeTestFile(t, fixture.claims, "changed title\x00changed body\n")

	output, err := fixture.command("verify").CombinedOutput()
	if err == nil || !strings.Contains(string(output), "claims_sha256 changed") {
		t.Fatalf("verify error = %v, output = %s", err, output)
	}
}

func TestReviewAttestRejectsNewHeadCommit(t *testing.T) {
	t.Parallel()
	fixture := newReviewAttestFixture(t)
	fixture.run(t, "capture")
	writeTestFile(t, filepath.Join(fixture.repo, "product.txt"), "second\n")
	fixture.git(t, "add", "product.txt")
	fixture.git(t, "commit", "-m", "second change")

	output, err := fixture.command("verify").CombinedOutput()
	if err == nil || !strings.Contains(string(output), "head_commit changed") {
		t.Fatalf("verify error = %v, output = %s", err, output)
	}
}

func TestReviewAttestIgnoresAmbientRepositoryPointers(t *testing.T) {
	t.Parallel()
	fixture := newReviewAttestFixture(t)
	elsewhere := newReviewAttestFixture(t)
	writeTestFile(t, filepath.Join(elsewhere.repo, "foreign.txt"), "foreign\n")
	elsewhere.git(t, "add", "foreign.txt")
	elsewhere.git(t, "commit", "-m", "foreign head")
	if fixtureHead(t, fixture) == fixtureHead(t, elsewhere) {
		t.Fatal("hostile repositories must have distinct heads")
	}

	cmd := fixture.command("capture")
	cmd.Env = append(repositoryIndependentTestEnv(os.Environ()),
		"GIT_DIR="+filepath.Join(elsewhere.repo, ".git"),
		"GIT_WORK_TREE="+elsewhere.repo,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("review-attest capture with ambient git pointers: %v\n%s", err, output)
	}

	raw, err := os.ReadFile(fixture.receipt)
	if err != nil {
		t.Fatalf("read receipt: %v", err)
	}
	if !strings.Contains(string(raw), fixtureHead(t, fixture)) {
		t.Fatalf("receipt did not bind repo-root checkout under ambient git pointers:\n%s", raw)
	}
}

func TestReviewAttestRejectsMovedLinkedWorktree(t *testing.T) {
	t.Parallel()
	fixture := newReviewAttestFixture(t)
	fixture.git(t, "checkout", "main")
	linked := filepath.Join(filepath.Dir(fixture.repo), "linked")
	moved := filepath.Join(filepath.Dir(fixture.repo), "moved")
	fixture.git(t, "worktree", "add", linked, "feature")
	linkedFixture := fixture
	linkedFixture.repo = linked
	linkedFixture.run(t, "capture")

	fixture.git(t, "worktree", "move", linked, moved)
	linkedFixture.repo = moved
	output, err := linkedFixture.command("verify").CombinedOutput()
	if err == nil || !strings.Contains(string(output), "worktree_sha256 changed") {
		t.Fatalf("verify error = %v, output = %s", err, output)
	}
}

type reviewAttestFixture struct {
	repo    string
	claims  string
	packet  string
	verdict string
	receipt string
	binary  string
}

func newReviewAttestFixture(t *testing.T) reviewAttestFixture {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	fixture := reviewAttestFixture{
		repo:    repo,
		claims:  filepath.Join(root, "claims.bin"),
		packet:  filepath.Join(root, "packet.md"),
		verdict: filepath.Join(root, "verdict.md"),
		receipt: filepath.Join(root, "receipt.json"),
		binary:  buildBinary(t),
	}
	fixture.git(t, "init", "-b", "main")
	fixture.git(t, "config", "user.name", "review-test")
	fixture.git(t, "config", "user.email", "review-test@example.invalid")
	writeTestFile(t, filepath.Join(repo, "product.txt"), "base\n")
	fixture.git(t, "add", "product.txt")
	fixture.git(t, "commit", "-m", "base")
	fixture.git(t, "checkout", "-b", "feature")
	writeTestFile(t, filepath.Join(repo, "product.txt"), "feature\n")
	fixture.git(t, "add", "product.txt")
	fixture.git(t, "commit", "-m", "feature")
	writeTestFile(t, fixture.claims, "title\x00body\n")
	writeTestFile(t, fixture.packet, "review packet\n")
	writeTestFile(t, fixture.verdict, "P0=0 P1=0 P2-blocking=0\n")
	return fixture
}

func (f reviewAttestFixture) command(action string) *exec.Cmd {
	return exec.Command(
		f.binary,
		"review-attest", action,
		"--repo-root", f.repo,
		"--base", "main",
		"--claims-file", f.claims,
		"--review-packet", f.packet,
		"--verdict", f.verdict,
		"--receipt", f.receipt,
	)
}

func (f reviewAttestFixture) run(t *testing.T, action string) string {
	t.Helper()
	output, err := f.command(action).CombinedOutput()
	if err != nil {
		t.Fatalf("review-attest %s: %v\n%s", action, err, output)
	}
	return string(output)
}

func (f reviewAttestFixture) git(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.repo}, args...)...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func repositoryIndependentTestEnv(env []string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "GIT_DIR=") || strings.HasPrefix(entry, "GIT_WORK_TREE=") {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

func fixtureHead(t *testing.T, fixture reviewAttestFixture) string {
	t.Helper()
	cmd := exec.Command("git", "-C", fixture.repo, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("rev-parse fixture HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// defaultsFixture is a repo on a feature branch with origin/main set and the
// three review inputs at their default paths, so every command runs flagless.
type defaultsFixture struct {
	reviewAttestFixture
	dir string
}

func newDefaultsFixture(t *testing.T) defaultsFixture {
	t.Helper()
	fixture := newReviewAttestFixture(t)
	fixture.git(t, "update-ref", "refs/remotes/origin/main", "main")
	gitDir := strings.TrimSpace(fixture.gitOutput(t, "rev-parse", "--path-format=absolute", "--absolute-git-dir"))
	dir := filepath.Join(gitDir, "eshu-review", "feature")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir review dir: %v", err)
	}
	writeTestFile(t, filepath.Join(dir, "claims.md"), "title\x00body\n")
	writeTestFile(t, filepath.Join(dir, "packet.txt"), "review packet\n")
	writeTestFile(t, filepath.Join(dir, "verdict.md"), "P0=0 P1=0 P2-blocking=0\n")
	return defaultsFixture{reviewAttestFixture: fixture, dir: dir}
}

func (f reviewAttestFixture) gitOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", f.repo}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

func (f reviewAttestFixture) flagless(args ...string) *exec.Cmd {
	return exec.Command(f.binary, append([]string{"review-attest"}, append(args, "--repo-root", f.repo)...)...)
}

func TestReviewAttestFlaglessCaptureAndVerifyUseTheDefaultDirectory(t *testing.T) {
	t.Parallel()
	fixture := newDefaultsFixture(t)

	if out, err := fixture.flagless("capture").CombinedOutput(); err != nil {
		t.Fatalf("flagless capture: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(fixture.dir, "receipt.json")); err != nil {
		t.Fatalf("receipt not in the default directory: %v", err)
	}
	out, err := fixture.flagless("verify").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "PASS: review attestation matches exact inputs") {
		t.Fatalf("flagless verify: %v\n%s", err, out)
	}
}

func TestReviewAttestFlaglessCaptureNamesAMissingDefaultInput(t *testing.T) {
	t.Parallel()
	fixture := newDefaultsFixture(t)
	missing := filepath.Join(fixture.dir, "verdict.md")
	if err := os.Remove(missing); err != nil {
		t.Fatalf("remove: %v", err)
	}

	out, err := fixture.flagless("capture").CombinedOutput()
	if err == nil || !strings.Contains(string(out), missing) {
		t.Fatalf("capture error = %v, want output naming %s\n%s", err, missing, out)
	}
	if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
		t.Fatalf("capture must not create the verdict: %v", statErr)
	}
}

func TestReviewAttestFlaglessVerifyReadsBaseFromTheReceipt(t *testing.T) {
	t.Parallel()
	fixture := newDefaultsFixture(t)
	if out, err := fixture.flagless("capture").CombinedOutput(); err != nil {
		t.Fatalf("capture: %v\n%s", err, out)
	}
	fixture.git(t, "checkout", "main")
	writeTestFile(t, filepath.Join(fixture.repo, "other.txt"), "other\n")
	fixture.git(t, "add", "other.txt")
	fixture.git(t, "commit", "-m", "main moves")
	fixture.git(t, "update-ref", "refs/remotes/origin/main", "main")
	fixture.git(t, "checkout", "feature")

	if out, err := fixture.flagless("verify").CombinedOutput(); err != nil {
		t.Fatalf("verify must survive main moving: %v\n%s", err, out)
	}
}

func (f reviewAttestFixture) prePush(stdin string, env ...string) (string, error) {
	cmd := exec.Command(f.binary, "review-attest", "pre-push", "--repo-root", f.repo, "origin", "example.invalid:eshu")
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(repositoryIndependentTestEnv(os.Environ()), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestReviewAttestPrePushRedNoReceiptThenGreenMatching(t *testing.T) {
	t.Parallel()
	fixture := newDefaultsFixture(t)
	head := fixtureHead(t, fixture.reviewAttestFixture)
	line := "refs/heads/feature " + head + " refs/heads/feature " + strings.Repeat("0", 40) + "\n"
	force := "ESHU_REVIEW_ATTEST_FORCE_AGENT=1"

	out, err := fixture.prePush(line, force)
	if err == nil || !strings.Contains(out, "no receipt at") {
		t.Fatalf("no receipt must refuse: %v\n%s", err, out)
	}
	if capOut, capErr := fixture.flagless("capture").CombinedOutput(); capErr != nil {
		t.Fatalf("capture: %v\n%s", capErr, capOut)
	}
	if out, err := fixture.prePush(line, force); err != nil {
		t.Fatalf("matching receipt must pass: %v\n%s", err, out)
	}
	writeTestFile(t, filepath.Join(fixture.dir, "verdict.md"), "edited\n")
	if out, err := fixture.prePush(line, force); err == nil || !strings.Contains(out, "verdict_sha256 changed") {
		t.Fatalf("stale receipt must refuse: %v\n%s", err, out)
	}
}

func TestReviewAttestPrePushRejectsBadArguments(t *testing.T) {
	t.Parallel()
	fixture := newDefaultsFixture(t)
	cmd := exec.Command(fixture.binary, "review-attest", "pre-push", "--repo-root", fixture.repo, "only-one")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "usage:") {
		t.Fatalf("one positional argument must fail with usage: %v\n%s", err, out)
	}
}
