// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orders

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
)

// TestNestedHarnessCannotSpendAnOrder covers `claude -p "push it"` run from an
// agent's own shell: the child harness mints a token bound to itself and pushes
// from under itself. Another harness above the bound one means the order did
// not come from the owner's session.
func TestNestedHarnessCannotSpendAnOrder(t *testing.T) {
	t.Parallel()
	chain := func(upper ...attestation.Ancestor) []attestation.Ancestor {
		base := []attestation.Ancestor{
			{PID: 900, PPID: 800, Name: "git", Start: "t0"},
			{PID: 4242, PPID: 4000, Name: "claude", Start: harnessStart},
		}
		return append(base, upper...)
	}
	for _, tc := range []struct {
		name  string
		chain []attestation.Ancestor
		pass  bool
	}{
		{"bound harness is the outermost", chain(), true},
		{"another claude above a shell", chain(
			attestation.Ancestor{PID: 4000, PPID: 3000, Name: "bash", Start: "t1"},
			attestation.Ancestor{PID: 3000, PPID: 1, Name: "claude", Start: "t2"}), false},
		{"another harness kind above", chain(attestation.Ancestor{PID: 3000, PPID: 1, Name: "codex", Start: "t2"}), false},
		{"the desktop app above a disclaimer wrapper", chain(
			attestation.Ancestor{PID: 4000, PPID: 3000, Name: "disclaimer", Start: "t1"},
			attestation.Ancestor{PID: 3000, PPID: 1, Name: "Claude", Start: "t2"}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := testrepo.New(t)
			putToken(t, f, promptToken(tokenA))
			verdict := spend(orderRequest(t, f, tc.chain))
			if verdict.Passed != tc.pass {
				t.Fatalf("passed = %v, want %v: %+v", verdict.Passed, tc.pass, verdict)
			}
			if !tc.pass && !strings.Contains(verdict.Reason, "nested") {
				t.Fatalf("reason does not say the harness is nested: %s", verdict.Reason)
			}
		})
	}
}

func TestOwnerOrderRefusesASymlinkAnywhereOnItsPath(t *testing.T) {
	t.Parallel()
	linkAt := func(t *testing.T, f testrepo.Repo, component string) string {
		t.Helper()
		dir, err := Dir(f.Root)
		if err != nil {
			t.Fatalf("Dir: %v", err)
		}
		root := filepath.Dir(dir) // <common>/eshu-review
		elsewhere := t.TempDir()
		switch component {
		case "eshu-review":
			// the whole tree lives elsewhere; eshu-review is a link to it
			real := filepath.Join(elsewhere, "eshu-review")
			if err := os.MkdirAll(real, 0o700); err != nil {
				t.Fatal(err)
			}
			putTokenAt(t, filepath.Join(real, "owner-orders"), promptToken(tokenA))
			if err := os.Symlink(real, root); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(real, "owner-orders", tokenA+".json")
		case "owner-orders":
			real := filepath.Join(elsewhere, "owner-orders")
			putTokenAt(t, real, promptToken(tokenA))
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, dir); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(real, tokenA+".json")
		case "token":
			real := filepath.Join(elsewhere, "tokens")
			putTokenAt(t, real, promptToken(tokenA))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(real, tokenA+".json"), filepath.Join(dir, tokenA+".json")); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(real, tokenA+".json")
		case "used":
			putTokenAt(t, dir, promptToken(tokenA))
			if err := os.Symlink(elsewhere, filepath.Join(dir, "used")); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(dir, tokenA+".json")
		}
		return ""
	}
	for _, component := range []string{"eshu-review", "owner-orders", "token", "used"} {
		t.Run(component, func(t *testing.T) {
			t.Parallel()
			f := testrepo.New(t)
			target := linkAt(t, f, component)
			verdict := spend(orderRequest(t, f, harnessChain(4242, harnessStart)))
			if verdict.Passed {
				t.Fatalf("a token behind a symlinked %s was spent: %+v", component, verdict)
			}
			if !strings.Contains(verdict.Reason, "symlink") && !strings.Contains(verdict.Reason, "not a regular") {
				t.Fatalf("reason does not name the symlink: %s", verdict.Reason)
			}
			if _, err := os.Stat(target); err != nil {
				t.Fatalf("the token was moved or removed: %v", err)
			}
		})
	}
}

func TestTerminalMintRefusesASymlinkedDirectory(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	dir, _ := Dir(f.Root)
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := MintTerminal(mintOptions(f, humanTable())); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err = %v, want a symlink refusal", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("the mint wrote through the link: %v", entries)
	}
}

// putTokenAt writes a token file into dir, creating it.
func putTokenAt(t *testing.T, dir string, token Token) {
	t.Helper()
	raw := tokenJSON(t, token)
	testrepo.WriteFile(t, filepath.Join(dir, token.ID+".json"), raw)
}
