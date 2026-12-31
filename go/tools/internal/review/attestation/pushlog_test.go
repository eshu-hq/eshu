// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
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

// TestShellFallbackLogLineDecodesAsALogEntry runs the shell fallback's log
// writer (scripts/lib/common/review-attest-fallback.sh) and decodes its line with the
// same type Go writes, refusing any field LogEntry does not have. A value with a
// quote, a backslash, a newline and a tab proves the JSON escaping round-trips.
func TestShellFallbackLogLineDecodesAsALogEntry(t *testing.T) {
	t.Parallel()
	lib, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "..", "scripts", "lib", "common", "review-attest-fallback.sh"))
	if err != nil {
		t.Fatal(err)
	}
	nasty := "go build \"failed\"\\ in C:\\x\nsecond\tline"
	script := `. "$1"; review_attest_log_line agent "shell-fallback:ancestor:claude" "feat/a" "` +
		`0123456789abcdef0123456789abcdef01234567" origin "refs/heads/feat/a" "" refused "$2"`
	var out, stderr bytes.Buffer
	cmd := exec.Command("bash", "-c", script, "bash", lib, nasty)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run the log writer: %v\n%s", err, stderr.String())
	}
	line := out.String()
	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Fatalf("want exactly one newline-terminated line, got %q", line)
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	var got LogEntry
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("decode as LogEntry: %v\n%s", err, line)
	}
	if _, err := time.Parse(time.RFC3339, got.Time); err != nil {
		t.Errorf("time %q is not RFC 3339: %v", got.Time, err)
	}
	want := LogEntry{
		Time: got.Time, Class: "agent", Signal: "shell-fallback:ancestor:claude", Branch: "feat/a",
		SHA: "0123456789abcdef0123456789abcdef01234567", Remote: "origin", Ref: "refs/heads/feat/a",
		Result: "refused", Reason: nasty,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decoded entry differs:\n got  %+v\n want %+v", got, want)
	}
}
