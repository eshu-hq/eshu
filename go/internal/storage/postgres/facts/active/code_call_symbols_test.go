// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/facts"
	producerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/producers"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestFactStoreLoadActiveCodeCallSymbolDefinitionFactsUsesActiveGenerations(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{{
					"fact-file-1",
					"repository:repo-lib",
					"generation-lib",
					"file",
					"file:repo-lib:client.go",
					"1.0.0",
					"git",
					int64(0),
					"unknown",
					"git",
					"file:repo-lib:client.go",
					"file:///repo-lib/client.go",
					"client.go",
					time.Date(2026, time.June, 17, 9, 0, 0, 0, time.UTC),
					false,
					[]byte(`{"repo_id":"repo-lib","relative_path":"client.go","parsed_file_data":{"functions":[{"uid":"uid:lib:request","scip_symbol":"scip-go gomod github.com/acme/lib Client#Request()."}]}}`),
				}},
			},
			{}, // delta-target lookup: no delta-active scope
		},
	}
	store := factstore.NewFactStore(db)
	symbolKeys := []string{"scip-java maven org.acme/lib org.acme/Client#request()."}

	loaded, err := store.LoadActiveCodeCallSymbolDefinitionFacts(context.Background(), symbolKeys)
	if err != nil {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() error = %v, want nil", err)
	}
	if got, want := len(loaded), 1; got != want {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() len = %d, want %d", got, want)
	}
	if got, want := loaded[0].FactKind, "file"; got != want {
		t.Fatalf("FactKind = %q, want %q", got, want)
	}
	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("issued %d queries, want the corpus-wide scan plus the delta-target lookup", got)
	}
	if !reflect.DeepEqual(db.queries[0].args[0], symbolKeys) {
		t.Fatalf("symbol arg = %#v, want %#v", db.queries[0].args[0], symbolKeys)
	}
	query := db.queries[0].query
	for _, want := range []string{
		"scope.active_generation_id = fact.generation_id",
		"generation.status = 'active'",
		"fact.fact_kind = 'file'",
		"fact.is_tombstone = FALSE",
		"jsonb_typeof(parsed.pfd->'functions') = 'array'",
		"jsonb_typeof(parsed.pfd->'type_aliases') = 'array'",
		"code_definition.item->>'scip_symbol' = ANY($1::text[])",
		"code_definition.item->>'package_export_symbol' = ANY($1::text[])",
		"'package:' || (code_definition.item->>'package_id') || '#'",
		"ORDER BY fact.observed_at ASC, fact.fact_id ASC",
		"LIMIT $4",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("query missing %q:\n%s", want, query)
		}
	}
}

func TestFactStoreLoadActiveCodeCallSymbolDefinitionFactsGuardsNonArrayDefinitionPayloads(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{}, {}},
	}
	store := factstore.NewFactStore(db)

	_, err := store.LoadActiveCodeCallSymbolDefinitionFacts(
		context.Background(),
		[]string{"scip-java maven org.acme/lib org.acme/Client#request()."},
	)
	if err != nil {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("issued %d queries, want the corpus-wide scan plus the delta-target lookup", got)
	}

	query := db.queries[0].query
	for _, field := range []string{"functions", "classes", "structs", "interfaces", "type_aliases"} {
		want := "jsonb_typeof(parsed.pfd->'" + field + "') = 'array'"
		if !strings.Contains(query, want) {
			t.Fatalf("query must guard %s before jsonb_array_elements; missing %q:\n%s", field, want, query)
		}
	}
}

func TestFactStoreLoadActiveCodeCallSymbolDefinitionFactsSkipsEmptySymbols(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := factstore.NewFactStore(db)

	loaded, err := store.LoadActiveCodeCallSymbolDefinitionFacts(
		context.Background(),
		[]string{"", "   "},
	)
	if err != nil {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() error = %v, want nil", err)
	}
	if len(loaded) != 0 {
		t.Fatalf("loaded len = %d, want 0", len(loaded))
	}
	if len(db.queries) != 0 {
		t.Fatalf("queries = %d, want 0", len(db.queries))
	}
}

// codeCallGoModManifestRow stages one go.mod manifest read row: the leaf
// scans (scope_id, content, tag_outcome), content as sql.NullString (#7609
// dirty scopes arrive as NULL) with a clean tag (#7760).
func codeCallGoModManifestRow(scopeID, content string) []any {
	return []any{scopeID, sql.NullString{String: content, Valid: true}, "clean"}
}

func codeCallDefinitionScanRow(factID string) []any {
	return []any{
		factID,
		"scope:producer",
		"generation-producer",
		"file",
		"file:scope:producer:client.go",
		"1.0.0",
		"git",
		int64(0),
		"unknown",
		"git",
		"file:scope:producer:client.go",
		"file:///producer/client.go",
		"client.go",
		time.Date(2026, time.October, 9, 9, 0, 0, 0, time.UTC),
		false,
		[]byte(`{"repo_id":"scope:producer","relative_path":"client.go","parsed_file_data":{"functions":[{"uid":"uid:producer","scip_symbol":"scip-go gomod github.com/acme/lib Client#Request()."}]}}`),
	}
}

func TestFactStoreLoadActiveCodeCallSymbolDefinitionFactsAnchorsGoKeysOnModuleProducers(t *testing.T) {
	t.Parallel()

	goKey := "scip-go gomod github.com/acme/lib Client#Request()."
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				codeCallGoModManifestRow("scope:producer", "module github.com/acme/lib\n\ngo 1.24\n"),
				codeCallGoModManifestRow("scope:noise", "module github.com/acme/noise\n"),
			}},
			{rows: [][]any{codeCallDefinitionScanRow("fact-go-anchored")}},
			{}, // delta-target lookup: no delta-active scope
		},
	}
	store := factstore.NewFactStore(db)

	loaded, err := store.LoadActiveCodeCallSymbolDefinitionFacts(context.Background(), []string{goKey})
	if err != nil {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() error = %v, want nil", err)
	}
	if got, want := factIDs(loaded), []string{"fact-go-anchored"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("loaded fact ids = %#v, want %#v", got, want)
	}
	if got, want := len(db.queries), 3; got != want {
		t.Fatalf("issued %d queries, want the go.mod manifest read, the anchored scan, then the delta-target lookup", got)
	}
	if got, want := db.queries[0].query, producerstore.GoModuleManifestsQuery; got != want {
		t.Fatalf("first query is the manifest read:\n%s", got)
	}
	assertCodeCallManifestShape(t, db.queries[0].query, "relative_path = 'go.mod'", "relative_path LIKE '%/go.mod'")
	if got, want := db.queries[1].query, listAnchoredActiveCodeCallSymbolDefinitionFactsQuery; got != want {
		t.Fatalf("second query is the anchored scan:\n%s", got)
	}
	if got, want := db.queries[1].args[4], []string{"scope:producer"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("anchored scan producer scopes ($5) = %#v, want %#v", got, want)
	}
}

func TestFactStoreLoadActiveCodeCallSymbolDefinitionFactsDeduplicatesGoAnchoredAgainstCorpusScan(t *testing.T) {
	t.Parallel()

	goKey := "scip-go gomod github.com/acme/lib Client#Request()."
	otherKey := "other-namespace-key"
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// Corpus-wide scan for the other key.
			{rows: [][]any{codeCallDefinitionScanRow("fact-shared")}},
			// go.mod read, then the anchored scan for the Go key.
			{rows: [][]any{codeCallGoModManifestRow("scope:producer", "module github.com/acme/lib\n\ngo 1.24\n")}},
			{rows: [][]any{codeCallDefinitionScanRow("fact-shared")}},
			{}, // delta-target lookup: no delta-active scope
		},
	}
	store := factstore.NewFactStore(db)

	loaded, err := store.LoadActiveCodeCallSymbolDefinitionFacts(context.Background(), []string{goKey, otherKey})
	if err != nil {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() error = %v, want nil", err)
	}
	if got, want := factIDs(loaded), []string{"fact-shared"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("loaded fact ids = %#v, want %#v", got, want)
	}
	if got, want := len(db.queries), 4; got != want {
		t.Fatalf("issued %d queries, want corpus scan, go.mod read, anchored scan, then the delta-target lookup", got)
	}
}

func TestFactStoreLoadActiveCodeCallSymbolDefinitionFactsIssuesNoScanForGoKeyWithoutModuleProducer(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{codeCallGoModManifestRow("scope:noise", "module github.com/acme/noise\n")}},
			{}, // delta-target lookup: no delta-active scope
		},
	}
	store := factstore.NewFactStore(db)

	loaded, err := store.LoadActiveCodeCallSymbolDefinitionFacts(
		context.Background(), []string{"scip-go gomod fmt Printf()."},
	)
	if err != nil {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() error = %v, want nil", err)
	}
	if len(loaded) != 0 {
		t.Fatalf("loaded fact ids = %#v, want none: no stored go.mod declares the standard library", factIDs(loaded))
	}
	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("issued %d queries, want only the go.mod manifest read, no definition scan, and the delta-target lookup", got)
	}
	if got, want := db.queries[0].query, producerstore.GoModuleManifestsQuery; got != want {
		t.Fatalf("the one query is the go.mod manifest read:\n%s", got)
	}
}

// TestLoadActiveCodeCallSymbolDefinitionFactsLogsLoadSummary pins the one log
// line an operator reads at 3 AM to tell which leg made a materialization slow:
// the key counts per kind, the producer scope counts, and which legs ran.
func TestLoadActiveCodeCallSymbolDefinitionFactsLogsLoadSummary(t *testing.T) {
	logged := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{}, // corpus-wide scan for the other key
			{rows: [][]any{codeCallGoModManifestRow("scope:producer", "module github.com/acme/lib\n")}},
			{rows: [][]any{codeCallDefinitionScanRow("fact-go")}},
			{}, // delta-target lookup: no delta-active scope
		},
	}
	_, err := factstore.NewFactStore(db).LoadActiveCodeCallSymbolDefinitionFacts(context.Background(), []string{
		"scip-java maven org.acme/lib org.acme/Client#request().",
		"scip-go gomod github.com/acme/lib Client#Request().",
		"scip-go gomod fmt Printf().",
	})
	if err != nil {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts() error = %v, want nil", err)
	}
	for _, want := range []string{
		"msg=\"code call symbol definition load\"",
		"outcome=ok",
		"other_key_count=1",
		"package_key_count=0",
		"go_key_count=2",
		"package_producer_scope_count=0",
		"go_producer_scope_count=1",
		"other_scan_duration_seconds=",
		"go_leg_duration_seconds=",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("load log is missing %q:\n%s", want, logged.String())
		}
	}
}

// TestLoadActiveCodeCallSymbolDefinitionFactsLogsLoadFailure pins that a failed
// load still logs its summary, marked as an error, so an operator does not read
// a zero producer scope count on a failed manifest read as "no producer".
func TestLoadActiveCodeCallSymbolDefinitionFactsLogsLoadFailure(t *testing.T) {
	logged := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{err: errors.New("manifest read failed")}},
	}
	_, err := factstore.NewFactStore(db).LoadActiveCodeCallSymbolDefinitionFacts(context.Background(), []string{
		"scip-go gomod github.com/acme/lib Client#Request().",
	})
	if err == nil {
		t.Fatal("LoadActiveCodeCallSymbolDefinitionFacts() error = nil, want the manifest read error")
	}
	for _, want := range []string{
		"msg=\"code call symbol definition load\"",
		"outcome=error",
		"go_key_count=1",
		"manifest read failed",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("load log is missing %q:\n%s", want, logged.String())
		}
	}
}

// TestWidenAnchoredLegBaseScopes pins the #10182 base binding: an anchored
// leg unions its producers with the baselined targets and records the width,
// the corpus-wide unanchored leg keeps its nil binding, and a union leg that
// already binds the union scopes is a no-op.
func TestWidenAnchoredLegBaseScopes(t *testing.T) {
	t.Parallel()

	anchoredWidth := 0
	legs := []codeCallSymbolDefinitionLeg{
		{keys: []string{"package:alpha-pkg#Widget"}, producerScopeIDs: []string{"scope:b"}, baseScopes: &anchoredWidth},
		{keys: []string{"scip-java key"}, baseQuery: "unanchored"},
		{keys: []string{"package:gone-pkg#Gone"}, producerScopeIDs: []string{"scope:a", "scope:b"}},
	}
	widenAnchoredLegBaseScopes(legs, []string{"scope:b", "scope:a"})
	if got, want := legs[0].producerScopeIDs, []string{"scope:a", "scope:b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("anchored leg scopes = %#v, want %#v", got, want)
	}
	if got, want := anchoredWidth, 2; got != want {
		t.Fatalf("anchored leg base width = %d, want %d", got, want)
	}
	if legs[1].producerScopeIDs != nil {
		t.Fatalf("unanchored leg scopes = %#v, want nil (no binding to widen)", legs[1].producerScopeIDs)
	}
	if got, want := legs[2].producerScopeIDs, []string{"scope:a", "scope:b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("union leg scopes = %#v, want %#v (already the union set)", got, want)
	}
}

// vendoredUnionRow builds one union-leg base row at path carrying one
// function definition with packageID, the shape
// excludeVendoredUnionBaseRows decides on.
func vendoredUnionRow(factID, path, packageID string) facts.Envelope {
	return facts.Envelope{
		FactID:  factID,
		ScopeID: "scope",
		Payload: map[string]any{
			"relative_path": path,
			"parsed_file_data": map[string]any{
				"functions": []any{map[string]any{"package_id": packageID}},
			},
		},
	}
}

// TestExcludeVendoredUnionBaseRows pins the #10204 narrowing: npm-vendored
// rows drop, publishable paths stay, composer rows under node_modules stay
// when queried (ComposerManifestsQuery has no node_modules exclusion), and
// rows without positive vendored evidence stay, including vendored-path rows
// with unparseable or definition-less payloads (fail open, #10204 P2).
func TestExcludeVendoredUnionBaseRows(t *testing.T) {
	t.Parallel()

	npmKeys := []string{"package:alpha-pkg#Widget"}
	composerKeys := []string{"package:acme/widget#Widget"}
	// newRows rebuilds the table per query: excludeVendoredUnionBaseRows
	// filters in place (kept := page[:0]), so reusing one slice across the
	// npm and composer queries would read stale backing-array rows.
	newRows := func() []facts.Envelope {
		return []facts.Envelope{
			vendoredUnionRow("legit", "src/widget.js", "alpha-pkg"),
			vendoredUnionRow("vendored", "node_modules/alpha-pkg/src/widget.js", "alpha-pkg"),
			vendoredUnionRow("vendored-backup", "node_modules.bak/alpha-pkg/src/widget.js", "alpha-pkg"),
			vendoredUnionRow("vendored-case", "Node_Modules-old/alpha-pkg/src/widget.js", "alpha-pkg"),
			vendoredUnionRow("composer", "node_modules/acme-widget/src/widget.php", "acme/widget"),
			vendoredUnionRow("scoped", "node_modules/@acme/widget/src/widget.js", "@acme/widget"),
			vendoredUnionRow("file-named-vendored", "src/node_modules", "alpha-pkg"),
			vendoredUnionRow("vendored-empty-package-id", "node_modules/alpha-pkg/src/widget.js", ""),
			{FactID: "no-payload", ScopeID: "scope"},
			{
				FactID:  "vendored-unparseable",
				ScopeID: "scope",
				Payload: map[string]any{
					"relative_path":    "node_modules/alpha-pkg/src/widget.js",
					"parsed_file_data": "not-an-object",
				},
			},
			{
				FactID:  "vendored-empty-defs",
				ScopeID: "scope",
				Payload: map[string]any{
					"relative_path":    "node_modules/alpha-pkg/src/widget.js",
					"parsed_file_data": map[string]any{"functions": []any{}},
				},
			},
		}
	}
	rows := newRows()
	got := excludeVendoredUnionBaseRows(rows, npmKeys)
	var ids []string
	for _, env := range got {
		ids = append(ids, env.FactID)
	}
	for _, want := range []string{
		"legit", "file-named-vendored", "no-payload",
		"vendored-unparseable", "vendored-empty-defs", "vendored-empty-package-id",
	} {
		found := false
		for _, id := range ids {
			found = found || id == want
		}
		if !found {
			t.Fatalf("kept rows = %v, want it to contain %q", ids, want)
		}
	}
	for _, dropped := range []string{"vendored", "vendored-backup", "vendored-case", "composer", "scoped"} {
		for _, id := range ids {
			if id == dropped {
				t.Fatalf("kept rows = %v, want %q dropped (npm query, no composer keep-out)", ids, dropped)
			}
		}
	}

	composerGot := excludeVendoredUnionBaseRows(newRows(), composerKeys)
	kept := false
	for _, env := range composerGot {
		kept = kept || env.FactID == "composer"
	}
	if !kept {
		t.Fatalf("composer query kept %d rows, want the queried composer row kept", len(composerGot))
	}
}
