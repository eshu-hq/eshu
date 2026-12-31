// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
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
	stored, err := attestation.ReadReceipt(f.request(t).Paths.Receipt)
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
		{"composite action file", map[string]string{".github/actions/foo/action.yml": "runs:\n  using: composite\n"}, "excluded path"},
		{"review package test", map[string]string{"go/tools/internal/review/attestation/notes_test.go": "package attestation\n"}, "excluded path"},
		{"ci-gates command test", map[string]string{"go/tools/internal/devcmd/ci-gates/extra_test.go": "package main\n"}, "excluded path"},
		{"cigates test", map[string]string{"go/tools/internal/cigates/extra_test.go": "package cigates\n"}, "excluded path"},
		{"bootstrap hooks script", map[string]string{"scripts/dev/bootstrap-hooks.sh": "echo hooks\n"}, "excluded path"},
		{"pre-push adapter", map[string]string{"scripts/dev/pre-push-review-attest.sh": "echo adapter\n"}, "excluded path"},
		{"shell fallback library", map[string]string{"scripts/lib/common/review-attest-fallback.sh": "echo lib\n"}, "excluded path"},
		{"hook path", map[string]string{"scripts/dev/pre-thing.sh": "echo\n"}, "excluded path"},
		{"lane spec itself", map[string]string{SpecPath: string(realSpecBytes(t)) + "# note\n"}, SpecPath},
		{"non-listed file class", map[string]string{"go/pkg/pkg.go": "package pkg\n\nvar X = 1\n"}, "file class"},
		{"deleted test line", map[string]string{"go/pkg/pkg_test.go": "package pkg\n\nfunc TestA() {\n\tassert(1)\n}\n"}, "deletes a line"},
		{"added t.Skip", map[string]string{"go/pkg/new_test.go": "package pkg\n\nfunc TestB(t *testing.T) {\n\tt.Skip(\"later\")\n}\n"}, "skip pattern"},
		{"added bare return in a test", map[string]string{"go/pkg/new_test.go": "package pkg\n\nfunc TestB(t *testing.T) {\n\treturn\n}\n"}, "skip pattern"},
		{"added exit 0 in a script", map[string]string{"scripts/plain.sh": "echo plain\nexit 0\n"}, "skip pattern"},
		{"added +build ignore in an existing test", map[string]string{"go/pkg/pkg_test.go": "// +build ignore\n\npackage pkg\n\nfunc TestA() {\n\tassert(1)\n\tassert(2)\n}\n"}, "skip pattern"},
		{"TestMain that exits zero", map[string]string{"go/pkg/zz_test.go": "package pkg\n\nfunc TestMain(m *testing.M) {\n\tos.Exit(0)\n}\n"}, "skip pattern"},
		{"pre-commit hook entry script", map[string]string{"scripts/dev/prepush-hooked.sh": "exec true\n"}, "names scripts/dev/prepush-hooked.sh"},
		{"init rewrites os.Args in a new test", map[string]string{"go/pkg/args_test.go": "package pkg\n\nfunc init() { os.Args = append(os.Args, \"-v\") }\n"}, "skip pattern"},
		{"init sets test.run in a new test", map[string]string{"go/pkg/flag_test.go": "package pkg\n\nfunc init() { flag.Set(\"test.run\", \"^$\") }\n"}, "skip pattern"},
		{"testing.Short guard", map[string]string{"go/pkg/new_test.go": "package pkg\n\nfunc TestB(t *testing.T) {\n\tif testing.Short() {\n\t}\n}\n"}, "skip pattern"},
		{"return inside a block of a test", map[string]string{"go/pkg/new_test.go": "package pkg\n\nfunc TestB(t *testing.T) {\n\tif ready { return }\n}\n"}, "skip pattern"},
		{"return with a trailing comment", map[string]string{"go/pkg/new_test.go": "package pkg\n\nfunc TestB(t *testing.T) {\n\treturn // tmp\n}\n"}, "skip pattern"},
		{"return 0 in a test script", map[string]string{"scripts/tests/test-x.sh": "echo hi\nreturn 0\n"}, "skip pattern"},
		{"bare exit in a test script", map[string]string{"scripts/tests/test-x.sh": "echo hi\n[ -z \"$X\" ] && exit\n"}, "skip pattern"},
		{"heredoc wrap hides checks of a test script", map[string]string{"scripts/tests/test-guard.sh": "set -euo pipefail\n: <<'SKIP'\ncheck_one\ncheck_two\nSKIP\n"}, "inside an existing test-class file"},
		{"if false wrap hides checks of a test script", map[string]string{"scripts/tests/test-guard.sh": "set -euo pipefail\nif false; then\ncheck_one\ncheck_two\nfi\n"}, "inside an existing test-class file"},
		{"block comment wrap hides a Go test", map[string]string{"go/pkg/pkg_test.go": "package pkg\n\n/*\nfunc TestA() {\n\tassert(1)\n\tassert(2)\n}\n*/\n"}, "inside an existing test-class file"},
		{"line inserted between two checks", map[string]string{"scripts/tests/test-guard.sh": "set -euo pipefail\ncheck_one\ntrue\ncheck_two\n"}, "inside an existing test-class file"},
		{"insert at the very top of a test file", map[string]string{"go/pkg/pkg_test.go": "// note\npackage pkg\n\nfunc TestA() {\n\tassert(1)\n\tassert(2)\n}\n"}, "inside an existing test-class file"},
		{"deleted golden line", map[string]string{"go/pkg/testdata/golden.txt": "one\n"}, "deletes a line"},
		{"deleted line in relocated scripts/tests JSON fixture", map[string]string{"scripts/tests/test-fixture.json": "{\n}\n"}, "deletes a line"},
		{"modified line in relocated scripts/tests YAML fixture", map[string]string{"scripts/tests/test-fixture.yaml": "schema: v1\nrequired: false\n"}, "deletes a line"},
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

// TestTierSAllowsAppendOnlyEditsToExistingTestFiles pins the other side of the
// structural rule: a hunk that starts at the end of the old file adds a test; it
// cannot switch an existing one off.
func TestTierSAllowsAppendOnlyEditsToExistingTestFiles(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "append tests", map[string]string{
		"go/pkg/pkg_test.go":          "package pkg\n\nfunc TestA() {\n\tassert(1)\n\tassert(2)\n}\n\nfunc TestB() {\n\tassert(3)\n}\n",
		"scripts/tests/test-guard.sh": "set -euo pipefail\ncheck_one\ncheck_two\ncheck_three\n",
		"go/pkg/testdata/golden.txt":  "one\ntwo\nthree\n",
	})
	f.wantPass(t, "tier-s")
}

func TestTierSMarkdownNetCountsDeletions(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	// 30 Markdown lines added and 10 deleted: net 20, within the cap although
	// 30 added lines alone would not be.
	f.Git(t, "rm", "-q", "docs/old.md")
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
	f.Git(t, "commit", "-q", "--allow-empty", "-m", "nothing")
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
			testrepo.WriteFile(t, target, "edited after the receipt\n")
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
	if v := (Checker{}).CheckLanes(context.Background(), req); v.Passed {
		t.Fatal("a receipt for another branch anchored a lane")
	}
	req = f.request(t)
	req.Stored.WorktreeSHA256 = "0000"
	if v := (Checker{}).CheckLanes(context.Background(), req); v.Passed {
		t.Fatal("a receipt for another worktree anchored a lane")
	}
	req = f.request(t)
	req.Stored.RepositorySHA256 = "0000"
	if v := (Checker{}).CheckLanes(context.Background(), req); v.Passed {
		t.Fatal("a receipt for another repository anchored a lane")
	}
}

func TestLanesRefuseWhenTheAnchorLacksTheSpec(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t) // no spec on the anchor
	lf := laneFixture{f}
	lf.anchor(t)
	lf.commitFiles(t, "small", map[string]string{"docs/a.md": "x\n"})
	lf.wantRefuse(t, SpecPath)
}

// TestLanesIgnoreAWorktreeEditOfTheSpec proves an uncommitted widening of the
// caps does not reach the hook.
func TestLanesIgnoreAWorktreeEditOfTheSpec(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "big", map[string]string{"scripts/big.sh": lines("sh", 61)})
	f.Write(t, SpecPath, "schema: eshu.review-lanes.v1\n") // dirty, never committed
	f.wantRefuse(t, "61 changed lines")
}

func TestTierSTestDisablingPatternsStayScoped(t *testing.T) {
	t.Parallel()
	f := anchoredFixture(t)
	f.commitFiles(t, "plain script exit and a test without disabling lines", map[string]string{
		"scripts/plain.sh":     "echo plain\n[ -z \"$X\" ] && exit 1\n",
		"go/pkg/other_test.go": "package pkg\n\nfunc TestC() {\n\tassert(3)\n}\n",
	})
	f.wantPass(t, "tier-s")
}

func TestTierSRefusesASymlinkOrASubmodule(t *testing.T) {
	t.Parallel()
	t.Run("symlink", func(t *testing.T) {
		t.Parallel()
		f := anchoredFixture(t)
		if err := os.Symlink("../go/pkg/pkg.go", filepath.Join(f.Root, "docs", "link.md")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		f.Git(t, "add", "-A")
		f.Git(t, "commit", "-q", "-m", "link")
		f.wantRefuse(t, "symlink or submodule")
	})
	t.Run("submodule", func(t *testing.T) {
		t.Parallel()
		f := anchoredFixture(t)
		f.Git(t, "update-index", "--add", "--cacheinfo", "160000,"+f.Head(t)+",docs/sub")
		f.Git(t, "commit", "-q", "-m", "submodule")
		f.wantRefuse(t, "symlink or submodule")
	})
}
