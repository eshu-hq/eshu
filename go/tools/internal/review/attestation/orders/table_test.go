// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orders

import "fmt"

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
