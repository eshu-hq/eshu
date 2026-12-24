// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Ledger files. They are JSON so the MCP conformance package and a
// merge-base shrink check can read the same bytes this package gates.
const (
	scalarRoutesFile  = "testdata/scalar_routes.json"
	pendingRoutesFile = "testdata/pending_routes.json"
	limitAliasesFile  = "testdata/limit_aliases.json"
	contAliasesFile   = "testdata/continuation_aliases.json"
	routeChannelsFile = "testdata/route_channels.json"
)

// scalarCategories are the only reasons a read route may skip list
// pagination.
var scalarCategories = []string{
	"bounded_composite",
	"compute_over_request",
	"count",
	"non_json_document",
	"single_item",
	"status_probe",
	"windowed_single_item",
}

// scalarEntry is one scalar-only allowlist row. Arrays pins the array
// properties measured in the 200 schema; Bound cites the repo-relative
// file:line (legacy rows) or file#Symbol (new rows) that caps them and is
// required when Arrays is non-empty.
//
// Fields are declared in key order so the canonical encoding is sorted.
type scalarEntry struct {
	Arrays   []string `json:"arrays"`
	Bound    string   `json:"bound,omitempty"`
	Category string   `json:"category"`
	Reason   string   `json:"reason"`
}

// limitAlias names the page-size input of a surface that does not call it
// limit. The aliased input meets the same bounded-integer rule.
type limitAlias struct {
	Param  string `json:"param"`
	Reason string `json:"reason"`
}

// continuationAlias names the continuation input of a surface that resumes
// by an input other than cursor, offset, rank_cursor, or after_*. The aliased
// input must be a declared integer with minimum >= 0.
type continuationAlias struct {
	Param  string `json:"param"`
	Reason string `json:"reason"`
}

// ledgers is everything the gate classifies against.
type ledgers struct {
	scalar        map[string]scalarEntry
	pending       map[string][]string
	aliases       map[string]limitAlias
	continuations map[string]continuationAlias
}

// loadLedgers reads the four ledger files and fails when any is not in
// canonical form (sorted keys, two-space indent, trailing newline), so a
// review diff of a ledger is always a minimal, sorted change.
func loadLedgers(t *testing.T) ledgers {
	t.Helper()
	var out ledgers
	readCanonical(t, scalarRoutesFile, &out.scalar)
	readCanonical(t, pendingRoutesFile, &out.pending)
	readCanonical(t, limitAliasesFile, &out.aliases)
	readCanonical(t, contAliasesFile, &out.continuations)
	return out
}

// loadOwnership loads the canonical "METHOD /path" -> channel map.
func loadOwnership(t *testing.T) map[string]string {
	t.Helper()
	var out map[string]string
	readCanonical(t, routeChannelsFile, &out)
	if len(out) == 0 {
		t.Fatalf("%s has no route rows", routeChannelsFile)
	}
	return out
}

// readCanonical decodes path into v and requires the file to equal its own
// canonical re-encoding.
func readCanonical(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := decodeStrict(raw, v); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	canonical, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("re-encode %s: %v", path, err)
	}
	if !bytes.Equal(raw, append(canonical, '\n')) {
		t.Fatalf("%s is not canonical JSON (sorted keys, two-space indent, trailing newline); rewrite it with json.MarshalIndent", path)
	}
}

// decodeStrict rejects unknown fields so a typo in a ledger row fails.
func decodeStrict(raw []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(v)
}

// sortedCopy returns a sorted copy of values.
func sortedCopy(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}
