// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package capabilitycatalog

import (
	"path/filepath"
	"strings"
	"testing"
)

// writeDelegatedMatrix writes a one-row matrix that declares stores.
func writeDelegatedMatrix(t *testing.T, stores string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "capability-matrix.v1.yaml"), `
capabilities:
  - capability: ask.natural_language_answer
    tools: [ask]
    answering_stores: `+stores+`
    profiles: {production: {status: supported, max_truth_level: derived}}
`)
	return dir
}

// TestLoadMatrixAcceptsDelegatedAlone is the GREEN half of the delegated
// token: a row that declares exactly [delegated] loads and keeps its token.
func TestLoadMatrixAcceptsDelegatedAlone(t *testing.T) {
	t.Parallel()

	matrix, err := LoadMatrix(writeDelegatedMatrix(t, "[delegated]"))
	if err != nil {
		t.Fatalf("LoadMatrix([delegated]): %v", err)
	}
	if got := matrix.Capabilities[0].AnsweringStores; len(got) != 1 || got[0] != AnsweringStoreDelegated {
		t.Fatalf("answering stores = %v, want [%s]", got, AnsweringStoreDelegated)
	}
}

// TestLoadMatrixRejectsDelegatedMixedWithAStore is the RED half: delegated
// means the handler reads no store itself, so naming it beside any other
// token (a store, status_fixed, or itself twice) is a contradiction and a hard
// load error, in either order.
func TestLoadMatrixRejectsDelegatedMixedWithAStore(t *testing.T) {
	t.Parallel()

	for _, stores := range []string{
		"[delegated, graph]",
		"[graph, delegated]",
		"[delegated, status_fixed]",
		"[delegated, read_table:ingestion_scopes]",
		"[delegated, delegated]",
	} {
		_, err := LoadMatrix(writeDelegatedMatrix(t, stores))
		if err == nil {
			t.Errorf("LoadMatrix(%s) error = nil, want a delegated-must-stand-alone error", stores)
			continue
		}
		if !strings.Contains(err.Error(), "delegated") {
			t.Errorf("LoadMatrix(%s) error = %q, want it to name delegated", stores, err)
		}
	}
}
