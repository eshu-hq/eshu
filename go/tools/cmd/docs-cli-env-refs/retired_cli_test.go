// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

// The Wave 2 pure-Go excision moved the local workspace surface (graph,
// local, and the mcp start/setup commands) out of the eshu-admin binary,
// so docs may cite them as satellite commands: flag lookup is skipped
// for them while they are absent from the built core binary. A command
// the core binary still carries, and a command nobody carries, must
// never be treated as retired.
func TestIsRetiredSatelliteCLICommandWave2LocalSurface(t *testing.T) {
	t.Parallel()

	known := map[string]map[string]struct{}{
		"admin": {},
		"mcp":   {},
	}
	for _, command := range []string{"graph", "graph/start", "local", "local/start"} {
		if !isRetiredSatelliteCLICommand(command, known) {
			t.Fatalf("isRetiredSatelliteCLICommand(%q) = false, want retired satellite command", command)
		}
	}
	// mcp itself stays in-tree in this fixture, so only its retired
	// satellite subcommands skip flag lookup.
	if isRetiredSatelliteCLICommand("mcp", known) {
		t.Fatal("isRetiredSatelliteCLICommand(mcp) = true, want false while mcp is in-tree")
	}
	for _, command := range []string{"mcp/setup", "mcp/tools"} {
		if !isRetiredSatelliteCLICommand(command, known) {
			t.Fatalf("isRetiredSatelliteCLICommand(%q) = false, want retired satellite subcommand", command)
		}
	}
	// Once the built binary carries no mcp command at all, the whole
	// top-level command is a satellite command.
	if !isRetiredSatelliteCLICommand("mcp", map[string]map[string]struct{}{"admin": {}}) {
		t.Fatal("isRetiredSatelliteCLICommand(mcp) = false, want retired when mcp is absent in-tree")
	}
	for _, command := range []string{"", "admin", "admin/reindex", "frobnicate"} {
		if isRetiredSatelliteCLICommand(command, known) {
			t.Fatalf("isRetiredSatelliteCLICommand(%q) = true, want false (retained or unknown fails closed)", command)
		}
	}
}
