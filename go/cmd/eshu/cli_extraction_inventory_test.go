// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// retainedTopLevelCommands is the exact post-#9671 visible top-level command
// surface of the core `eshu` binary. Every user-facing EXTRACT/STUB command
// moved to `eshu-hq/eshu-cli` and must not reappear here.
var retainedTopLevelCommands = []string{
	"admin",
	"api",
	"component",
	"graph",
	"index",
	"install",
	"local",
	"mcp",
	"serve",
	"version",
	"w",
	"watch",
}

// retiredUserCommands are superseded EXTRACT/STUB commands now owned by
// `eshu-hq/eshu-cli`. Re-adding any of them to core `go/cmd/eshu` fails closed.
var retiredUserCommands = []string{
	"add-package",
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
	"investigation",
	"list",
	"ls",
	"m",
	"map",
	"n",
	"neo4j",
	"playbooks",
	"query",
	"report",
	"rm",
	"scan",
	"service-report",
	"start",
	"stats",
	"trace",
	"unwatch",
	"vuln-scan",
	"watching",
	"workspace",
}

// TestExtractionInventoryCoversTopLevelCommands pins the #8874/#9671 inventory
// to the real cobra tree: every visible top-level command must be in the
// retained survivor set and have a classified row in cli_extraction_inventory.md.
func TestExtractionInventoryCoversTopLevelCommands(t *testing.T) {
	t.Parallel()
	lockCommandTree(t)

	raw, err := os.ReadFile("cli_extraction_inventory.md")
	if err != nil {
		t.Fatalf("ReadFile(cli_extraction_inventory.md) error = %v", err)
	}
	doc := string(raw)

	var actual []string
	var missingFromDoc []string
	for _, cmd := range rootCmd.Commands() {
		if cmd.Hidden {
			continue
		}
		name := cmd.Name()
		if name == "help" || name == "completion" {
			continue
		}
		actual = append(actual, name)
		if !strings.Contains(doc, "`"+name+"`") {
			missingFromDoc = append(missingFromDoc, name)
		}
	}
	slices.Sort(actual)
	if len(missingFromDoc) > 0 {
		t.Fatalf("inventory missing top-level commands: %v", missingFromDoc)
	}
	if !slices.Equal(actual, retainedTopLevelCommands) {
		t.Fatalf("visible top-level commands = %v, want exact retained survivor set %v", actual, retainedTopLevelCommands)
	}
}

// TestRetiredUserCommandsAreAbsent fails closed if any superseded EXTRACT/STUB
// command owned by eshu-hq/eshu-cli is accidentally re-added to go/cmd/eshu.
func TestRetiredUserCommandsAreAbsent(t *testing.T) {
	t.Parallel()
	lockCommandTree(t)

	registered := map[string]bool{}
	for _, cmd := range rootCmd.Commands() {
		registered[cmd.Name()] = true
	}
	for _, retired := range retiredUserCommands {
		if registered[retired] {
			t.Errorf("retired eshu-cli command %q is registered in core go/cmd/eshu; user-facing commands belong in eshu-hq/eshu-cli (#9671)", retired)
		}
	}

	// mcp retains only `start`; `setup` and `tools` moved to eshu-cli.
	mcp, _, err := rootCmd.Find([]string{"mcp"})
	if err != nil || mcp == nil || mcp.Name() != "mcp" {
		t.Fatalf("rootCmd.Find(mcp) = %v, %v; want retained mcp launcher command", mcp, err)
	}
	var mcpSubs []string
	for _, sub := range mcp.Commands() {
		mcpSubs = append(mcpSubs, sub.Name())
	}
	slices.Sort(mcpSubs)
	if want := []string{"start"}; !slices.Equal(mcpSubs, want) {
		t.Fatalf("mcp subcommands = %v, want %v (setup/tools retired to eshu-cli)", mcpSubs, want)
	}
}

// TestExtractionInventoryMarksCoreOnlyAdmin pins the plan's core-only rule:
// the admin family directly operates core-owned schema and recovery state, so
// it must be classified RETAIN, never EXTRACT.
func TestExtractionInventoryMarksCoreOnlyAdmin(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("cli_extraction_inventory.md")
	if err != nil {
		t.Fatalf("ReadFile(cli_extraction_inventory.md) error = %v", err)
	}
	row := inventoryRow(string(raw), "admin")
	if !strings.Contains(row, "RETAIN") {
		t.Fatalf("admin row = %q, want RETAIN classification", row)
	}
}

// TestExtractionInventoryRecordsContracts pins the supporting surfaces the
// core binary and cutover contract preserve: the shared client flags, the
// exit-code table, and the envelope MIME/env vars.
func TestExtractionInventoryRecordsContracts(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("cli_extraction_inventory.md")
	if err != nil {
		t.Fatalf("ReadFile(cli_extraction_inventory.md) error = %v", err)
	}
	doc := string(raw)
	for _, want := range []string{
		"--service-url", "--api-key", "--profile",
		"ESHU_SERVICE_URL", "ESHU_API_KEY",
		"traceExitCode", "commandExitError",
		"GetEnvelope", "application/eshu.envelope+json",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("inventory missing contract %q", want)
		}
	}
}

// TestExtractionInventoryAppliesArbiterRuling8874 pins the recorded arbiter
// ruling for #8874: neo4j/install extract, graph/watch/w stay in core with
// local-host, and demo splits its command from its Compose assets.
func TestExtractionInventoryAppliesArbiterRuling8874(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("cli_extraction_inventory.md")
	if err != nil {
		t.Fatalf("ReadFile(cli_extraction_inventory.md) error = %v", err)
	}
	doc := string(raw)

	for _, name := range []string{"graph", "install", "neo4j", "watch", "w", "demo", "n"} {
		if strings.Contains(inventoryRow(doc, name), "DECIDE") {
			t.Fatalf("%s row still DECIDE after the arbiter ruling", name)
		}
	}

	for _, name := range []string{"install", "neo4j", "n"} {
		if row := inventoryRow(doc, name); !strings.Contains(row, "EXTRACT") {
			t.Fatalf("%s row = %q, want EXTRACT per the arbiter ruling", name, row)
		}
	}

	for _, name := range []string{"graph", "watch", "w"} {
		if row := inventoryRow(doc, name); !strings.Contains(row, "RETAIN") {
			t.Fatalf("%s row = %q, want core RETAIN with local-host per the arbiter ruling", name, row)
		}
	}

	if row := inventoryRow(doc, "demo"); !strings.Contains(row, "#8871") {
		t.Fatalf("demo row = %q, want the #8871 asset/matrix split per the arbiter ruling", row)
	}
}

func inventoryRow(doc, name string) string {
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "| `"+name+"`") {
			return line
		}
	}
	return ""
}
