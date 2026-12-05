// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// laneFixture is a repoFixture whose main carries the real lane spec, a gate
// file that names scripts/named.sh, and a test file with assertions.
type laneFixture struct {
	repoFixture
}

func newLaneFixture(t *testing.T) laneFixture {
	t.Helper()
	spec, err := os.ReadFile(filepath.Join("..", "..", "..", "..", LaneSpecPath))
	if err != nil {
		t.Fatalf("read the real lane spec: %v", err)
	}
	base := map[string]string{
		LaneSpecPath:                               string(spec),
		"specs/ci-gates.d/gates.yaml":              "triggers:\n  - scripts/named.sh\n  - go/pkg/gated.go\n",
		"scripts/named.sh":                         "echo named\n",
		"scripts/plain.sh":                         "echo plain\n",
		"go/pkg/pkg_test.go":                       "package pkg\n\nfunc TestA() {\n\tassert(1)\n\tassert(2)\n}\n",
		"docs/old.md":                              lines("old", 10),
		"docs/guide.md":                            "# Guide\n",
		"go/pkg/pkg.go":                            "package pkg\n",
		"AGENTS.md":                                "rules\n",
		"go/pkg/testdata/golden.txt":               "one\ntwo\n",
		"docs/public/reference/local-testing/x.md": "x\n",
	}
	for _, name := range conflictFiles {
		base[name] = conflictBase(name)
	}
	return laneFixture{newRepoFixtureWith(t, base)}
}

// conflictFiles are nine-line files a rebase scenario conflicts on. The gate
// file names go/pkg/gated.go, so that path is a gate path.
var conflictFiles = []string{
	"docs/conf.md", "docs/conf2.md", "docs/conf3.md",
	"go/pkg/conf.go", "go/pkg/conf2.go", "go/pkg/gated.go", "scripts/named.sh",
}

// conflictBase is the nine-line base content of a conflict file.
func conflictBase(name string) string { return lines(name, 9) }

// conflictContent is the base content with line 4 (index 4) replaced by mid.
func conflictContent(name string, mid ...string) string {
	all := strings.Split(strings.TrimSuffix(conflictBase(name), "\n"), "\n")
	out := append(append(append([]string{}, all[:4]...), mid...), all[5:]...)
	return strings.Join(out, "\n") + "\n"
}

// prLine and mainLine are the two sides' edit of line 4.
func prLine(name string) string   { return "PR-" + name }
func mainLine(name string) string { return "MAIN-" + name }

// lines returns n distinct lines of text.
func lines(prefix string, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(prefix)
		b.WriteString(strings.Repeat("x", i%5))
		b.WriteString("-")
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString(string(rune('a' + (i/26)%26)))
		b.WriteString("\n")
	}
	return b.String()
}

// commitFiles writes the files, stages everything and commits.
func (f laneFixture) commitFiles(t *testing.T, message string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		f.write(t, name, content)
	}
	f.git(t, "add", "-A")
	f.git(t, "commit", "-q", "-m", message)
}

// anchor writes the review inputs and captures the receipt at HEAD.
func (f laneFixture) anchor(t *testing.T) Receipt {
	t.Helper()
	f.seedInputs(t)
	receipt, err := Capture(Options{RepoRoot: f.root})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	return receipt
}

// request builds the LaneRequest PrePush would build after verify failed.
func (f laneFixture) request(t *testing.T) LaneRequest {
	t.Helper()
	paths, err := DefaultPaths(f.root)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	req := LaneRequest{
		RepoRoot: f.root,
		Branch:   "feat/example",
		Head:     f.head(t),
		Paths:    paths,
		Failure:  errors.New("receipt did not verify"),
	}
	if stored, err := ReadReceipt(paths.Receipt); err != nil {
		req.StoredErr = err
	} else {
		req.Stored = &stored
	}
	return req
}

func (f laneFixture) check(t *testing.T) LaneVerdict {
	t.Helper()
	return Lanes{}.CheckLanes(context.Background(), f.request(t))
}

func (f laneFixture) wantPass(t *testing.T, lane string) LaneVerdict {
	t.Helper()
	verdict := f.check(t)
	if !verdict.Passed || verdict.Lane != lane {
		t.Fatalf("verdict = passed %v lane %q failures %v, want a %s pass", verdict.Passed, verdict.Lane, verdict.Failures, lane)
	}
	return verdict
}

// wantRefuse requires a refusal and that some failure reason holds text.
func (f laneFixture) wantRefuse(t *testing.T, text string) LaneVerdict {
	t.Helper()
	verdict := f.check(t)
	if verdict.Passed {
		t.Fatalf("lane %q passed, want a refusal containing %q", verdict.Lane, text)
	}
	var all []string
	for _, failure := range verdict.Failures {
		all = append(all, failure.Lane+": "+failure.Reason)
	}
	if !strings.Contains(strings.Join(all, "\n"), text) {
		t.Fatalf("failures %q do not contain %q", all, text)
	}
	return verdict
}

// advanceMain commits files on main and moves origin/main, then returns to the
// feature branch.
func (f laneFixture) advanceMain(t *testing.T, message string, files map[string]string) {
	t.Helper()
	f.git(t, "checkout", "-q", "main")
	f.commitFiles(t, message, files)
	f.git(t, "update-ref", "refs/remotes/origin/main", "main")
	f.git(t, "checkout", "-q", "feat/example")
}

// rebase runs git rebase onto origin/main and reports whether it stopped on a
// conflict.
func (f laneFixture) rebase(t *testing.T) (conflicted bool) {
	t.Helper()
	cmd := gitCommand(f.root, "rebase", "origin/main")
	return cmd.Run() != nil
}

// resolveRebase writes the resolved files, stages them and continues.
func (f laneFixture) resolveRebase(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		f.write(t, name, content)
	}
	f.git(t, "add", "-A")
	f.git(t, "-c", "core.editor=true", "rebase", "--continue")
}
