// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialization

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	codecall "github.com/eshu-hq/eshu/go/internal/reducer/code/call"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// deltaCalleeMovedRepoEnvelope builds the repository fact for the #10023
// gap 2 scenario: on a delta generation only bar.py (the callee, moved) and
// baz.py changed; foo.py (a caller of bar) and qux.py did not.
func deltaCalleeMovedRepoEnvelope(delta bool) facts.Envelope {
	payload := map[string]any{
		"repo_id":       "repo-a",
		"source_run_id": "run-a",
		"graph_id":      "repo-a",
		"graph_kind":    "repository",
		"name":          "repo-a",
		"path":          "/repo",
	}
	if delta {
		payload["delta_generation"] = true
		payload["delta_relative_paths"] = []string{"bar.py", "baz.py"}
	}
	return facts.Envelope{FactKind: factload.FactKindRepository, Payload: payload}
}

// deltaCalleeMovedFileEnvelope builds one Python file fact with SCIP calls
// for the #10023 gap 2 scenario.
func deltaCalleeMovedFileEnvelope(
	relPath string,
	functions []any,
	calls []any,
) facts.Envelope {
	fileData := map[string]any{
		"path":      relPath,
		"functions": functions,
	}
	if len(calls) > 0 {
		fileData["function_calls_scip"] = calls
	}
	return facts.Envelope{
		FactKind: factload.FactKindFile,
		Payload: map[string]any{
			"repo_id":          "repo-a",
			"relative_path":    relPath,
			"parsed_file_data": fileData,
		},
	}
}

// deltaCalleeMovedSCIPCall builds one SCIP call edge between Python symbols.
func deltaCalleeMovedSCIPCall(
	callerFile string,
	callerLine int,
	callerSymbol string,
	calleeFile string,
	calleeLine int,
	calleeSymbol string,
) map[string]any {
	return map[string]any{
		"caller_file":   callerFile,
		"caller_line":   callerLine,
		"caller_symbol": callerSymbol,
		"callee_file":   calleeFile,
		"callee_line":   calleeLine,
		"callee_symbol": calleeSymbol,
	}
}

// deltaCalleeMovedBarFile is the changed callee file: bar moved to line 40,
// so it carries a new content-entity id, and bar itself calls qux.
func deltaCalleeMovedBarFile() facts.Envelope {
	return deltaCalleeMovedFileEnvelope(
		"bar.py",
		[]any{
			map[string]any{"name": "bar", "line_number": 40, "uid": "entity:bar-new"},
		},
		[]any{
			deltaCalleeMovedSCIPCall("bar.py", 40, "pkg/bar#bar().", "qux.py", 1, "pkg/qux#qux()."),
		},
	)
}

// deltaCalleeMovedBazFile is a co-changed caller of the moved callee.
func deltaCalleeMovedBazFile() facts.Envelope {
	return deltaCalleeMovedFileEnvelope(
		"baz.py",
		[]any{
			map[string]any{"name": "baz", "line_number": 10, "uid": "entity:baz"},
		},
		[]any{
			deltaCalleeMovedSCIPCall("baz.py", 10, "pkg/baz#baz().", "bar.py", 40, "pkg/bar#bar()."),
		},
	)
}

// deltaCalleeMovedFooFile is the unchanged caller: it calls bar, but its
// file fact exists only in the base/full generation, never in the delta.
func deltaCalleeMovedFooFile() facts.Envelope {
	return deltaCalleeMovedFileEnvelope(
		"foo.py",
		[]any{
			map[string]any{
				"name": "handle", "line_number": 5, "uid": "entity:foo-handle",
				"scip_symbol": "pkg/foo#handle().",
			},
		},
		[]any{
			deltaCalleeMovedSCIPCall("foo.py", 5, "pkg/foo#handle().", "bar.py", 40, "pkg/bar#bar()."),
		},
	)
}

// deltaCalleeMovedQuxFile is the unchanged definition bar calls; the
// active symbol-definition overlay can return it because bar's changed
// file references its symbol key.
func deltaCalleeMovedQuxFile() facts.Envelope {
	return deltaCalleeMovedFileEnvelope(
		"qux.py",
		[]any{
			map[string]any{
				"name": "qux", "line_number": 1, "uid": "entity:qux",
				"scip_symbol": "pkg/qux#qux().",
			},
		},
		nil,
	)
}

// deltaCalleeMovedIntent is the code_call_materialization work item for the
// gap 2 scenario, on a delta or a full generation.
func deltaCalleeMovedIntent(now time.Time, generationID string) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-code-call-delta-callee-moved",
		ScopeID:      "scope-1",
		GenerationID: generationID,
		SourceSystem: "git",
		Domain:       reducercontract.DomainCodeCallMaterialization,
		Cause:        "parser follow-up required",
		EnqueuedAt:   now,
		AvailableAt:  now,
		Status:       reducercontract.IntentStatusPending,
	}
}

// deltaCalleeMovedEdgeRows returns the CALLS edge rows among emitted rows.
func deltaCalleeMovedEdgeRows(rows []sharedintent.Row) []sharedintent.Row {
	var edges []sharedintent.Row
	for _, row := range rows {
		if row.Payload["evidence_source"] == codecall.EvidenceSource {
			edges = append(edges, row)
		}
	}
	return edges
}

// TestCodeCallMaterializationHandlerDeltaCalleeMovedBoundsUnchangedCaller
// pins the #10023 gap 2 contract. Its failing-first form asserted the delta
// pass rewrites foo -> bar-new in the same pass; that failed, because the
// pass never loads foo.py:
//
//   - the delta generation carries only the changed files (bar.py, baz.py);
//   - the #10003 row 1 overlay (LoadActiveCodeCallSymbolDefinitionFacts)
//     returns definition facts for keys referenced BY those changed files
//     (bar, qux), never caller files that reference a changed definition,
//     and neither FactLoader nor the symbol loader exposes a reverse
//     caller read the handler could bound a fix on.
//
// What the delta pass does guarantee, and this test proves:
//
//   - edges sourced in changed files rewrite in-pass onto the new callee
//     entity (baz -> bar-new co-changed caller; bar-new -> qux via the
//     overlay's unchanged definition);
//   - no row is emitted for the unchanged caller, so nothing rewrites its
//     edge onto a guessed target;
//   - the file-scoped refresh carries only the changed paths, so the
//     caller-anchored delta retract (source.path IN delta_file_paths in
//     the edge writer) cannot delete the unchanged caller's edges either.
//
// The unchanged caller's inbound edge is therefore stale-or-missing (the
// old callee node's own lifecycle decides which) until the repository's
// next full generation, proven by
// TestCodeCallMaterializationHandlerFullGenerationHealsCalleeMovedEdge.
func TestCodeCallMaterializationHandlerDeltaCalleeMovedBoundsUnchangedCaller(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 7, 10, 0, 0, 0, time.UTC)
	loader := &keyFilteringSymbolLoader{
		primary: []facts.Envelope{
			deltaCalleeMovedRepoEnvelope(true),
			deltaCalleeMovedBarFile(),
			deltaCalleeMovedBazFile(),
		},
		base: []facts.Envelope{
			deltaCalleeMovedFooFile(),
			deltaCalleeMovedQuxFile(),
		},
	}
	writer := &recordingCodeCallIntentWriter{}
	handler := Handler{FactLoader: loader, IntentWriter: writer}

	result, err := handler.Handle(
		context.Background(), deltaCalleeMovedIntent(now, "gen-delta"),
	)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result.Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}

	// The overlay is asked only for definitions the changed files reference:
	// bar (from baz) and qux (from bar). Foo's own definition key is never
	// requested, so foo.py cannot enter the pass as a caller.
	if got, want := loader.calls, 1; got != want {
		t.Fatalf("active symbol loader calls = %d, want %d", got, want)
	}
	if len(loader.requested) != 1 {
		t.Fatalf("requested key batches = %#v, want exactly one batch", loader.requested)
	}
	requested := make(map[string]struct{})
	for _, key := range loader.requested[0] {
		requested[key] = struct{}{}
	}
	for _, want := range []string{"pkg/bar#bar().", "pkg/qux#qux()."} {
		if _, ok := requested[want]; !ok {
			t.Fatalf("requested keys = %#v, want it to hold %q", loader.requested[0], want)
		}
	}
	if _, ok := requested["pkg/foo#handle()."]; ok {
		t.Fatalf("requested keys = %#v, must not hold the unchanged caller key", loader.requested[0])
	}

	edges := deltaCalleeMovedEdgeRows(writer.rows)
	gotEdges := make(map[string]sharedintent.Row, len(edges))
	for _, edge := range edges {
		caller, _ := edge.Payload["caller_entity_id"].(string)
		callee, _ := edge.Payload["callee_entity_id"].(string)
		gotEdges[caller+"->"+callee] = edge
		if caller == "entity:foo-handle" {
			t.Fatalf("delta pass emitted an unchanged-caller row: %#v", edge)
		}
	}
	if got, want := len(edges), 2; got != want {
		t.Fatalf("code-call edge rows = %d, want %d; rows=%#v", got, want, writer.rows)
	}
	if edge, ok := gotEdges["entity:baz->entity:bar-new"]; !ok {
		t.Fatalf("co-changed caller baz -> bar-new missing; edges=%#v", gotEdges)
	} else if got, want := edge.PartitionKey, codecall.RefreshPartitionKeyForDelta("repo-a", []string{"baz.py"}); got != want {
		t.Fatalf("baz edge PartitionKey = %q, want caller-file-scoped %q", got, want)
	}
	if edge, ok := gotEdges["entity:bar-new->entity:qux"]; !ok {
		t.Fatalf("changed callee bar-new -> qux (overlay definition) missing; edges=%#v", gotEdges)
	} else if got, want := edge.PartitionKey, codecall.RefreshPartitionKeyForDelta("repo-a", []string{"bar.py"}); got != want {
		t.Fatalf("bar edge PartitionKey = %q, want caller-file-scoped %q", got, want)
	}

	// The refresh scope is exactly the changed paths. Foo's path is absent,
	// so the caller-anchored retract leaves every foo-sourced edge alone.
	refreshPaths := map[string]struct{}{}
	refreshes := 0
	for _, row := range writer.rows {
		if row.ProjectionDomain != reducercontract.DomainCodeCalls || row.Payload["intent_type"] != "repo_refresh" {
			continue
		}
		refreshes++
		for _, filePath := range payloadcore.SemanticPayloadStringSlice(row.Payload, "delta_file_paths") {
			refreshPaths[filePath] = struct{}{}
		}
	}
	if got, want := refreshes, 1; got != want {
		t.Fatalf("code_calls refresh rows = %d, want %d", got, want)
	}
	wantPaths := map[string]struct{}{"/repo/bar.py": {}, "/repo/baz.py": {}}
	if !reflect.DeepEqual(refreshPaths, wantPaths) {
		t.Fatalf("refresh delta_file_paths = %#v, want %#v (unchanged foo.py excluded)", refreshPaths, wantPaths)
	}
}

// TestCodeCallMaterializationHandlerFullGenerationHealsCalleeMovedEdge
// proves the #10023 gap 2 self-heal through the real handler: the next
// full generation carries every file fact, so the unchanged caller's edge
// is re-emitted onto the moved callee's new entity and the refresh scope
// covers the caller's file, letting the caller-anchored retract and
// rewrite land together. This is the pass the reconcile sweep (default
// 24h) or POST /api/v0/admin/reindex forces.
func TestCodeCallMaterializationHandlerFullGenerationHealsCalleeMovedEdge(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 7, 11, 0, 0, 0, time.UTC)
	writer := &recordingCodeCallIntentWriter{}
	handler := Handler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			deltaCalleeMovedRepoEnvelope(false),
			deltaCalleeMovedBarFile(),
			deltaCalleeMovedBazFile(),
			deltaCalleeMovedFooFile(),
			deltaCalleeMovedQuxFile(),
		}},
		IntentWriter: writer,
	}

	result, err := handler.Handle(
		context.Background(), deltaCalleeMovedIntent(now, "gen-full"),
	)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result.Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}

	found := false
	for _, edge := range deltaCalleeMovedEdgeRows(writer.rows) {
		if edge.Payload["caller_entity_id"] == "entity:foo-handle" &&
			edge.Payload["callee_entity_id"] == "entity:bar-new" {
			found = true
		}
	}
	if !found {
		t.Fatalf("full generation did not re-emit foo -> bar-new; rows=%#v", writer.rows)
	}

	coverFoo := false
	wholeScope := false
	for _, row := range writer.rows {
		if row.ProjectionDomain != reducercontract.DomainCodeCalls || row.Payload["intent_type"] != "repo_refresh" {
			continue
		}
		paths := payloadcore.SemanticPayloadStringSlice(row.Payload, "delta_file_paths")
		if len(paths) == 0 {
			wholeScope = true
			continue
		}
		for _, filePath := range paths {
			if filePath == "/repo/foo.py" {
				coverFoo = true
			}
		}
	}
	if !coverFoo && !wholeScope {
		t.Fatalf("full-generation refresh covers neither foo.py nor the whole scope; rows=%#v", writer.rows)
	}
}
