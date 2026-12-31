// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveAccount(t *testing.T) {
	cases := []struct {
		name    string
		flagVal string
		environ []string
		want    string
		wantErr bool
	}{
		{
			name:    "explicit flag wins over env",
			flagVal: "flag-user",
			environ: []string{accountEnvVar + "=env-user"},
			want:    "flag-user",
		},
		{
			name:    "explicit flag trims whitespace",
			flagVal: "  flag-user \t ",
			want:    "flag-user",
		},
		{
			name:    "env fallback when flag empty",
			environ: []string{"OTHER=1", accountEnvVar + "=env-user"},
			want:    "env-user",
		},
		{
			name:    "env fallback when flag whitespace only",
			flagVal: "   ",
			environ: []string{accountEnvVar + "=  env-user  "},
			want:    "env-user",
		},
		{
			name:    "last env entry wins on duplicate key",
			environ: []string{accountEnvVar + "=first", accountEnvVar + "=second"},
			want:    "second",
		},
		{
			name:    "neither set fails",
			environ: []string{"OTHER=1"},
			wantErr: true,
		},
		{
			name:    "nil environ and empty flag fails",
			wantErr: true,
		},
		{
			name:    "whitespace only in both flag and env fails",
			flagVal: " \t ",
			environ: []string{accountEnvVar + "=   "},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveAccount(tc.flagVal, tc.environ)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("resolveAccount(%q, %v) = %q, nil; want error", tc.flagVal, tc.environ, got)
				}
				if !strings.Contains(err.Error(), "-account") || !strings.Contains(err.Error(), accountEnvVar) {
					t.Fatalf("error must name both -account and %s, got %q", accountEnvVar, err.Error())
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("resolveAccount(%q, %v) = %q, %v; want %q, nil", tc.flagVal, tc.environ, got, err, tc.want)
			}
		})
	}
}

func TestTailLog(t *testing.T) {
	raw := "2026-10-25T11:00:00.1234567Z \x1b[31;1mred\x1b[0m start\n" +
		"2026-10-25T11:00:01.0000000Z a\n\n" +
		"2026-10-25T11:00:02.0000000Z b\n" +
		"2026-10-25T11:00:03.0000000Z ##[error]boom\n" +
		"2026-10-25T11:00:04.0000000Z cleanup\n"
	if got, want := tailLog(raw, 2), "b | ##[error]boom"; got != want {
		t.Fatalf("anchored tail = %q, want %q", got, want)
	}
	noError := "x1\nx2\nx3\n"
	if got, want := tailLog(noError, 2), "x2 | x3"; got != want {
		t.Fatalf("unanchored tail = %q, want %q", got, want)
	}
	if got := tailLog("", 3); got != "" {
		t.Fatalf("empty log tail = %q", got)
	}
	long := strings.Repeat("y", 5000)
	if got := tailLog(long, 1); len(got) > maxTailBytes+3 {
		t.Fatalf("tail must be capped, got %d bytes", len(got))
	}
}

func TestParseMergeTreeFiles(t *testing.T) {
	out := []byte("0123abcd\nCHANGELOG.md\ngo/a.go\n\nAuto-merging x\n")
	if want, got := []string{"CHANGELOG.md", "go/a.go"}, parseMergeTreeFiles(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

func TestClassifyConflictFollowsTheRecipeList(t *testing.T) {
	generated := []string{
		"specs/live-tests.v1.yaml",
		"scripts/lib/live_postgres_readiness_inventory_gen_*.py",
		".github/workflows/live-postgres.yml",
	}
	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{"changelog", []string{"CHANGELOG.md"}, "4a"},
		{"content pin and its constant", []string{
			"go/internal/collector/repo/git/testdata/content_version_pin.json",
			"go/internal/collector/repo/git/snapshot_freshness.go",
		}, "4a"},
		{"readiness weights", []string{"specs/generated/live-postgres-readiness-weights.v1.json"}, "4a"},
		{"generated list entry", []string{"specs/live-tests.v1.yaml", ".github/workflows/live-postgres.yml"}, "4a"},
		{"generated list glob", []string{"scripts/lib/live_postgres_readiness_inventory_gen_aws.py"}, "4a"},
		{"all recipe kinds together", []string{"CHANGELOG.md", "specs/live-tests.v1.yaml"}, "4a"},

		{"surface inventory is not a recipe file", []string{"go/internal/conformance/catalog/data/surface-inventory.generated.json"}, "count-choice-lines"},
		{"other generated go file", []string{"go/internal/facts/fact_kind_registry.generated.go"}, "count-choice-lines"},
		{"pin file in another directory", []string{"go/other/testdata/content_version_pin.json"}, "count-choice-lines"},
		{"other weights file", []string{"specs/other-readiness-weights.v1.json"}, "count-choice-lines"},
		{"changelog beside source", []string{"CHANGELOG.md", "go/internal/reducer/x.go"}, "count-choice-lines"},
		{"no files", nil, "count-choice-lines"},
	}
	// Only paths that resolve in a fresh checkout: the shared skill trees
	// are installed by the eshu-agent-kit, not stored here, so a vector
	// under them would not resolve until the installer had run.
	for _, agent := range []string{
		"AGENTS.md", "go/example/AGENTS.md", ".claude/rules/x.md",
	} {
		cases = append(cases, struct {
			name  string
			files []string
			want  string
		}{"agent rule " + agent, []string{"CHANGELOG.md", agent}, "count-choice-lines"})
	}
	for _, c := range cases {
		if got := classifyConflict(c.files, generated); got != c.want {
			t.Errorf("%s: classifyConflict(%v) = %q, want %q", c.name, c.files, got, c.want)
		}
	}
	// A generated path with no list loaded is not a recipe file.
	if got := classifyConflict([]string{"specs/live-tests.v1.yaml"}, nil); got != "count-choice-lines" {
		t.Errorf("without the generated list, a generated path must not be 4a, got %q", got)
	}
}

func TestReadGeneratedListFromTheCheckout(t *testing.T) {
	dir := t.TempDir()
	if got := readGeneratedList(dir); got != nil {
		t.Fatalf("a missing script must give no list, got %v", got)
	}
	script := "#!/usr/bin/env bash\nGENERATED=(\n  specs/a.yaml\n  # a comment\n\n  scripts/lib/gen_*.py\n)\nrest=1\n"
	if err := os.MkdirAll(filepath.Join(dir, "scripts", "verify"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "verify", "live-postgres-readiness-drift.sh"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if want, got := []string{"specs/a.yaml", "scripts/lib/gen_*.py"}, readGeneratedList(dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("list = %v, want %v", got, want)
	}
}

func TestJobIDFromDetailsURL(t *testing.T) {
	if id, ok := jobID("https://github.com/eshu-hq/eshu/actions/runs/123/job/456?pr=9"); !ok || id != "456" {
		t.Fatalf("jobID = %q, %v", id, ok)
	}
	if _, ok := jobID("https://example.test/status"); ok {
		t.Fatalf("a non-Actions URL must not yield a job id")
	}
}

func TestCheckClassification(t *testing.T) {
	for _, r := range []string{"FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE", "ERROR"} {
		if !(Check{Status: "COMPLETED", Result: r}).Failing() {
			t.Errorf("%s must count as failing", r)
		}
	}
	for _, r := range []string{"SUCCESS", "NEUTRAL", "SKIPPED", ""} {
		if (Check{Status: "COMPLETED", Result: r}).Failing() {
			t.Errorf("%q must not count as failing", r)
		}
	}
	if !(Check{Status: "IN_PROGRESS"}).Pending() || !(Check{Status: "QUEUED"}).Pending() {
		t.Errorf("running and queued runs are pending even with a null conclusion")
	}
	if (Check{Status: "COMPLETED", Result: ""}).Pending() {
		t.Errorf("a completed run is not pending")
	}
	if !(Check{Result: "PENDING"}).Pending() || !(Check{Result: "EXPECTED"}).Pending() {
		t.Errorf("pending status contexts must count as pending")
	}
}

func TestGHEnvStripsAmbientTokens(t *testing.T) {
	env := ghEnv([]string{"A=1", "GH_TOKEN=x", "GITHUB_TOKEN=y"}, "pinned")
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "=x") || strings.Contains(joined, "=y") || !strings.Contains(joined, "GH_TOKEN=pinned") {
		t.Fatalf("env = %v", env)
	}
	if env2 := ghEnv([]string{"GH_TOKEN=x"}, ""); strings.Contains(strings.Join(env2, "\n"), "GH_TOKEN") {
		t.Fatalf("an empty token must leave GH_TOKEN unset: %v", env2)
	}
}

func TestFreeTextIsClippedButTailIsNot(t *testing.T) {
	if got := clip(strings.Repeat("é", 400)); len(got) > maxFieldBytes+3 || !strings.HasSuffix(got, "...") {
		t.Fatalf("clip kept %d bytes: %q", len(got), got)
	}
	tail := strings.Repeat("t", 900)
	if got := formatValue(tail); got != tail {
		t.Fatalf("formatValue must not truncate a log tail, got %d bytes", len(got))
	}
}

func TestEventIsAlwaysOneLine(t *testing.T) {
	w := newWorld()
	h := newHarness(t, nil, w)
	h.wt.emit("NEW-COMMENT", 1, "body", "line one\nline two\r\n\"quoted\" = x")
	out := h.out.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("event must be exactly one line, got %q", out)
	}
	if e := parseEvent(t, strings.TrimSpace(out)); e.kv["body"] != `line one line two "quoted" = x` {
		t.Fatalf("body round-trip = %q", e.kv["body"])
	}
}

func TestRunMainHandlesFlagParseError(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := runMain([]string{"-unknown-flag"}, &stdout, &stderr, nil, nil)
	if code != 2 {
		t.Fatalf("runMain(-unknown-flag) = %d, want 2 (stderr: %s)", code, stderr.String())
	}
}
