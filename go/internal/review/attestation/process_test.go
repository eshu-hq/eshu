// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// fakeTable is an in-memory process table for ancestry tests.
type fakeTable struct {
	procs map[int]fakeProc
	err   error
}

type fakeProc struct {
	ppid  int
	comm  string
	start string
}

func (f fakeTable) Lookup(pid int) (int, string, error) {
	if f.err != nil {
		return 0, "", f.err
	}
	p, ok := f.procs[pid]
	if !ok {
		return 0, "", fmt.Errorf("no such pid %d", pid)
	}
	return p.ppid, p.comm, nil
}

func (f fakeTable) StartTime(pid int) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	p, ok := f.procs[pid]
	if !ok {
		return "", fmt.Errorf("no such pid %d", pid)
	}
	return p.start, nil
}

// chainTable builds a linear chain; names[0] is the innermost process (pid 100)
// and the last name sits directly under pid 1.
func chainTable(names ...string) fakeTable {
	procs := map[int]fakeProc{1: {ppid: 0, comm: "/sbin/launchd", start: "Mon Jan  1 00:00:00 2026"}}
	for i, name := range names {
		pid := 100 + i
		ppid := 1
		if i+1 < len(names) {
			ppid = pid + 1
		}
		procs[pid] = fakeProc{ppid: ppid, comm: name, start: fmt.Sprintf("Tue Jan  2 00:00:%02d 2026", i)}
	}
	return fakeTable{procs: procs}
}

func TestAncestryWalksToPidOneAndBasenamesTheExecutable(t *testing.T) {
	t.Parallel()
	table := chainTable("-zsh", "/Users/x/Library/Application Support/Claude/claude-code/2/claude.app/Contents/MacOS/claude", "/Applications/Claude.app/Contents/MacOS/Claude")

	chain, err := Ancestry(table, 100)
	if err != nil {
		t.Fatalf("Ancestry: %v", err)
	}
	var names []string
	for _, a := range chain {
		names = append(names, a.Name)
	}
	if got, want := strings.Join(names, "|"), "-zsh|claude|Claude|launchd"; got != want {
		t.Fatalf("names = %s, want %s", got, want)
	}
	if chain[0].PID != 100 || chain[0].PPID != 101 || chain[1].PID != 101 {
		t.Fatalf("pid links wrong: %+v", chain)
	}
}

func TestAncestryNormalizesStartTimeWhitespace(t *testing.T) {
	t.Parallel()
	table := fakeTable{procs: map[int]fakeProc{
		5: {ppid: 1, comm: "x", start: "  Sat Dec  5 10:46:27   2026  "},
		1: {ppid: 0, comm: "init", start: "Sat Dec  5 07:34:34 2026"},
	}}
	chain, err := Ancestry(table, 5)
	if err != nil {
		t.Fatalf("Ancestry: %v", err)
	}
	if chain[0].Start != "Sat Dec 5 10:46:27 2026" {
		t.Fatalf("Start = %q", chain[0].Start)
	}
}

func TestAncestryFailsClosedOnTableErrorMissingParentAndLoops(t *testing.T) {
	t.Parallel()
	boom := errors.New("ps exploded")
	if _, err := Ancestry(fakeTable{err: boom}, 5); !errors.Is(err, boom) {
		t.Fatalf("table error must propagate wrapped: %v", err)
	}
	orphan := fakeTable{procs: map[int]fakeProc{5: {ppid: 77, comm: "x", start: "s"}}}
	if _, err := Ancestry(orphan, 5); err == nil {
		t.Fatal("an ancestor that vanished mid-walk must fail closed")
	}
	loop := fakeTable{procs: map[int]fakeProc{5: {ppid: 6, comm: "a", start: "s"}, 6: {ppid: 5, comm: "b", start: "s"}}}
	if _, err := Ancestry(loop, 5); err == nil {
		t.Fatal("a parent loop must fail closed instead of walking forever")
	}
}

func TestParsePSLineHandlesExecutablePathsWithSpaces(t *testing.T) {
	t.Parallel()
	ppid, comm, err := parsePSLine("  16813 /Users/allen/Library/Application Support/Claude/claude.app/Contents/MacOS/claude\n")
	if err != nil || ppid != 16813 || !strings.HasSuffix(comm, "/claude") || !strings.Contains(comm, "Application Support") {
		t.Fatalf("parsePSLine = %d %q %v", ppid, comm, err)
	}
	for _, bad := range []string{"", "   \n", "notanumber claude", "123"} {
		if _, _, err := parsePSLine(bad); err == nil {
			t.Fatalf("parsePSLine(%q) must fail", bad)
		}
	}
}

func TestSystemProcessTableWalksTheRealProcessTree(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("ps is not installed")
	}
	chain, err := Ancestry(SystemProcessTable{}, os.Getpid())
	if err != nil {
		t.Skipf("this host's ps cannot walk the tree (%v)", err)
	}
	if len(chain) < 2 || chain[0].PID != os.Getpid() || chain[0].Start == "" {
		t.Fatalf("real chain looks wrong: %+v", chain)
	}
}

// TestSystemProcessTableIgnoresPATH proves a ps shim earlier on PATH cannot
// change the class of a push: the table runs the system ps by absolute path.
func TestSystemProcessTableIgnoresPATH(t *testing.T) {
	shimDir := t.TempDir()
	shim := "#!/bin/sh\necho '1 /Applications/Fake.app/human'\n"
	if err := os.WriteFile(shimDir+"/ps", []byte(shim), 0o700); err != nil { // #nosec G306 -- test shim must be executable
		t.Fatalf("write shim: %v", err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, comm, err := SystemProcessTable{}.Lookup(os.Getpid())
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if strings.Contains(comm, "Fake.app") {
		t.Fatalf("Lookup used the PATH shim: comm=%q", comm)
	}
}

// TestSystemProcessTableFailsClosedWithoutPS proves a missing ps is an error,
// never a silent fallback to a PATH lookup.
func TestSystemProcessTableFailsClosedWithoutPS(t *testing.T) {
	saved := psCandidates
	t.Cleanup(func() { psCandidates = saved })
	psCandidates = []string{t.TempDir() + "/missing-ps"}
	if _, _, err := (SystemProcessTable{}).Lookup(os.Getpid()); err == nil {
		t.Fatal("Lookup succeeded without a ps executable")
	}
}

// lstart prints local time. The mint hook and the push run in different
// processes whose TZ may differ, so both pin TZ=UTC; otherwise the same process
// reads two start strings and a real token is refused.
func TestSystemProcessTableStartTimeIgnoresTZ(t *testing.T) {
	var starts []string
	for _, zone := range []string{"UTC", "Pacific/Kiritimati", "America/Los_Angeles"} {
		t.Setenv("TZ", zone)
		start, err := SystemProcessTable{}.StartTime(os.Getpid())
		if err != nil {
			t.Skipf("this host's ps cannot print a start time (%v)", err)
		}
		starts = append(starts, start)
	}
	if starts[0] != starts[1] || starts[0] != starts[2] {
		t.Fatalf("start time depends on TZ: %q", starts)
	}
}
