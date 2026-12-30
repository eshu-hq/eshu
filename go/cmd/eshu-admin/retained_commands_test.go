// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"slices"
	"testing"
)

// retainedTopLevelCommands is the exact visible top-level command surface of
// the core `eshu-admin` binary: the flattened operator workflows, the
// component family, the Postgres status renderer, and version. The hidden
// `admin` alias is not visible and so is not listed. Every user-facing
// EXTRACT/STUB command moved to `eshu-hq/eshu-cli` and must not reappear here.
var retainedTopLevelCommands = []string{
	"collector-failure",
	"component",
	"facts",
	"initial-credential",
	"nvd-baseline",
	"reindex",
	"reopen-setup",
	"repository",
	"reset-initial-credential",
	"scope",
	"status",
	"tuning-report",
	"version",
}

// retiredUserCommands are superseded EXTRACT/STUB commands now owned by
// `eshu-hq/eshu-cli`. Re-adding any of them to core `go/cmd/eshu-admin` fails closed.
var retiredUserCommands = []string{
	"add-package",
	"api",
	"analyze",
	"answer-quality-scorecard",
	"assistant",
	"change",
	"clean",
	"competitive-parity",
	"config",
	"delete",
	"demo",
	"demo-benchmark",
	"docs",
	"doctor",
	"ecosystem",
	"evidence",
	"evidence-packet-dogfood",
	"finalize",
	"find",
	"first-run",
	"first-run-benchmark",
	"freshness",
	"hosted-onboard",
	"hosted-setup",
	"i",
	"index-status",
	"index",
	"install",
	"investigation",
	"list",
	"local",
	"local-host",
	"ls",
	"m",
	"mcp",
	"map",
	"n",
	"neo4j",
	"playbooks",
	"query",
	"report",
	"rm",
	"scan",
	"serve",
	"service-report",
	"start",
	"stats",
	"trace",
	"unwatch",
	"vuln-scan",
	"watching",
	"workspace",
}

// TestRetainedTopLevelCommandsMatchCommandTree pins the visible top-level
// command surface to the real cobra tree: every visible top-level command
// must be in the retained survivor set, with no additions or removals.
func TestRetainedTopLevelCommandsMatchCommandTree(t *testing.T) {
	t.Parallel()
	lockCommandTree(t)

	var actual []string
	for _, cmd := range rootCmd.Commands() {
		if cmd.Hidden {
			continue
		}
		name := cmd.Name()
		if name == "help" || name == "completion" {
			continue
		}
		actual = append(actual, name)
	}
	slices.Sort(actual)
	if !slices.Equal(actual, retainedTopLevelCommands) {
		t.Fatalf("visible top-level commands = %v, want exact retained survivor set %v", actual, retainedTopLevelCommands)
	}
}

// TestRetiredUserCommandsAreAbsent fails closed if any superseded EXTRACT/STUB
// command owned by eshu-hq/eshu-cli is accidentally re-added to go/cmd/eshu-admin.
func TestRetiredUserCommandsAreAbsent(t *testing.T) {
	t.Parallel()
	lockCommandTree(t)

	registered := map[string]bool{}
	for _, cmd := range rootCmd.Commands() {
		registered[cmd.Name()] = true
	}
	for _, retired := range retiredUserCommands {
		if registered[retired] {
			t.Errorf("retired eshu-cli command %q is registered in core go/cmd/eshu-admin; user-facing commands belong in eshu-hq/eshu-cli (#9671)", retired)
		}
	}
}
