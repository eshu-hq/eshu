// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPushLogPathIsUnderTheGitCommonDirNotTheWorktreeGitDir(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.git(t, "checkout", "-q", "main")
	linked := filepath.Join(filepath.Dir(f.root), "linked")
	f.git(t, "worktree", "add", "-q", "-b", "feat/linked", linked)

	got, err := LogPath(linked)
	if err != nil {
		t.Fatalf("LogPath: %v", err)
	}
	if want := filepath.Join(f.root, ".git", "eshu-review", "push-log.jsonl"); got != want {
		t.Fatalf("LogPath = %q, want %q", got, want)
	}
}

func TestAppendLogRoundTripsEntriesAsOneLineEach(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	want := LogEntry{
		Time: "2026-12-05T10:00:00Z", Class: "agent", Signal: "ancestor:claude", Markers: []string{"CLAUDECODE"},
		Branch: "feat/example", SHA: "abc", Remote: "origin", Ref: "refs/heads/feat/example",
		Lane: LaneReceipt, Result: ResultPass, Reason: "matching receipt\nwith a newline",
	}
	if err := AppendLog(f.root, want); err != nil {
		t.Fatalf("AppendLog: %v", err)
	}
	path, _ := LogPath(f.root)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if strings.Count(string(raw), "\n") != 1 {
		t.Fatalf("an entry must be exactly one line:\n%q", raw)
	}
	got, err := ReadLog(f.root)
	if err != nil || len(got) != 1 || got[0].Reason != want.Reason || got[0].Markers[0] != "CLAUDECODE" {
		t.Fatalf("ReadLog = %+v, %v", got, err)
	}
}

// TestConcurrentAppendsNeverInterleave runs under -race: each entry is written
// with one O_APPEND write, so concurrent pushes cannot tear each other's line.
func TestConcurrentAppendsNeverInterleave(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	const writers = 40
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			entry := LogEntry{Time: "t", Class: "agent", Branch: fmt.Sprintf("b%d", i), Reason: strings.Repeat("x", 1500)}
			if err := AppendLog(f.root, entry); err != nil {
				t.Errorf("AppendLog: %v", err)
			}
		}(i)
	}
	wg.Wait()

	got, err := ReadLog(f.root)
	if err != nil {
		t.Fatalf("every line must parse after concurrent appends: %v", err)
	}
	if len(got) != writers {
		t.Fatalf("entries = %d, want %d", len(got), writers)
	}
}
