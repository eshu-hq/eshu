// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
)

// realSpecBytes reads the committed lane spec the hook reads in production.
func realSpecBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "..", SpecPath))
	if err != nil {
		t.Fatalf("read %s: %v", SpecPath, err)
	}
	return raw
}

func TestRealLaneSpecParsesWithTheRulingCaps(t *testing.T) {
	t.Parallel()
	spec, err := ParseSpec(realSpecBytes(t))
	if err != nil {
		t.Fatalf("ParseSpec: %v", err)
	}
	if spec.TierS.MaxFiles != 5 || spec.TierS.MaxChangedLines != 60 || spec.TierS.MaxNetNewMarkdownLines != 20 {
		t.Fatalf("tier S caps = %+v, want 5 files, 60 lines, 20 markdown", spec.TierS)
	}
	if spec.ConflictLanes.Row4a.MaxFiles != 2 || spec.ConflictLanes.Row4a.MaxChoiceLines != 10 {
		t.Fatalf("row 4a caps = %+v", spec.ConflictLanes.Row4a)
	}
	if spec.ConflictLanes.ConflictFix.MaxFiles != 1 || spec.ConflictLanes.ConflictFix.MaxChoiceLines != 10 {
		t.Fatalf("conflict-fix caps = %+v", spec.ConflictLanes.ConflictFix)
	}
}

func TestLaneSpecPathClasses(t *testing.T) {
	t.Parallel()
	spec, err := ParseSpec(realSpecBytes(t))
	if err != nil {
		t.Fatalf("ParseSpec: %v", err)
	}
	for _, tc := range []struct {
		path     string
		class    bool
		excluded bool
		test     bool
	}{
		{"docs/guide.md", true, false, false},
		{"scripts/helper.sh", true, false, false},
		{"go/internal/x/x_test.go", true, false, true},
		{"go/internal/x/testdata/in.txt", true, false, true},
		{"go/internal/x/fixtures/in.txt", true, false, true},
		{"go/internal/x/x.go", false, false, false},
		{"specs/ci/gates.d/gates-01.yaml", true, true, false},
		{".github/workflows/test.yml", true, true, false},
		{".claude/settings.json", true, true, false},
		{".agents/skills/x/SKILL.md", true, true, false},
		{"scripts/dev/pre-push-x.sh", true, true, false},
		{"scripts/lib/common/go-toolchain.sh", true, true, false},
		{"AGENTS.md", true, true, false},
		{"go/cmd/x/AGENTS.md", true, true, false},
		{"docs/internal/agent-rules.md", true, true, false},
		{"docs/public/reference/local-testing.md", true, true, false},
		{"docs/internal/testing/pre-commit-hooks.md", true, true, false},
		{"CONTRIBUTING.md", true, true, false},
		{".pre-commit-config.yaml", true, true, false},
		{SpecPath, true, true, false},
		{"scripts/tests/test-thing.sh", true, false, true},
		{"scripts/tests/suites/test-live-thing.sh", true, false, true},
		{"scripts/tests/test-fixture.json", true, false, true},
		{"scripts/tests/test-fixture.yaml", true, false, true},
		{"scripts/tests/test-fixture.yml", true, false, true},
		{"scripts/tests/test-fixture.txt", false, false, true},
		{"scripts/dev/pre-existing-not-hook.sh", true, true, false},
	} {
		if got := spec.TierS.FileClasses.matches(tc.path); got != tc.class {
			t.Errorf("%s: file class = %v, want %v", tc.path, got, tc.class)
		}
		if got := spec.ExcludedPaths.Matcher.matches(tc.path); got != tc.excluded {
			t.Errorf("%s: excluded = %v, want %v", tc.path, got, tc.excluded)
		}
		if got := spec.TestClass.matches(tc.path); got != tc.test {
			t.Errorf("%s: test class = %v, want %v", tc.path, got, tc.test)
		}
	}
}

func TestParseLaneSpecRejectsBadSpecs(t *testing.T) {
	t.Parallel()
	good := string(realSpecBytes(t))
	for name, mutate := range map[string]func(string) string{
		"wrong schema":   func(s string) string { return strings.Replace(s, "eshu.review-lanes.v1", "eshu.review-lanes.v9", 1) },
		"unknown field":  func(s string) string { return s + "\nsurprise: true\n" },
		"zero file cap":  func(s string) string { return strings.Replace(s, "max_files: 5", "max_files: 0", 1) },
		"negative lines": func(s string) string { return strings.Replace(s, "max_changed_lines: 60", "max_changed_lines: -1", 1) },
		"bad glob":       func(s string) string { return strings.Replace(s, `"*.md", "*.sh"`, `"[", "*.sh"`, 1) },
		"bad match kind": func(s string) string {
			return strings.Replace(s, "\"t.Skip\", match: contains", "\"t.Skip\", match: regex", 1)
		},
		"empty text": func(s string) string { return strings.Replace(s, `{text: "t.Skip"`, `{text: ""`, 1) },
		"no gate roots": func(s string) string {
			return strings.Replace(s, "  gate_roots:\n    - \"specs/ci/gates.d\"\n    - \".github/workflows\"\n    - \".pre-commit-config.yaml\"\n", "  gate_roots: []\n", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bad := mutate(good)
			if bad == good {
				t.Fatal("mutation changed nothing; the test is stale")
			}
			if _, err := ParseSpec([]byte(bad)); err == nil {
				t.Fatalf("ParseSpec accepted a spec with %s", name)
			}
		})
	}
}

func TestLoadLaneSpecAtReadsTheCommittedBlob(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	spec, err := LoadSpecAt(attestation.GitRepo(f.Repo), f.Head(t))
	if err != nil {
		t.Fatalf("LoadSpecAt: %v", err)
	}
	if spec.TierS.MaxFiles != 5 {
		t.Fatalf("max files = %d", spec.TierS.MaxFiles)
	}
	// A worktree edit never reaches the hook: only committed bytes count.
	f.Write(t, SpecPath, strings.Replace(string(realSpecBytes(t)), "max_files: 5", "max_files: 500", 1))
	again, err := LoadSpecAt(attestation.GitRepo(f.Repo), f.Head(t))
	if err != nil {
		t.Fatalf("LoadSpecAt after a worktree edit: %v", err)
	}
	if again.TierS.MaxFiles != 5 {
		t.Fatalf("a worktree edit widened the cap to %d", again.TierS.MaxFiles)
	}
}

func TestLoadLaneSpecAtFailsClosedWhenTheAnchorLacksIt(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t) // the plain fixture commits no spec
	if _, err := LoadSpecAt(attestation.GitRepo(f), f.Head(t)); err == nil {
		t.Fatal("LoadSpecAt succeeded for a commit without the spec")
	}
}
