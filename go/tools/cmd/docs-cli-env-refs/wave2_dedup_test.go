// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"slices"
	"testing"
)

// TestParseCLIHelpReturnsSortedFlagsAndCommands pins the Wave 2 migration of
// parseCLIHelp from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): flag and command names collected in map
// iteration order must come out sorted, with the "help" pseudo-command still
// excluded.
func TestParseCLIHelpReturnsSortedFlagsAndCommands(t *testing.T) {
	t.Parallel()

	help := "Usage:\n  docs [flags]\n\nAvailable Commands:\n" +
		"  zeta First in file, last alphabetically\n" +
		"  alpha Second in file, first alphabetically\n" +
		"  help Help about any command\n\nFlags:\n" +
		"      --zebra string   zeta flag\n" +
		"      --apple string   apple flag\n" +
		"      --mango string   mango flag\n"

	flags, commands := parseCLIHelp(help)

	if want := []string{"--apple", "--mango", "--zebra"}; !slices.Equal(flags, want) {
		t.Fatalf("flags = %q, want %q", flags, want)
	}
	if want := []string{"alpha", "zeta"}; !slices.Equal(commands, want) {
		t.Fatalf("commands = %q, want %q", commands, want)
	}
}

// TestParseCLIHelpEmptyHelpReturnsNoEntries pins the empty-map behavior of the
// migrated call: no sections means no keys, so both results stay empty.
func TestParseCLIHelpEmptyHelpReturnsNoEntries(t *testing.T) {
	t.Parallel()

	flags, commands := parseCLIHelp("nothing useful here\n")
	if len(flags) != 0 {
		t.Fatalf("flags = %q, want empty", flags)
	}
	if len(commands) != 0 {
		t.Fatalf("commands = %q, want empty", commands)
	}
}
