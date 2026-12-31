// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
)

// laneFixture is a testrepo.Repo whose main carries the real lane spec, a gate
// file that names scripts/named.sh, and a test file with assertions.
type laneFixture struct {
	testrepo.Repo
}

func newLaneFixture(t *testing.T) laneFixture {
	t.Helper()
	spec, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "..", SpecPath))
	if err != nil {
		t.Fatalf("read the real lane spec: %v", err)
	}
	base := map[string]string{
		SpecPath:                                   string(spec),
		"specs/ci/gates.d/gates.yaml":              "triggers:\n  - scripts/named.sh\n  - go/pkg/gated.go\n",
		"scripts/named.sh":                         "echo named\n",
		"scripts/plain.sh":                         "echo plain\n",
		"go/pkg/pkg_test.go":                       "package pkg\n\nfunc TestA() {\n\tassert(1)\n\tassert(2)\n}\n",
		"docs/old.md":                              lines("old", 10),
		"docs/guide.md":                            "# Guide\n",
		"go/pkg/pkg.go":                            "package pkg\n",
		"AGENTS.md":                                "rules\n",
		"go/pkg/testdata/golden.txt":               "one\ntwo\n",
		"scripts/tests/test-guard.sh":              "set -euo pipefail\ncheck_one\ncheck_two\n",
		"scripts/tests/test-fixture.json":          "{\n  \"ok\": true\n}\n",
		"scripts/tests/test-fixture.yaml":          "schema: v1\nrequired: true\n",
		"docs/public/reference/local-testing/x.md": "x\n",
		".pre-commit-config.yaml":                  "      - id: hooked\n        entry: scripts/dev/prepush-hooked.sh\n",
		"scripts/dev/prepush-hooked.sh":            "exec python3 scripts/dev/prepush-hooked.py\n",
	}
	for _, name := range conflictFiles {
		base[name] = conflictBase(name)
	}
	return laneFixture{testrepo.NewWith(t, base)}
}

// conflictFiles are nine-line files a rebase scenario conflicts on. The gate
// file names go/pkg/gated.go, so that path is a gate path.
var conflictFiles = []string{
	"docs/conf.md", "docs/conf2.md", "docs/conf3.md",
	"go/pkg/conf.go", "go/pkg/conf2.go", "go/pkg/gated.go", "scripts/named.sh",
	"go/tools/internal/review/attestation/prepush.go", "go/tools/internal/devcmd/ci-gates/review_attest.go",
	"go/tools/internal/cigates/registry.go", "scripts/dev/bootstrap-hooks.sh",
	"scripts/dev/pre-push-review-attest.sh", "scripts/lib/common/review-attest-fallback.sh",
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
		f.Write(t, name, content)
	}
	f.Git(t, "add", "-A")
	f.Git(t, "commit", "-q", "-m", message)
}

// anchor writes the review inputs and captures the receipt at HEAD.
func (f laneFixture) anchor(t *testing.T) attestation.Receipt {
	t.Helper()
	f.SeedInputs(t)
	receipt, err := attestation.Capture(attestation.Options{RepoRoot: f.Root})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	return receipt
}

// request builds the LaneRequest PrePush would build after verify failed.
func (f laneFixture) request(t *testing.T) attestation.LaneRequest {
	t.Helper()
	paths, err := attestation.DefaultPaths(f.Root)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	req := attestation.LaneRequest{
		RepoRoot: f.Root,
		Branch:   "feat/example",
		Head:     f.Head(t),
		Paths:    paths,
		Failure:  errors.New("receipt did not verify"),
	}
	if stored, err := attestation.ReadReceipt(paths.Receipt); err != nil {
		req.StoredErr = err
	} else {
		req.Stored = &stored
	}
	return req
}

func (f laneFixture) check(t *testing.T) attestation.LaneVerdict {
	t.Helper()
	return Checker{}.CheckLanes(context.Background(), f.request(t))
}

func (f laneFixture) wantPass(t *testing.T, lane string) attestation.LaneVerdict {
	t.Helper()
	verdict := f.check(t)
	if !verdict.Passed || verdict.Lane != lane {
		t.Fatalf("verdict = passed %v lane %q failures %v, want a %s pass", verdict.Passed, verdict.Lane, verdict.Failures, lane)
	}
	return verdict
}

// wantRefuse requires a refusal and that some failure reason holds text.
func (f laneFixture) wantRefuse(t *testing.T, text string) attestation.LaneVerdict {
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
	f.Git(t, "checkout", "-q", "main")
	f.commitFiles(t, message, files)
	f.Git(t, "update-ref", "refs/remotes/origin/main", "main")
	f.Git(t, "checkout", "-q", "feat/example")
}

// rebase runs git rebase onto origin/main and reports whether it stopped on a
// conflict.
func (f laneFixture) rebase(t *testing.T) (conflicted bool) {
	t.Helper()
	cmd := testrepo.Command(f.Root, "rebase", "origin/main")
	return cmd.Run() != nil
}

// resolveRebase writes the resolved files, stages them and continues.
func (f laneFixture) resolveRebase(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		f.Write(t, name, content)
	}
	f.Git(t, "add", "-A")
	cmd := testrepo.Command(f.Root, "-c", "core.editor=true", "rebase", "--continue")
	// GIT_EDITOR outranks -c core.editor=true in git's precedence, so clear any
	// ambient GIT_EDITOR=false set by non-interactive agent harnesses.
	cmd.Env = append(cmd.Env, "GIT_EDITOR=true")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git rebase --continue: %v\n%s", err, out)
	}
}
