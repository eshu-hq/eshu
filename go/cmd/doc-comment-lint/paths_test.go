// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// gitIn runs git in root with a hermetic identity and fails the test on error.
func gitIn(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TestRunReadsUnusualTrackedPaths proves a changed file whose name git quotes,
// pads with a tab, or prefixes differently is still linted, not skipped.
func TestRunReadsUnusualTrackedPaths(t *testing.T) {
	for _, name := range []string{"a b.go", "é.go", "q\"uote.go"} {
		t.Run(name, func(t *testing.T) {
			root, base := gitFixture(t)
			write(t, root, name, "package p\n\n// Fresh ...\nfunc Fresh() {}\n")
			gitIn(t, root, "add", "-A")
			if code, out := runTool(root, base); code != 1 || !strings.Contains(out, name+":4: exported Fresh") {
				t.Fatalf("code=%d out=%q, want exit 1 naming %s:4", code, out, name)
			}
		})
	}
}

// TestRunIgnoresUserDiffPrefixConfig proves repository diff.* settings cannot
// change how the tool reads file names.
func TestRunIgnoresUserDiffPrefixConfig(t *testing.T) {
	for _, setting := range []string{"diff.mnemonicPrefix", "diff.noprefix"} {
		t.Run(setting, func(t *testing.T) {
			root, base := gitFixture(t)
			gitIn(t, root, "config", setting, "true")
			write(t, root, "old.go", "package p\n\n// Old ...\nfunc Old(x int) {}\n")
			if code, out := runTool(root, base); code != 1 || !strings.Contains(out, "old.go:4: exported Old") {
				t.Fatalf("code=%d out=%q, want exit 1 naming old.go:4 Old", code, out)
			}
		})
	}
}

// TestRunReadsUntrackedPathWithSpace proves an untracked Go file whose name
// holds a space is read whole, which a whitespace split of ls-files would break.
func TestRunReadsUntrackedPathWithSpace(t *testing.T) {
	root, base := gitFixture(t)
	write(t, root, "sub dir/new file.go", "package p\n\n// Fresh ...\nfunc Fresh() {}\n")
	if code, out := runTool(root, base); code != 1 || !strings.Contains(out, "sub dir/new file.go:4: exported Fresh") {
		t.Fatalf("code=%d out=%q, want exit 1 naming the spaced path", code, out)
	}
}

// TestRunReadsUntrackedNonASCIIPath proves ls-files -z hands back raw bytes.
func TestRunReadsUntrackedNonASCIIPath(t *testing.T) {
	root, base := gitFixture(t)
	write(t, root, "é.go", "package p\n\n// Fresh ...\nfunc Fresh() {}\n")
	if code, out := runTool(root, base); code != 1 || !strings.Contains(out, "é.go:4: exported Fresh") {
		t.Fatalf("code=%d out=%q, want exit 1 naming é.go:4", code, out)
	}
}

// TestRunRefusesUntrackedSymlinkOutsideRoot proves the untracked read goes
// through os.Root: a symlinked Go file that points outside -root is an
// environment error, not a file the tool follows.
func TestRunRefusesUntrackedSymlinkOutsideRoot(t *testing.T) {
	root, base := gitFixture(t)
	outside := t.TempDir()
	write(t, outside, "secret.go", "package p\n\n// Fresh ...\nfunc Fresh() {}\n")
	if err := os.Symlink(outside+"/secret.go", root+"/link.go"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if code, out := runTool(root, base); code != 2 || !strings.Contains(out, "link.go") {
		t.Fatalf("code=%d out=%q, want exit 2 naming link.go", code, out)
	}
}
