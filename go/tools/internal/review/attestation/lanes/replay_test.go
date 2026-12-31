// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// conflictScenario commits the PR's edit of line 4 of every named file, takes
// the anchor, lands main's competing edit, and starts a rebase that stops on
// the conflict. The caller resolves it.
func conflictScenario(t *testing.T, names ...string) laneFixture {
	t.Helper()
	f := newLaneFixture(t)
	pr, upstream := map[string]string{}, map[string]string{}
	for _, name := range names {
		pr[name] = conflictContent(name, prLine(name))
		upstream[name] = conflictContent(name, mainLine(name))
	}
	f.commitFiles(t, "pr change", pr)
	f.anchor(t)
	f.advanceMain(t, "main change", upstream)
	if !f.rebase(t) {
		t.Fatal("the rebase did not stop on a conflict")
	}
	return f
}

// keepBoth resolves each named file by keeping main's line, then the PR's,
// then extra brand-new lines.
func keepBoth(extra int, names ...string) map[string]string {
	resolved := map[string]string{}
	for _, name := range names {
		mid := []string{mainLine(name), prLine(name)}
		for i := 0; i < extra; i++ {
			mid = append(mid, fmt.Sprintf("new-%s-%d", name, i))
		}
		resolved[name] = conflictContent(name, mid...)
	}
	return resolved
}

func TestRebaseIdenticalPassesAConflictFreeRebase(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	f.commitFiles(t, "pr change", map[string]string{"docs/other.md": lines("pr", 9)})
	f.anchor(t)
	f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
	if f.rebase(t) {
		t.Fatal("unexpected conflict")
	}
	verdict := f.wantPass(t, "rebase-identical")
	if verdict.Counts["replayed_commits"] != 2 || verdict.Counts["conflicted_files"] != 0 {
		t.Fatalf("counts = %v", verdict.Counts)
	}
}

func TestRebaseIdenticalAddedCommitsMeetTierS(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	f.anchor(t)
	f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
	f.rebase(t)
	f.commitFiles(t, "small follow-up", map[string]string{"docs/a.md": "x\n"})
	f.wantPass(t, "rebase-identical")
	f.commitFiles(t, "large follow-up", map[string]string{"scripts/big.sh": lines("sh", 61)})
	f.wantRefuse(t, "changed lines")
}

func TestRow4aPassesTwoDocFilesAtCountTen(t *testing.T) {
	t.Parallel()
	names := []string{"docs/conf.md", "docs/conf2.md"}
	f := conflictScenario(t, names...)
	f.resolveRebase(t, keepBoth(5, names...)) // 5 new lines in each file
	verdict := f.wantPass(t, "row-4a")
	if verdict.Counts["choice_lines"] != 10 || verdict.Counts["conflicted_files"] != 2 {
		t.Fatalf("counts = %v, want 10 choice lines in 2 files", verdict.Counts)
	}
}

func TestRow4aRedCases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		files   []string
		extra   int
		wantMsg string
	}{
		{"three files", []string{"docs/conf.md", "docs/conf2.md", "docs/conf3.md"}, 0, "3 conflicted files"},
		{"count 11", []string{"docs/conf.md", "docs/conf2.md"}, 0, "choice lines"},
		{"a Go file among two", []string{"docs/conf.md", "go/pkg/conf.go"}, 0, "go/pkg/conf.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := conflictScenario(t, tc.files...)
			resolved := keepBoth(0, tc.files...)
			if tc.name == "count 11" {
				resolved = keepBoth(5, tc.files...)
				resolved["docs/conf.md"] = conflictContent("docs/conf.md", append([]string{mainLine("docs/conf.md"), prLine("docs/conf.md")},
					"n1", "n2", "n3", "n4", "n5", "n6")...)
			}
			f.resolveRebase(t, resolved)
			f.wantRefuse(t, tc.wantMsg)
		})
	}
}

func TestConflictFixPassesOneGoFileAtCountTen(t *testing.T) {
	t.Parallel()
	f := conflictScenario(t, "go/pkg/conf.go")
	f.resolveRebase(t, keepBoth(10, "go/pkg/conf.go"))
	verdict := f.wantPass(t, "conflict-fix")
	if verdict.Counts["choice_lines"] != 10 {
		t.Fatalf("counts = %v", verdict.Counts)
	}
}

func TestConflictFixRedCases(t *testing.T) {
	t.Parallel()
	t.Run("count 11", func(t *testing.T) {
		t.Parallel()
		f := conflictScenario(t, "go/pkg/conf.go")
		f.resolveRebase(t, keepBoth(11, "go/pkg/conf.go"))
		f.wantRefuse(t, "11 choice lines")
	})
	t.Run("two Go files", func(t *testing.T) {
		t.Parallel()
		names := []string{"go/pkg/conf.go", "go/pkg/conf2.go"}
		f := conflictScenario(t, names...)
		f.resolveRebase(t, keepBoth(0, names...))
		f.wantRefuse(t, "conflicted files")
	})
	t.Run("a file the gate definitions name", func(t *testing.T) {
		t.Parallel()
		f := conflictScenario(t, "go/pkg/gated.go")
		f.resolveRebase(t, keepBoth(0, "go/pkg/gated.go"))
		f.wantRefuse(t, "names go/pkg/gated.go")
	})
	for _, name := range []string{
		"go/tools/internal/review/attestation/prepush.go", "go/tools/internal/devcmd/ci-gates/review_attest.go",
		"go/tools/internal/cigates/registry.go", "scripts/dev/bootstrap-hooks.sh",
		"scripts/dev/pre-push-review-attest.sh", "scripts/lib/common/review-attest-fallback.sh",
	} {
		t.Run("hook source "+name, func(t *testing.T) {
			t.Parallel()
			f := conflictScenario(t, name)
			f.resolveRebase(t, keepBoth(0, name))
			f.wantRefuse(t, "excluded path")
		})
	}
	t.Run("an agent-rule file", func(t *testing.T) {
		t.Parallel()
		f := newLaneFixture(t)
		f.commitFiles(t, "pr change", map[string]string{"AGENTS.md": lines("rules", 9)})
		f.anchor(t)
		f.advanceMain(t, "main change", map[string]string{"AGENTS.md": lines("rules", 5) + "main\n" + lines("tail", 3)})
		f.rebase(t)
		f.resolveRebase(t, map[string]string{"AGENTS.md": lines("resolved", 3)})
		f.wantRefuse(t, "AGENTS.md")
	})
}

func TestKeepBothCountsZero(t *testing.T) {
	t.Parallel()
	f := conflictScenario(t, "go/pkg/conf.go")
	f.resolveRebase(t, keepBoth(0, "go/pkg/conf.go"))
	if verdict := f.wantPass(t, "conflict-fix"); verdict.Counts["choice_lines"] != 0 {
		t.Fatalf("counts = %v, want 0", verdict.Counts)
	}
}

func TestRevertedMainLineIsCounted(t *testing.T) {
	t.Parallel()
	const name = "go/pkg/conf.go"
	f := conflictScenario(t, name)
	f.resolveRebase(t, map[string]string{name: conflictContent(name, prLine(name))}) // main's line dropped
	if verdict := f.wantPass(t, "conflict-fix"); verdict.Counts["choice_lines"] != 1 {
		t.Fatalf("counts = %v, want the dropped main line counted", verdict.Counts)
	}
}

func TestRebaseLaneRedWhenACommitMessageWasReworded(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	f.anchor(t)
	f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
	f.rebase(t)
	f.Git(t, "commit", "-q", "--amend", "-m", "feature, reworded")
	f.wantRefuse(t, "message")
}

func TestRebaseLaneRedWhenCommitsWereSquashed(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	f.commitFiles(t, "second", map[string]string{"docs/a.md": "x\n"})
	f.anchor(t)
	f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
	f.rebase(t)
	f.Git(t, "reset", "-q", "--soft", "HEAD~2")
	f.Git(t, "commit", "-q", "-m", "squashed")
	f.wantRefuse(t, "commits")
}

func TestRebaseLaneRedWithAMergeCommit(t *testing.T) {
	t.Parallel()
	t.Run("in the new range", func(t *testing.T) {
		t.Parallel()
		f := newLaneFixture(t)
		f.anchor(t)
		f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
		f.rebase(t)
		f.Git(t, "checkout", "-q", "-b", "side")
		f.commitFiles(t, "side", map[string]string{"docs/side.md": "s\n"})
		f.Git(t, "checkout", "-q", "feat/example")
		f.commitFiles(t, "mine", map[string]string{"docs/mine.md": "m\n"})
		f.Git(t, "merge", "-q", "--no-ff", "-m", "merge side", "side")
		f.wantRefuse(t, "merge commit")
	})
	t.Run("in the anchor's range", func(t *testing.T) {
		t.Parallel()
		f := newLaneFixture(t)
		f.Git(t, "checkout", "-q", "-b", "side")
		f.commitFiles(t, "side", map[string]string{"docs/side.md": "s\n"})
		f.Git(t, "checkout", "-q", "feat/example")
		f.commitFiles(t, "mine", map[string]string{"docs/mine.md": "m\n"})
		f.Git(t, "merge", "-q", "--no-ff", "-m", "merge side", "side")
		f.anchor(t)
		f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
		f.rebase(t)
		f.wantRefuse(t, "merge commit")
	})
}

// The replay tests: the hook rebuilds each commit and compares trees, so an
// amend that keeps the message cannot ride the rebase lane.
func TestReplayRedCases(t *testing.T) {
	t.Parallel()
	t.Run("an amend that keeps the message but adds content, no conflict", func(t *testing.T) {
		t.Parallel()
		f := newLaneFixture(t)
		f.commitFiles(t, "pr change", map[string]string{"docs/other.md": lines("pr", 9)})
		f.anchor(t)
		f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
		f.rebase(t)
		f.Write(t, "docs/extra.md", "smuggled\n")
		f.Git(t, "add", "-A")
		f.Git(t, "commit", "-q", "--amend", "--no-edit")
		f.wantRefuse(t, "differs from its replay")
	})
	t.Run("two added lines swapped", func(t *testing.T) {
		t.Parallel()
		f := newLaneFixture(t)
		f.commitFiles(t, "pr change", map[string]string{"docs/other.md": lines("other", 9) + "first\nsecond\n"})
		f.anchor(t)
		f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
		f.rebase(t)
		f.Write(t, "docs/other.md", lines("other", 9)+"second\nfirst\n")
		f.Git(t, "add", "-A")
		f.Git(t, "commit", "-q", "--amend", "--no-edit")
		f.wantRefuse(t, "differs from its replay")
	})
	t.Run("a non-conflicted file differs from its replay", func(t *testing.T) {
		t.Parallel()
		const name = "go/pkg/conf.go"
		f := newLaneFixture(t)
		f.commitFiles(t, "pr change", map[string]string{name: conflictContent(name, prLine(name)), "docs/other.md": lines("pr", 9)})
		f.anchor(t)
		f.advanceMain(t, "main change", map[string]string{name: conflictContent(name, mainLine(name))})
		f.rebase(t)
		resolved := keepBoth(0, name)
		resolved["docs/other.md"] = lines("tampered", 9)
		f.resolveRebase(t, resolved)
		f.wantRefuse(t, "docs/other.md")
	})
	t.Run("an edit outside a conflict region", func(t *testing.T) {
		t.Parallel()
		const name = "go/pkg/conf.go"
		f := conflictScenario(t, name)
		resolved := conflictContent(name, mainLine(name), prLine(name))
		resolved = "tampered header\n" + resolved
		f.resolveRebase(t, map[string]string{name: resolved})
		f.wantRefuse(t, "outside")
	})
	t.Run("conflict markers left in the file", func(t *testing.T) {
		t.Parallel()
		const name = "go/pkg/conf.go"
		f := conflictScenario(t, name)
		f.resolveRebase(t, map[string]string{name: conflictContent(name, "<<<<<<< x", mainLine(name), "=======", prLine(name), ">>>>>>> y")})
		f.wantRefuse(t, "marker")
	})
}

// A Markdown setext underline is a line of "=======". When main's side of a
// conflict holds one, a parser that takes the first "=======" as the separator
// moves main's lines to the PR side and never counts them as dropped.
func TestSetextUnderlineInMainsSideDoesNotHideDroppedLines(t *testing.T) {
	t.Parallel()
	const name = "docs/conf.md"
	f := newLaneFixture(t)
	f.commitFiles(t, "pr change", map[string]string{name: conflictContent(name, prLine(name))})
	f.anchor(t)
	block := []string{"Heading", "=======", "m3", "m4", "m5", "m6", "m7", "m8", "m9", "m10", "m11", "m12"}
	f.advanceMain(t, "main change", map[string]string{name: conflictContent(name, block...)})
	if !f.rebase(t) {
		t.Fatal("the rebase did not stop on a conflict")
	}
	f.resolveRebase(t, map[string]string{name: conflictContent(name, prLine(name))}) // drops all twelve of main's lines
	f.wantRefuse(t, "marker-like line")
}

// shimMergeTreeExit puts a git ahead of the real one on PATH that runs every
// command for real but makes merge-tree exit with code, so the replay sees an
// exit status git itself does not produce for a clean replay.
func shimMergeTreeExit(t *testing.T, code int) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("find git: %v", err)
	}
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nfor a in \"$@\"; do\n\tif [ \"$a\" = merge-tree ]; then\n\t\t%q \"$@\"\n\t\texit %d\n\tfi\ndone\nexec %q \"$@\"\n", real, code, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700); err != nil {
		t.Fatalf("write the git shim: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// git merge-tree answers 0 (clean) or 1 (conflicts). Any other exit status is
// not an answer, so the replay cannot be proven and the lane refuses. The test
// is not parallel because it changes PATH.
func TestReplayRefusesAMergeTreeExitOtherThanZeroOrOne(t *testing.T) {
	f := newLaneFixture(t)
	f.anchor(t)
	f.advanceMain(t, "main change", map[string]string{"docs/guide.md": "# Guide\nmore\n"})
	if f.rebase(t) {
		t.Fatal("unexpected conflict")
	}
	f.wantPass(t, "rebase-identical") // the control: the unshimmed replay passes
	shimMergeTreeExit(t, 2)
	f.wantRefuse(t, "exited 2")
}
