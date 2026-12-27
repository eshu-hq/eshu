// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import "testing"

func TestDefaultRegistryIncludesLocalMCPBridgeVars(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"ESHU_MCP_BIN", "ESHU_LOCAL_INDEXER_BIN"} {
		entry, ok := Default().Lookup(name)
		if !ok {
			t.Fatalf("%s missing from default registry", name)
		}
		if entry.Type != VarString {
			t.Fatalf("%s type = %q, want %q", name, entry.Type, VarString)
		}
		if entry.Description == "" {
			t.Fatalf("%s description must not be empty", name)
		}
	}
}
