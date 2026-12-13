// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Ledger files. httpScalarRoutesFile is the HTTP gate's scalar allowlist: an
// MCP scalar tool must be backed by a route on it.
const (
	scalarToolsFile      = "testdata/scalar_tools.json"
	pendingToolsFile     = "testdata/pending_tools.json"
	limitAliasesFile     = "testdata/limit_aliases.json"
	contAliasesFile      = "testdata/continuation_aliases.json"
	httpScalarRoutesFile = "../../query/openapi/conformance/testdata/scalar_routes.json"
)

// scalarTool is one scalar-only allowlist row: the HTTP route the tool calls
// (measured through the real transport) and why the tool returns no list.
// Fields are declared in key order so the canonical encoding is sorted.
type scalarTool struct {
	BackingRoute string `json:"backing_route"`
	Reason       string `json:"reason"`
}

// limitAlias names the page-size argument of a tool that does not call it
// limit.
type limitAlias struct {
	Param  string `json:"param"`
	Reason string `json:"reason"`
}

// continuationAlias names the continuation argument of a tool that resumes
// by an argument other than cursor, offset, rank_cursor, or after_*. The
// aliased argument must be a declared integer with minimum >= 0.
type continuationAlias struct {
	Param  string `json:"param"`
	Reason string `json:"reason"`
}

// toolLedgers is everything the tool gate classifies against.
type toolLedgers struct {
	scalar        map[string]scalarTool
	pending       map[string][]string
	aliases       map[string]limitAlias
	continuations map[string]continuationAlias
	httpScalar    map[string]bool
}

// loadToolLedgers reads the MCP ledgers (canonical form required) and the
// HTTP scalar allowlist keys.
func loadToolLedgers(t *testing.T) toolLedgers {
	t.Helper()
	var out toolLedgers
	readCanonical(t, scalarToolsFile, &out.scalar)
	readCanonical(t, pendingToolsFile, &out.pending)
	readCanonical(t, limitAliasesFile, &out.aliases)
	readCanonical(t, contAliasesFile, &out.continuations)
	raw, err := os.ReadFile(filepath.FromSlash(httpScalarRoutesFile))
	if err != nil {
		t.Fatalf("read %s: %v", httpScalarRoutesFile, err)
	}
	var routes map[string]json.RawMessage
	if err := json.Unmarshal(raw, &routes); err != nil {
		t.Fatalf("decode %s: %v", httpScalarRoutesFile, err)
	}
	out.httpScalar = map[string]bool{}
	for route := range routes {
		out.httpScalar[route] = true
	}
	return out
}

// readCanonical decodes path into v (unknown fields rejected) and requires
// the file to equal its canonical json.MarshalIndent form.
func readCanonical(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	canonical, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("re-encode %s: %v", path, err)
	}
	if !bytes.Equal(raw, append(canonical, '\n')) {
		t.Fatalf("%s is not canonical JSON (sorted keys, two-space indent, trailing newline)", path)
	}
}
