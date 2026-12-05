// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// maxAncestryDepth bounds the parent walk. A real process tree is far
// shallower; a deeper or looping one fails closed instead of walking forever.
const maxAncestryDepth = 64

// ProcessTable reads the operating system's process table. Tests inject a fake
// so ancestry is deterministic.
type ProcessTable interface {
	// Lookup returns the parent pid and the executable name or path of pid.
	Lookup(pid int) (ppid int, comm string, err error)
	// StartTime returns the start time of pid in a stable textual form. Pairing
	// it with the pid guards against pid reuse.
	StartTime(pid int) (string, error)
}

// Ancestor is one process on the way from the hook to pid 1.
type Ancestor struct {
	PID  int
	PPID int
	// Name is the basename of the executable. On macOS ps reports a full path
	// that can contain spaces, so only the basename is kept.
	Name string
	// Start is the process start time with its whitespace collapsed.
	Start string
}

// Ancestry walks from start up to pid 1 and returns the chain, innermost first.
// The first element is start itself. Any lookup failure, including an ancestor
// that exits mid-walk, fails closed so the caller never guesses a class.
func Ancestry(table ProcessTable, start int) ([]Ancestor, error) {
	var chain []Ancestor
	seen := map[int]bool{}
	pid := start
	for len(chain) < maxAncestryDepth {
		if seen[pid] {
			return nil, fmt.Errorf("process ancestry loops at pid %d", pid)
		}
		seen[pid] = true
		ppid, comm, err := table.Lookup(pid)
		if err != nil {
			return nil, fmt.Errorf("look up pid %d: %w", pid, err)
		}
		started, err := table.StartTime(pid)
		if err != nil {
			return nil, fmt.Errorf("look up start time of pid %d: %w", pid, err)
		}
		chain = append(chain, Ancestor{
			PID:   pid,
			PPID:  ppid,
			Name:  filepath.Base(comm),
			Start: strings.Join(strings.Fields(started), " "),
		})
		if pid <= 1 || ppid <= 0 {
			return chain, nil
		}
		pid = ppid
	}
	return nil, fmt.Errorf("process ancestry deeper than %d levels", maxAncestryDepth)
}

// SystemProcessTable reads the real process table with ps.
type SystemProcessTable struct{}

// Lookup runs `ps -o ppid=,comm= -p <pid>`.
func (SystemProcessTable) Lookup(pid int) (int, string, error) {
	out, err := runPS("-o", "ppid=,comm=", "-p", strconv.Itoa(pid))
	if err != nil {
		return 0, "", err
	}
	return parsePSLine(out)
}

// StartTime runs `LC_ALL=C TZ=UTC ps -o lstart= -p <pid>`.
func (SystemProcessTable) StartTime(pid int) (string, error) {
	out, err := runPS("-o", "lstart=", "-p", strconv.Itoa(pid))
	if err != nil {
		return "", err
	}
	return parseStartTime(out, pid)
}

// parseStartTime trims ps's lstart text and refuses an empty one.
func parseStartTime(out string, pid int) (string, error) {
	started := strings.Trim(out, psSpace)
	if started == "" {
		return "", fmt.Errorf("ps reported no start time for pid %d", pid)
	}
	return started, nil
}

// psCandidates are the absolute paths tried for ps, in order. ps is never
// looked up through PATH: a shim earlier on PATH could print a human ancestry
// and turn an agent push into a human one, or open the terminal owner-order
// mint to an agent.
var psCandidates = []string{"/bin/ps", "/usr/bin/ps"}

func psExecutable() (string, error) {
	for _, candidate := range psCandidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no ps executable at %s", strings.Join(psCandidates, " or "))
}

// runPS runs ps with LC_ALL=C and TZ=UTC so the output and the lstart text do
// not depend on the caller locale or time zone.
func runPS(args ...string) (string, error) {
	executable, err := psExecutable()
	if err != nil {
		return "", err
	}
	// #nosec G204 -- the executable is a fixed absolute ps path; the arguments
	// are fixed flags plus a numeric pid.
	cmd := exec.Command(executable, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("ps %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// psSpace is the whitespace ps output is trimmed of: ASCII only, like the shell
// walk under LC_ALL=C. A Unicode-aware trim would strip U+0085, U+00A0 or U+3000
// from the end of an executable name that the shell walk keeps.
const psSpace = " \t\n\v\f\r"

// maxPPIDDigits is the longest ppid text either walk accepts.
const maxPPIDDigits = 18

// parsePSLine splits "<ppid> <comm>". The ppid comes first and the rest of the
// line is the executable, because a macOS path can contain spaces.
func parsePSLine(line string) (int, string, error) {
	trimmed := strings.Trim(line, psSpace)
	ppidText, rest, found := strings.Cut(trimmed, " ")
	if !found {
		return 0, "", fmt.Errorf("unexpected ps output %q", trimmed)
	}
	// ps pids have at most 7 digits; the shell walk refuses more than 18, so both
	// walks refuse the same long text instead of one of them overflowing.
	if len(strings.TrimLeft(ppidText, "+-")) > maxPPIDDigits {
		return 0, "", fmt.Errorf("unexpected ps output %q: ppid is too long", trimmed)
	}
	ppid, err := strconv.Atoi(ppidText)
	if err != nil {
		return 0, "", fmt.Errorf("unexpected ps output %q: %w", trimmed, err)
	}
	comm := strings.Trim(rest, psSpace)
	if comm == "" {
		return 0, "", fmt.Errorf("unexpected ps output %q: no executable", trimmed)
	}
	return ppid, comm, nil
}
