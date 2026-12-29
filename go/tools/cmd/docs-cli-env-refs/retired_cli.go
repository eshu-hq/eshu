// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "strings"

// retiredSatelliteCLICommands lists top-level user-facing commands moved from
// core `go/cmd/eshu` to the satellite CLIs (`eshu-hq/eshu-cli` in #9671, and
// the local workspace surface excised with the Wave 2 pure-Go core: the
// `graph`, `local`, and `mcp` start/setup commands the eshu-admin binary no
// longer carries). Public documentation may still cite these satellite
// commands (the satellites install as the `eshu` binary); core's
// `docs-cli-env-refs` skips flag lookup for them when they are absent from
// the built core binary while still verifying every retained core command
// and failing closed on unknown commands.
var retiredSatelliteCLICommands = map[string]bool{
	"add-package":              true,
	"analyze":                  true,
	"answer-quality-scorecard": true,
	"assistant":                true,
	"change":                   true,
	"clean":                    true,
	"competitive-parity":       true,
	"config":                   true,
	"delete":                   true,
	"demo":                     true,
	"demo-benchmark":           true,
	"docs":                     true,
	"doctor":                   true,
	"ecosystem":                true,
	"evidence":                 true,
	"evidence-packet-dogfood":  true,
	"finalize":                 true,
	"find":                     true,
	"first-run":                true,
	"first-run-benchmark":      true,
	"freshness":                true,
	"graph":                    true,
	"hosted-onboard":           true,
	"hosted-setup":             true,
	"i":                        true,
	"index-status":             true,
	"investigation":            true,
	"list":                     true,
	"local":                    true,
	"ls":                       true,
	"m":                        true,
	"map":                      true,
	"mcp":                      true,
	"n":                        true,
	"neo4j":                    true,
	"playbooks":                true,
	"query":                    true,
	"report":                   true,
	"rm":                       true,
	"scan":                     true,
	"service-report":           true,
	"start":                    true,
	"stats":                    true,
	"trace":                    true,
	"unwatch":                  true,
	"vuln-scan":                true,
	"watching":                 true,
	"workspace":                true,
}

// retiredSatelliteCLISubcommands lists subcommands under a retained top-level
// command that moved to `eshu-hq/eshu-cli` (#9671).
var retiredSatelliteCLISubcommands = map[string]bool{
	"mcp/setup": true,
	"mcp/tools": true,
}

func isRetiredSatelliteCLICommand(command string, knownFlags map[string]map[string]struct{}) bool {
	if command == "" {
		return false
	}
	parts := strings.Split(command, "/")
	if _, inTree := knownFlags[parts[0]]; inTree {
		if len(parts) >= 2 {
			two := parts[0] + "/" + parts[1]
			if _, inTreeSub := knownFlags[two]; !inTreeSub && retiredSatelliteCLISubcommands[two] {
				return true
			}
		}
		return false
	}
	return retiredSatelliteCLICommands[parts[0]]
}
