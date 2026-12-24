// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package askwiring

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/toolcatalog"
)

// TestToolsetExcludingAsk_NoAskTool asserts that toolsetExcludingAsk never
// includes a tool named "ask" in the engine toolset. Including "ask" would
// allow the engine to call POST /api/v0/ask in-process during an Ask session,
// recursively invoking itself until the provider context deadline fires.
func TestToolsetExcludingAsk_NoAskTool(t *testing.T) {
	t.Parallel()

	tools := toolsetExcludingAsk(nil)

	for _, tool := range tools {
		if tool.Name == "ask" {
			t.Fatalf("engine toolset contains tool %q; toolsetExcludingAsk must exclude it to prevent recursive engine invocation", tool.Name)
		}
	}
}

// TestToolsetExcludingAsk_ContainsReadTools asserts that toolsetExcludingAsk
// returns a non-empty toolset with expected read-only tool names present.
// This guards against accidentally filtering too broadly.
func TestToolsetExcludingAsk_ContainsReadTools(t *testing.T) {
	t.Parallel()

	tools := toolsetExcludingAsk(nil)

	if len(tools) == 0 {
		t.Fatal("toolsetExcludingAsk returned an empty toolset; expected all read-only tools except ask")
	}

	// Spot-check a few well-known read-only tools are still present.
	required := []string{"find_code", "find_symbol", "get_capability_catalog"}
	byName := make(map[string]bool, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = true
	}
	for _, name := range required {
		if !byName[name] {
			t.Errorf("toolsetExcludingAsk: expected read tool %q to be present, but it is missing", name)
		}
	}
}

// TestToolsetExcludingAsk_MirrorsToolcatalog pins the #13258 wiring: the
// engine toolset is built from query/toolcatalog's ReadOnlyTools (the
// successor to the retired internal/mcp surface), with exactly the "ask"
// tool removed and no other tool added or dropped.
func TestToolsetExcludingAsk_MirrorsToolcatalog(t *testing.T) {
	t.Parallel()

	want := make(map[string]bool)
	askAdvertised := false
	for _, def := range toolcatalog.ReadOnlyTools() {
		if def.Name == "ask" {
			askAdvertised = true
			continue
		}
		want[def.Name] = true
	}
	if !askAdvertised {
		t.Fatal("toolcatalog.ReadOnlyTools() no longer advertises \"ask\"; the exclusion this test pins is no longer exercised")
	}

	tools := toolsetExcludingAsk(nil)
	if len(tools) != len(want) {
		t.Fatalf("toolsetExcludingAsk returned %d tools, want %d (toolcatalog read-only tools minus ask)", len(tools), len(want))
	}
	for _, tool := range tools {
		if !want[tool.Name] {
			t.Errorf("toolsetExcludingAsk returned tool %q, which toolcatalog does not advertise as read-only (or is ask)", tool.Name)
		}
		delete(want, tool.Name)
	}
	for missing := range want {
		t.Errorf("toolsetExcludingAsk dropped toolcatalog read-only tool %q", missing)
	}
}
