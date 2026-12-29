// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runRealGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.email=t@example.invalid",
		"-c", "user.name=t",
		"-c", "init.defaultBranch=main",
		"-c", "protocol.file.allow=always",
	}, args...)
	cmd := exec.Command("git", full...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TRACE2_EVENT=0", "GIT_TRACE2_PERF=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestRealGitMergeTreeDriftAndClosing(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	seed := filepath.Join(work, "seed")
	runRealGit(t, "", "init", "-q", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "b.txt"), []byte("b1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runRealGit(t, seed, "add", "-A")
	runRealGit(t, seed, "commit", "-qm", "base")

	commitOn := func(branch, file, content, msg string) string {
		runRealGit(t, seed, "checkout", "-q", "-B", branch, "main")
		if err := os.WriteFile(filepath.Join(seed, file), []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runRealGit(t, seed, "add", file)
		runRealGit(t, seed, "commit", "-qm", msg)
		return runRealGit(t, seed, "rev-parse", "HEAD")
	}

	headSHA := commitOn("feature", "a.txt", "head", "feature")
	tipOK := commitOn("q-ok", "b.txt", "tip", "q-ok")
	tipBad := commitOn("q-bad", "a.txt", "tip", "q-bad")
	headResolved := commitOn("feature-resolved", "a.txt", "head", "Record how requests resolved (#7332)")
	headTrailer := commitOn("feature-trailer", "a.txt", "head", "Tighten the gate\n\nFixes #7332")
	headRefs := commitOn("feature-refs", "a.txt", "head", "Tighten the gate\n\nRefs #7332 and refs #7088")
	runRealGit(t, seed, "checkout", "-q", "main")

	newOrigin := func(name string) string {
		bare := filepath.Join(work, name)
		runRealGit(t, "", "clone", "-q", "--bare", seed, bare)
		runRealGit(t, bare, "config", "uploadpack.allowAnySHA1InWant", "true")
		return bare
	}
	originClean := newOrigin("origin.git")

	originConflict := newOrigin("origin-conflict.git")
	runRealGit(t, seed, "checkout", "-q", "-B", "main-moved", "main")
	_ = os.WriteFile(filepath.Join(seed, "a.txt"), []byte("main2\n"), 0o600)
	runRealGit(t, seed, "commit", "-qam", "moved")
	runRealGit(t, seed, "push", "-q", originConflict, "main-moved:main")

	originDrift := newOrigin("origin-drift.git")
	runRealGit(t, seed, "checkout", "-q", "-B", "main-drift", "main")
	_ = os.WriteFile(filepath.Join(seed, "b.txt"), []byte("b2\n"), 0o600)
	runRealGit(t, seed, "commit", "-qam", "drift")
	_ = os.WriteFile(filepath.Join(seed, "c.txt"), []byte("c1\n"), 0o600)
	runRealGit(t, seed, "add", "c.txt")
	runRealGit(t, seed, "commit", "-qm", "drift2")
	runRealGit(t, seed, "push", "-q", originDrift, "main-drift:main")

	originUnrelated := newOrigin("origin-unrelated.git")
	runRealGit(t, seed, "checkout", "-q", "--orphan", "unrelated")
	runRealGit(t, seed, "rm", "-rfq", ".")
	_ = os.WriteFile(filepath.Join(seed, "z.txt"), []byte("z1\n"), 0o600)
	runRealGit(t, seed, "add", "z.txt")
	runRealGit(t, seed, "commit", "-qm", "unrelated")
	runRealGit(t, seed, "push", "-q", "-f", originUnrelated, "unrelated:main")
	runRealGit(t, seed, "checkout", "-q", "-f", "main")

	originMainFixes := newOrigin("origin-main-fixes.git")
	runRealGit(t, seed, "checkout", "-q", "-B", "main-fixes", "main")
	_ = os.WriteFile(filepath.Join(seed, "m.txt"), []byte("m1\n"), 0o600)
	runRealGit(t, seed, "add", "m.txt")
	runRealGit(t, seed, "commit", "-qm", "Ship m\n\nFixes #7999")
	runRealGit(t, seed, "checkout", "-q", "-B", "feature-merged", headSHA)
	runRealGit(t, seed, "merge", "-q", "--no-edit", "main-fixes")
	headMergedMain := runRealGit(t, seed, "rev-parse", "HEAD")
	runRealGit(t, seed, "push", "-q", originMainFixes, "main-fixes:main", "feature-merged:feature-merged")
	runRealGit(t, seed, "checkout", "-q", "-f", "main")

	runWithRealGit := func(t *testing.T, bare, sha string, mutate func(*testCaseEnv)) (string, string, int) {
		t.Helper()
		clone := filepath.Join(t.TempDir(), "clone")
		runRealGit(t, "", "clone", "-q", "--single-branch", "--branch", "main", bare, clone)
		env := newGreenEnv(t)
		env.gh.pr.HeadRefOID = sha
		env.gh.queue.Entries[1].HeadCommit = tipOK
		if mutate != nil {
			mutate(env)
		}
		var stdout, stderr bytes.Buffer
		deps := Deps{
			GH:         env.gh,
			Git:        &execGitClient{bin: "git", dir: clone},
			Contexts:   env.contexts,
			Shape:      env.shape,
			Patterns:   env.patterns,
			Getenv:     func(k string) string { return env.env[k] },
			RepoRootFn: func(string) (string, error) { return env.repoRoot, nil },
		}
		err := RunWithDeps([]string{fmt.Sprintf("%d", testPR), sha}, deps, &stdout, &stderr)
		return stdout.String(), stderr.String(), ExitCode(err)
	}

	t.Run("green_all_eight_arms", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originClean, headSHA, nil)
		if code != 0 || countPrefixLines(out, "PASS ") != 8 || countPrefixLines(out, "FAIL ") != 0 {
			t.Fatalf("code=%d\n%s", code, out)
		}
		for _, want := range []string{
			fmt.Sprintf("clean against queue tip %s (#202)", tipOK),
			"queued #201 (position 1) file overlap: docs/x.md",
			"queued #202 (position 2) file overlap: none",
			"closing keywords: Fixes #7332 ",
			"base drift: 0 commit(s) on origin/main since the merge base; files changed on both sides: none",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in:\n%s", want, out)
			}
		}
	})

	t.Run("main_conflict_and_drift_names_shared_file", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originConflict, headSHA, nil)
		assertSingleRed(t, out, code, "merge-main")
		if !strings.Contains(out, "base drift: 1 commit(s) on origin/main since the merge base; files changed on both sides: a.txt") {
			t.Fatalf("missing shared-file drift note:\n%s", out)
		}
	})

	t.Run("main_drift_no_shared_file_passes", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originDrift, headSHA, nil)
		if code != 0 {
			t.Fatalf("expected pass, got %d:\n%s", code, out)
		}
		if !strings.Contains(out, "base drift: 2 commit(s) on origin/main since the merge base; files changed on both sides: none") {
			t.Fatalf("missing 2-commit drift note:\n%s", out)
		}
	})

	t.Run("no_merge_base_fails_merge_main_and_notes_closing", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originUnrelated, headSHA, nil)
		assertSingleRed(t, out, code, "merge-main")
		if !strings.Contains(out, "no merge base") || !strings.Contains(out, "no merge base: the branch commit messages were not read") {
			t.Fatalf("unexpected output:\n%s", out)
		}
	})

	t.Run("queue_conflict_fails_merge_queue", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originClean, headSHA, func(e *testCaseEnv) {
			e.gh.queue.Entries[1].HeadCommit = tipBad
		})
		assertSingleRed(t, out, code, "merge-queue")
	})

	t.Run("queue_tip_not_fetchable_fails_merge_queue", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originClean, headSHA, func(e *testCaseEnv) {
			e.gh.queue.Entries[1].HeadCommit = "1111111111111111111111111111111111111111"
		})
		assertSingleRed(t, out, code, "merge-queue")
	})

	t.Run("closing_commit_subject_resolved_fails", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originClean, headResolved, func(e *testCaseEnv) {
			e.gh.pr.Body = "Refs #7332.\n\nTightens the gate.\n"
		})
		assertSingleRed(t, out, code, "closing")
		if !strings.Contains(out, "Record how requests resolved (#7332)") {
			t.Fatalf("missing commit subject:\n%s", out)
		}
	})

	t.Run("closing_commit_trailer_undeclared_fails_and_declared_passes", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originClean, headTrailer, func(e *testCaseEnv) {
			e.gh.pr.Body = "Refs #7332.\n\nTightens the gate.\n"
		})
		assertSingleRed(t, out, code, "closing")

		out2, _, code2 := runWithRealGit(t, originClean, headTrailer, nil)
		if code2 != 0 {
			t.Fatalf("declared close in commit should pass:\n%s", out2)
		}
	})

	t.Run("closing_refs_only_passes", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originClean, headRefs, func(e *testCaseEnv) {
			e.gh.pr.Body = "Refs #7332.\n\nTightens the gate. Related: #7088, see also refs #7090.\n"
		})
		if code != 0 || !strings.Contains(out, "declared by line 1: none)") {
			t.Fatalf("expected pass:\n%s", out)
		}
	})

	t.Run("closing_merged_main_fixes_not_blamed_even_with_old_merge_base", func(t *testing.T) {
		t.Parallel()
		out, _, code := runWithRealGit(t, originMainFixes, headMergedMain, nil)
		if code != 0 {
			t.Fatalf("merged main commit Fixes #7999 should not fail:\n%s", out)
		}
		forkPoint := runRealGit(t, seed, "merge-base", "main", "feature")
		clone := filepath.Join(t.TempDir(), "clone-oldbase")
		runRealGit(t, "", "clone", "-q", "--single-branch", "--branch", "main", originMainFixes, clone)
		env := newGreenEnv(t)
		env.gh.pr.HeadRefOID = headMergedMain
		env.gh.queue.Entries[1].HeadCommit = tipOK
		var stdout, stderr bytes.Buffer
		realG := &execGitClient{bin: "git", dir: clone}
		err := RunWithDeps([]string{fmt.Sprintf("%d", testPR), headMergedMain}, Deps{
			GH:         env.gh,
			Git:        &overrideMergeBaseGit{GitClient: realG, forcedMB: forkPoint},
			Contexts:   env.contexts,
			Shape:      env.shape,
			Patterns:   env.patterns,
			Getenv:     func(k string) string { return env.env[k] },
			RepoRootFn: func(string) (string, error) { return env.repoRoot, nil },
		}, &stdout, &stderr)
		if ExitCode(err) != 0 || !strings.Contains(stdout.String(), "in the title, the body or 2 commit(s)") {
			t.Fatalf("expected 2 commits scanned with forced fork-point merge base, code=%d\n%s", ExitCode(err), stdout.String())
		}
	})

	t.Run("real_registry_loads_ruleset_contexts", func(t *testing.T) {
		t.Parallel()
		root := repoRootForTests(t)
		env := newGreenEnv(t)
		loader := &execContextLoader{getenv: func(string) string { return "" }}
		ruleset, manifest, err := loader.Load(root)
		if err != nil {
			t.Fatalf("load real registry: %v", err)
		}
		env.contexts = &fakeContexts{ruleset: ruleset, manifest: manifest}
		outFail, _, codeFail := env.run()
		assertSingleRed(t, outFail, codeFail, "checks")
		if !strings.Contains(outFail, "reviewd=absent") {
			t.Fatalf("expected reviewd=absent:\n%s", outFail)
		}
		env.gh.statuses = append(env.gh.statuses, CommitStatus{Context: "reviewd", State: "success"})
		outPass, _, codePass := env.run()
		if codePass != 0 || !strings.Contains(outPass, "go-core-complete,go-race-complete,reviewd=success") {
			t.Fatalf("expected pass with real registry, code=%d:\n%s", codePass, outPass)
		}
	})
}

type overrideMergeBaseGit struct {
	GitClient
	forcedMB string
}

func (o *overrideMergeBaseGit) MergeBase(string, string) (string, error) {
	return o.forcedMB, nil
}
