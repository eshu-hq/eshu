// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orders

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
)

// humanTable is an ancestry with no agent harness: git, zsh, a terminal app.
func humanTable() fakeTable {
	return fakeTable{procs: map[int]fakeProc{
		50: {ppid: 40, comm: "/usr/bin/git", start: "Sat Dec 5 15:00:00 2026"},
		40: {ppid: 1, comm: "/bin/zsh", start: "Sat Dec 5 08:00:00 2026"},
		1:  {ppid: 0, comm: "/sbin/launchd", start: "Fri Dec 4 07:00:00 2026"},
	}}
}

func agentTable() fakeTable {
	table := humanTable()
	table.procs[40] = fakeProc{ppid: 30, comm: "/bin/zsh", start: "Sat Dec 5 08:00:00 2026"}
	table.procs[30] = fakeProc{ppid: 1, comm: "/opt/claude.app/Contents/MacOS/claude", start: harnessStart}
	return table
}

func mintOptions(f testrepo.Repo, table attestation.ProcessTable) MintOptions {
	return MintOptions{
		RepoRoot: f.Root, Branch: "feat/example", Note: "push it, the rebase",
		Table: table, Getenv: func(string) string { return "" }, PID: 50,
		Now: func() time.Time { return orderClock },
	}
}

func TestTerminalMintWritesTheContractToken(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	token, err := MintTerminal(mintOptions(f, humanTable()))
	if err != nil {
		t.Fatalf("MintTerminal: %v", err)
	}
	dir, _ := Dir(f.Root)
	tokenAt := filepath.Join(dir, token.ID+".json")
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(token.ID) {
		t.Fatalf("id %q is not 32 lowercase hex", token.ID)
	}
	info, err := os.Stat(tokenAt)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v mode %v, want 0600", err, info)
	}
	if dirInfo, _ := os.Stat(dir); dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode = %v, want 0700", dirInfo.Mode().Perm())
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
	raw, _ := os.ReadFile(tokenAt)
	text := string(raw)
	worktree, _ := attestation.WorktreeSHA256(f.Root)
	for _, want := range []string{
		"{\n  \"schema\": \"eshu.owner-order.v1\",\n  \"id\": \"" + token.ID + "\",\n  \"kind\": \"terminal\",\n  \"order_line\": \"push it, the rebase\",\n",
		"  \"minted_at\": \"2026-12-05T15:00:00Z\",\n  \"expires_at\": \"2026-12-05T16:00:00Z\",\n  \"session_id\": \"\",\n  \"prompt_sha256\": \"\",\n  \"harness_pid\": 0,\n",
		"  \"harness_start\": \"\",\n  \"harness_comm\": \"\",\n  \"branch\": \"feat/example\",\n  \"worktree_sha256\": \"" + worktree + "\",\n  \"note\": \"push it, the rebase\"\n}\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("token text lacks %q:\n%s", want, text)
		}
	}
	// The token it wrote is spendable by the push it was minted for, once.
	req := orderRequest(t, f, nil)
	verdict := Checker{Now: func() time.Time { return orderClock }}.CheckOwnerOrder(context.Background(), req)
	if !verdict.Passed || verdict.TokenID != token.ID {
		t.Fatalf("spend = %+v", verdict)
	}
	if again := (Checker{Now: func() time.Time { return orderClock }}).CheckOwnerOrder(context.Background(), req); again.Passed {
		t.Fatal("a minted token was spent twice")
	}
}

func TestTerminalMintRefusesAnAgentAncestor(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	_, err := MintTerminal(mintOptions(f, agentTable()))
	if !errors.Is(err, ErrMintByAgent) {
		t.Fatalf("err = %v, want ErrMintByAgent", err)
	}
	dir, _ := Dir(f.Root)
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a refused mint left files: %v", entries)
	}
}

func TestTerminalMintRefusesTheForceAgentOverride(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	opts := mintOptions(f, humanTable())
	opts.Getenv = func(name string) string {
		if name == attestation.ForceAgentEnv {
			return attestation.ForceAgentValue
		}
		return ""
	}
	if _, err := MintTerminal(opts); !errors.Is(err, ErrMintByAgent) {
		t.Fatalf("err = %v, want ErrMintByAgent", err)
	}
}

func TestTerminalMintRefusesAProcessTableError(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	if _, err := MintTerminal(mintOptions(f, fakeTable{err: errors.New("ps failed")})); err == nil || errors.Is(err, ErrMintByAgent) {
		t.Fatalf("err = %v, want a fail-closed process-table error", err)
	}
}

func TestTerminalMintRefusesBadInput(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	for name, mutate := range map[string]func(*MintOptions){
		"no branch":  func(o *MintOptions) { o.Branch = "" },
		"main":       func(o *MintOptions) { o.Branch = "main" },
		"master":     func(o *MintOptions) { o.Branch = "master" },
		"no note":    func(o *MintOptions) { o.Note = "  " },
		"multiline":  func(o *MintOptions) { o.Note = "push it\nand more" },
		"not a repo": func(o *MintOptions) { o.RepoRoot = t.TempDir() },
	} {
		opts := mintOptions(f, humanTable())
		mutate(&opts)
		if _, err := MintTerminal(opts); err == nil {
			t.Errorf("%s: mint succeeded", name)
		}
	}
}

func TestTerminalMintNeverOverwrites(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	opts := mintOptions(f, humanTable())
	opts.Rand = strings.NewReader(strings.Repeat("\x01", 16) + strings.Repeat("\x01", 16) + strings.Repeat("\x02", 16))
	first, err := MintTerminal(opts)
	if err != nil {
		t.Fatalf("first mint: %v", err)
	}
	second, err := MintTerminal(opts) // draws the same id first, then a new one
	if err != nil {
		t.Fatalf("second mint: %v", err)
	}
	if first.ID == second.ID {
		t.Fatal("a second mint overwrote the first token")
	}
}
