// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"context"
	"testing"
)

// anchoredFixture returns a lane fixture with the feature commit receipted.
func anchoredFixture(t *testing.T) laneFixture {
	t.Helper()
	f := newLaneFixture(t)
	f.anchor(t)
	return f
}

func TestTierSGreenAtTheCaps(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "small docs and scripts", map[string]string{
		"docs/a.md":        lines("md", 20), // 20 net-new Markdown lines
		"scripts/b.sh":     lines("sh", 20),
		"data/c.json":      lines("js", 10),
		"data/d.yaml":      lines("ym", 5),
		"go/pkg/e_test.go": lines("gt", 5), // 60 lines in 5 files
	})
	verdict := f.wantPass(t, "tier-s")
	if verdict.Counts["files"] != 5 || verdict.Counts["changed_lines"] != 60 || verdict.Counts["net_new_markdown_lines"] != 20 {
		t.Fatalf("counts = %v, want 5 files, 60 lines, 20 markdown", verdict.Counts)
	}
	if verdict.AnchorHead != f.anchorHead(t) {
		t.Fatalf("anchor head = %q, want the receipted head", verdict.AnchorHead)
	}
	if got := verdict.Unenforced; len(got) != 4 || got[0] != "open-findings" || got[3] != "pr-comment" {
		t.Fatalf("unenforced = %v, want open-findings,claims,checks,pr-comment", got)
	}
}

func (f laneFixture) anchorHead(t *testing.T) string {
	t.Helper()
	stored, err := ReadReceipt(f.request(t).Paths.Receipt)
	if err != nil {
		t.Fatalf("ReadReceipt: %v", err)
	}
	return stored.HeadCommit
}

func TestTierSRedCases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"six files", map[string]string{
			"docs/1.md": "a\n", "docs/2.md": "a\n", "docs/3.md": "a\n", "docs/4.md": "a\n", "docs/5.md": "a\n", "docs/6.md": "a\n",
		}, "6 files"},
		{"61 lines", map[string]string{"scripts/big.sh": lines("sh", 61)}, "61 changed lines"},
		{"21 net-new markdown lines", map[string]string{"docs/long.md": lines("md", 21)}, "21 net-new Markdown lines"},
		{"gate-named path", map[string]string{"scripts/named.sh": "echo changed\n"}, "names scripts/named.sh"},
		{"agent-rule path", map[string]string{"AGENTS.md": "new rule\n"}, "AGENTS.md"},
		{"hook path", map[string]string{"scripts/dev/pre-thing.sh": "echo\n"}, "excluded path"},
		{"lane spec itself", map[string]string{LaneSpecPath: string(realSpecBytes(t)) + "# note\n"}, LaneSpecPath},
		{"non-listed file class", map[string]string{"go/pkg/pkg.go": "package pkg\n\nvar X = 1\n"}, "file class"},
		{"deleted test line", map[string]string{"go/pkg/pkg_test.go": "package pkg\n\nfunc TestA() {\n\tassert(1)\n}\n"}, "deletes a line"},
		{"added t.Skip", map[string]string{"go/pkg/new_test.go": "package pkg\n\nfunc TestB(t *testing.T) {\n\tt.Skip(\"later\")\n}\n"}, "skip pattern"},
		{"added bare return in a test", map[string]string{"go/pkg/new_test.go": "package pkg\n\nfunc TestB(t *testing.T) {\n\treturn\n}\n"}, "skip pattern"},
		{"added exit 0 in a script", map[string]string{"scripts/plain.sh": "echo plain\nexit 0\n"}, "skip pattern"},
		{"deleted golden line", map[string]string{"go/pkg/testdata/golden.txt": "one\n"}, "deletes a line"},
		{"binary", map[string]string{"data/blob.json": "a\x00b\n"}, "binary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := anchoredFixture(t)
			f.commitFiles(t, "change", tc.files)
			f.wantRefuse(t, tc.want)
		})
	}
}

func TestTierSMarkdownNetCountsDeletions(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	// 30 Markdown lines added and 10 deleted: net 20, within the cap although
	// 30 added lines alone would not be.
	f.git(t, "rm", "-q", "docs/old.md")
	f.commitFiles(t, "move docs", map[string]string{"docs/new.md": lines("md", 30)})
	verdict := f.wantPass(t, "tier-s")
	if verdict.Counts["net_new_markdown_lines"] != 20 {
		t.Fatalf("counts = %v", verdict.Counts)
	}
}

func TestTierSMarkdownMayMentionSkipText(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "docs", map[string]string{"docs/skip.md": "Do not write t.Skip or exit 0 in tests.\n"})
	f.wantPass(t, "tier-s")
}

func TestTierSEmptyDeltaPasses(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.git(t, "commit", "-q", "--allow-empty", "-m", "nothing")
	verdict := f.wantPass(t, "tier-s")
	if verdict.Counts["files"] != 0 {
		t.Fatalf("counts = %v", verdict.Counts)
	}
}

// TestTierSIsCumulativeFromTheAnchor proves ten small pushes cannot stack up:
// every push is measured from the receipted head, not from the last push.
func TestTierSIsCumulativeFromTheAnchor(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "first", map[string]string{"scripts/one.sh": lines("a", 40)})
	f.wantPass(t, "tier-s") // 40 lines since the anchor
	f.commitFiles(t, "second", map[string]string{"scripts/two.sh": lines("b", 30)})
	verdict := f.wantRefuse(t, "70 changed lines")
	if verdict.Counts["changed_lines"] != 70 {
		t.Fatalf("counts = %v, want 70 cumulative lines", verdict.Counts)
	}
}

func TestLanesNeedAnAnchor(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t) // no capture
	f.commitFiles(t, "small", map[string]string{"docs/a.md": "x\n"})
	f.wantRefuse(t, "no receipt")
}

func TestLanesRefuseWhenTheAnchorRecordWasEdited(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"verdict", "claims", "packet"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := anchoredFixture(t)
			paths := f.request(t).Paths
			target := map[string]string{"verdict": paths.Verdict, "claims": paths.Claims, "packet": paths.Packet}[name]
			writeFile(t, target, "edited after the receipt\n")
			f.commitFiles(t, "small", map[string]string{"docs/a.md": "x\n"})
			f.wantRefuse(t, name)
		})
	}
}

func TestLanesRefuseAnAnchorFromAnotherBranchOrWorktree(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "small", map[string]string{"docs/a.md": "x\n"})
	req := f.request(t)
	req.Stored.HeadRef = "feat/other"
	if v := (Lanes{}).CheckLanes(context.Background(), req); v.Passed {
		t.Fatal("a receipt for another branch anchored a lane")
	}
	req = f.request(t)
	req.Stored.WorktreeSHA256 = "0000"
	if v := (Lanes{}).CheckLanes(context.Background(), req); v.Passed {
		t.Fatal("a receipt for another worktree anchored a lane")
	}
	req = f.request(t)
	req.Stored.RepositorySHA256 = "0000"
	if v := (Lanes{}).CheckLanes(context.Background(), req); v.Passed {
		t.Fatal("a receipt for another repository anchored a lane")
	}
}

func TestLanesRefuseWhenTheAnchorLacksTheSpec(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t) // no spec on the anchor
	lf := laneFixture{f}
	lf.anchor(t)
	lf.commitFiles(t, "small", map[string]string{"docs/a.md": "x\n"})
	lf.wantRefuse(t, LaneSpecPath)
}

// TestLanesIgnoreAWorktreeEditOfTheSpec proves an uncommitted widening of the
// caps does not reach the hook.
func TestLanesIgnoreAWorktreeEditOfTheSpec(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "big", map[string]string{"scripts/big.sh": lines("sh", 61)})
	f.write(t, LaneSpecPath, "schema: eshu.review-lanes.v1\n") // dirty, never committed
	f.wantRefuse(t, "61 changed lines")
}
