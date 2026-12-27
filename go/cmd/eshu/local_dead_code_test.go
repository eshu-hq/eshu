// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph/exactdeadcode"
)

// writeDeadCodeFixtureRepo creates a minimal clean Go main module whose
// dead-code verdicts are known exactly.
func writeDeadCodeFixtureRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/clidead\n\ngo 1.24\n",
		"main.go": `package main

func usedHelper() {}

func unusedHelper() {}

func testOnlyHelper() {}

func main() { usedHelper() }
`,
		"main_test.go": `package main

import "testing"

func TestOnly(t *testing.T) { testOnlyHelper() }
`,
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return root
}

// resetDeadCodeFlags restores shared dead-code command flags after a test
// that mutated the global command tree.
func resetDeadCodeFlags(cmd *cobra.Command) {
	_ = cmd.Flags().Set("worktree", "")
	_ = cmd.Flags().Set("scope", "")
	_ = cmd.Flags().Set("json", "false")
	_ = cmd.Flags().Set("limit", "0")
	_ = cmd.Flags().Set("offset", "0")
	_ = cmd.Flags().Set("closed-world", "false")
	_ = cmd.Flags().Set("include-generated", "false")
	_ = cmd.Flags().Set("go-typecheck", "false")
	cmd.SetOut(nil)
}

func TestLocalDeadCodeFlagDefaultsAndDelegation(t *testing.T) {
	lockCommandTree(t)

	deadCmd, _, err := rootCmd.Find([]string{"local", "dead-code"})
	if err != nil || deadCmd == nil {
		t.Fatalf("Find(local dead-code) = (%v, %v), want command", deadCmd, err)
	}
	for flagName, want := range map[string]string{
		"worktree":          "",
		"scope":             "",
		"json":              "false",
		"limit":             "0",
		"offset":            "0",
		"closed-world":      "false",
		"include-generated": "false",
		"go-typecheck":      "false",
	} {
		f := deadCmd.Flags().Lookup(flagName)
		if f == nil {
			t.Fatalf("local dead-code missing flag --%s", flagName)
		}
		if f.DefValue != want {
			t.Errorf("local dead-code --%s default = %q, want %q", flagName, f.DefValue, want)
		}
	}

	origDead := runLocalDeadCode
	origIndex := runLocalIndex
	t.Cleanup(func() {
		runLocalDeadCode = origDead
		runLocalIndex = origIndex
		resetDeadCodeFlags(deadCmd)
	})

	var gotDead localDeadCodeOptions
	runLocalDeadCode = func(_ *cobra.Command, o localDeadCodeOptions) error {
		gotDead = o
		return nil
	}
	_ = deadCmd.Flags().Set("worktree", "/tmp/wt")
	_ = deadCmd.Flags().Set("scope", "pkg/api/")
	_ = deadCmd.Flags().Set("json", "true")
	_ = deadCmd.Flags().Set("limit", "7")
	_ = deadCmd.Flags().Set("offset", "2")
	_ = deadCmd.Flags().Set("closed-world", "true")
	_ = deadCmd.Flags().Set("include-generated", "true")
	_ = deadCmd.Flags().Set("go-typecheck", "true")
	if err := execLocalDeadCode(deadCmd, nil); err != nil {
		t.Fatalf("execLocalDeadCode() error = %v", err)
	}
	wantDead := localDeadCodeOptions{
		Worktree: "/tmp/wt", Scope: "pkg/api/", JSON: true, Limit: 7,
		Offset: 2, ClosedWorld: true, IncludeGenerated: true, GoTypeCheck: true,
	}
	if gotDead != wantDead {
		t.Errorf("delegated dead-code opts = %+v, want %+v", gotDead, wantDead)
	}
	if err := execLocalDeadCode(deadCmd, []string{"extra"}); err == nil {
		t.Fatal("execLocalDeadCode(extra arg) succeeded, want error")
	}

	// local index --go-typecheck also delegates faithfully.
	indexCmd, _, err := rootCmd.Find([]string{"local", "index"})
	if err != nil {
		t.Fatalf("Find(local index) error = %v", err)
	}
	t.Cleanup(func() { _ = indexCmd.Flags().Set("go-typecheck", "false") })
	var gotIndex localIndexOptions
	runLocalIndex = func(_ *cobra.Command, o localIndexOptions) error {
		gotIndex = o
		return nil
	}
	_ = indexCmd.Flags().Set("go-typecheck", "true")
	if err := execLocalIndex(indexCmd, nil); err != nil {
		t.Fatalf("execLocalIndex(--go-typecheck) error = %v", err)
	}
	if !gotIndex.GoTypeCheck {
		t.Errorf("delegated index GoTypeCheck = false, want true (opts=%+v)", gotIndex)
	}
}

func TestDefaultRunLocalIndexGoTypeCheckJSONAndText(t *testing.T) {
	t.Setenv("ESHU_HOME", t.TempDir())
	repo := writeDeadCodeFixtureRepo(t)

	var jsonOut, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&jsonOut)
	cmd.SetErr(&errOut)
	if err := defaultRunLocalIndex(cmd, localIndexOptions{
		Worktree: repo, JSON: true, GoTypeCheck: true,
	}); err != nil {
		t.Fatalf("defaultRunLocalIndex(--json --go-typecheck) error = %v", err)
	}
	var parsed struct {
		GoTypeCheck *localgraph.GoAnalyzeStats `json:"go_typecheck"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal index JSON %q: %v", jsonOut.String(), err)
	}
	if parsed.GoTypeCheck == nil || parsed.GoTypeCheck.CoveredFiles == 0 {
		t.Fatalf("index JSON missing go_typecheck stats: %s", jsonOut.String())
	}

	var textOut bytes.Buffer
	cmd.SetOut(&textOut)
	if err := defaultRunLocalIndex(cmd, localIndexOptions{
		Worktree: repo, GoTypeCheck: true,
	}); err != nil {
		t.Fatalf("defaultRunLocalIndex(text --go-typecheck) error = %v", err)
	}
	if !strings.Contains(textOut.String(), "go_typecheck_files=") {
		t.Errorf("text output missing go_typecheck stats: %q", textOut.String())
	}
}

func TestDefaultRunLocalDeadCodeJSONTextAndAutoIndex(t *testing.T) {
	t.Setenv("ESHU_HOME", t.TempDir())
	repo := writeDeadCodeFixtureRepo(t)

	// --go-typecheck indexes + analyzes first: exact truth end to end.
	var jsonOut, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&jsonOut)
	cmd.SetErr(&errOut)
	if err := defaultRunLocalDeadCode(cmd, localDeadCodeOptions{
		Worktree: repo, JSON: true, GoTypeCheck: true,
	}); err != nil {
		t.Fatalf("defaultRunLocalDeadCode(--json --go-typecheck) error = %v", err)
	}
	var report exactdeadcode.Report
	if err := json.Unmarshal(jsonOut.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal dead-code JSON %q: %v", jsonOut.String(), err)
	}
	if report.Truth.Level != exactdeadcode.TruthExact || !report.Analysis.ExactnessCertified {
		t.Fatalf("dead-code JSON truth = %+v certified=%t, want exact",
			report.Truth, report.Analysis.ExactnessCertified)
	}
	deadNames := map[string]bool{}
	for _, d := range report.Dead {
		deadNames[d.Name] = true
	}
	if !deadNames["unusedHelper"] || deadNames["usedHelper"] {
		t.Errorf("dead-code JSON dead set wrong: %v", report.Dead)
	}
	if report.TotalTestOnly != 1 {
		t.Errorf("TotalTestOnly = %d, want 1 (testOnlyHelper)", report.TotalTestOnly)
	}

	// Text summary carries truth, certification, and counts.
	var textOut bytes.Buffer
	cmd.SetOut(&textOut)
	if err := defaultRunLocalDeadCode(cmd, localDeadCodeOptions{Worktree: repo}); err != nil {
		t.Fatalf("defaultRunLocalDeadCode(text) error = %v", err)
	}
	for _, want := range []string{
		"truth.level=exact", "exactness_certified=true", "dead=", "test_only_consumers=",
	} {
		if !strings.Contains(textOut.String(), want) {
			t.Errorf("text output missing %q: %q", want, textOut.String())
		}
	}

	// Without --go-typecheck on a fresh worktree, the empty index is
	// auto-indexed once and evaluated as derived (heuristic coverage).
	fresh := t.TempDir()
	if err := os.WriteFile(filepath.Join(fresh, "go.mod"), []byte("module example.com/fresh\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatalf("write fresh go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(fresh, "main.go"),
		[]byte("package main\n\nfunc unused() {}\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatalf("write fresh main.go: %v", err)
	}
	var freshOut bytes.Buffer
	cmd.SetOut(&freshOut)
	if err := defaultRunLocalDeadCode(cmd, localDeadCodeOptions{Worktree: fresh, JSON: true}); err != nil {
		t.Fatalf("defaultRunLocalDeadCode(auto-index) error = %v", err)
	}
	var freshReport exactdeadcode.Report
	if err := json.Unmarshal(freshOut.Bytes(), &freshReport); err != nil {
		t.Fatalf("unmarshal auto-index JSON %q: %v", freshOut.String(), err)
	}
	if freshReport.Analysis.Coverage.TotalFiles == 0 {
		t.Fatal("auto-index did not populate the fresh worktree index")
	}
	if freshReport.Truth.Level != exactdeadcode.TruthDerived {
		t.Errorf("auto-indexed heuristic truth = %s, want derived", freshReport.Truth.Level)
	}
}
