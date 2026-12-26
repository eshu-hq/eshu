// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package summary

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/parsercontract/analysis/interproc"
	parsed "github.com/eshu-hq/eshu-sdk/parsercontract/analysis/summary"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// stubCodeFunctionSummaryLoader returns raw code_function_summary envelopes
// built from its effects/graphIDs fields; the handler decodes them through the
// typed contracts seam. The graphIDs field lets a test attach a graph_uid to a
// function id so the graph-id view (which reads the same facts) resolves it.
type stubCodeFunctionSummaryLoader struct {
	effects  map[parsed.FunctionID]parsed.Effects
	graphIDs map[parsed.FunctionID]string
}

func (l stubCodeFunctionSummaryLoader) LoadCodeFunctionSummaryFacts(
	context.Context, string, string,
) ([]facts.Envelope, error) {
	return l.summaryEnvelopes(), nil
}

// summaryEnvelopes builds one code_function_summary envelope per FunctionID in
// effects (union'd with graphIDs so a graph-id-only function still emits a
// fact), carrying the reconstructed effect lists a real payload would hold.
func (l stubCodeFunctionSummaryLoader) summaryEnvelopes() []facts.Envelope {
	ids := make(map[parsed.FunctionID]struct{})
	for id := range l.effects {
		ids[id] = struct{}{}
	}
	for id := range l.graphIDs {
		ids[id] = struct{}{}
	}
	envelopes := make([]facts.Envelope, 0, len(ids))
	for id := range ids {
		payload := map[string]any{"function_id": string(id)}
		if uid, ok := l.graphIDs[id]; ok {
			payload["graph_uid"] = uid
		}
		eff := l.effects[id]
		if len(eff.ParamToReturn) > 0 {
			ret := make([]any, 0, len(eff.ParamToReturn))
			for _, p := range eff.ParamToReturn {
				ret = append(ret, float64(p))
			}
			payload["param_to_return"] = ret
		}
		if len(eff.SourceToReturn) > 0 {
			src := make([]any, 0, len(eff.SourceToReturn))
			for _, s := range eff.SourceToReturn {
				src = append(src, s)
			}
			payload["source_to_return"] = src
		}
		if len(eff.ParamToSink) > 0 {
			sinks := make([]any, 0, len(eff.ParamToSink))
			for _, s := range eff.ParamToSink {
				sinks = append(sinks, map[string]any{"param": float64(s.Param), "sink_kind": s.SinkKind})
			}
			payload["param_to_sink"] = sinks
		}
		if len(eff.ParamToCallArg) > 0 {
			flows := make([]any, 0, len(eff.ParamToCallArg))
			for _, f := range eff.ParamToCallArg {
				flows = append(flows, map[string]any{"callee": string(f.Callee), "param": float64(f.Param), "arg": float64(f.Arg)})
			}
			payload["param_to_call_arg"] = flows
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID:   "summary:" + string(id),
			FactKind: code.FunctionSummaryFactKind,
			Payload:  payload,
		})
	}
	return envelopes
}

type recordingCodeFunctionSummaryWriter struct {
	calls           int
	upsertCalls     int
	replaceCalls    int
	previous        parsed.Snapshot
	snapshot        parsed.Snapshot
	replaceSnapshot parsed.Snapshot
	replaceRepo     string
	updatedAt       time.Time
}

func (w *recordingCodeFunctionSummaryWriter) LoadSnapshot(context.Context) (parsed.Snapshot, error) {
	return w.previous, nil
}

func (w *recordingCodeFunctionSummaryWriter) UpsertSnapshot(_ context.Context, snap parsed.Snapshot, updatedAt time.Time) error {
	w.calls++
	w.upsertCalls++
	w.snapshot = snap
	w.updatedAt = updatedAt
	return nil
}

func (w *recordingCodeFunctionSummaryWriter) ReplaceSnapshot(
	_ context.Context,
	repo string,
	snap parsed.Snapshot,
	updatedAt time.Time,
) error {
	w.calls++
	w.replaceCalls++
	w.replaceRepo = repo
	w.replaceSnapshot = snap
	w.updatedAt = updatedAt
	return nil
}

func codeFunctionSummaryIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-summary-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCodeFunctionSummary,
	}
}

// TestCodeFunctionSummaryHandlerPersistsVersionedSnapshot proves the handler
// loads the raw Effects, recomputes content versions through parsed.Store, and
// upserts a versioned snapshot.
func TestCodeFunctionSummaryHandlerPersistsVersionedSnapshot(t *testing.T) {
	t.Parallel()

	loader := stubCodeFunctionSummaryLoader{effects: map[parsed.FunctionID]parsed.Effects{
		parsed.FunctionID("repo-1\x1fpkg\x1f\x1fview"):  {SourceToReturn: []string{"http_request"}},
		parsed.FunctionID("repo-1\x1fpkg\x1f\x1fquery"): {ParamToSink: []parsed.ParamSink{{Param: 0, SinkKind: "sql"}}},
	}}
	writer := &recordingCodeFunctionSummaryWriter{}
	at := time.Date(2026, time.June, 18, 0, 0, 0, 0, time.UTC)
	handler := Handler{
		Loader: loader,
		Writer: writer,
		Now:    func() time.Time { return at },
	}

	result, err := handler.Handle(context.Background(), codeFunctionSummaryIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if writer.calls != 1 || len(writer.snapshot.Functions) != 2 {
		t.Fatalf("snapshot not persisted: calls=%d functions=%d", writer.calls, len(writer.snapshot.Functions))
	}
	if writer.updatedAt != at {
		t.Fatalf("updatedAt = %v, want %v", writer.updatedAt, at)
	}
	for _, fn := range writer.snapshot.Functions {
		if fn.Version == "" {
			t.Fatalf("function %q persisted without a content version", fn.ID)
		}
	}
	if result.CanonicalWrites != 2 || result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result = %+v, want 2 canonical writes succeeded", result)
	}
}

// TestCodeFunctionSummaryHandlerRebuildsDeltaFromDurableSnapshot proves a
// delta generation keeps unchanged callees in the versioning store before
// persisting the updated caller snapshot.
func TestCodeFunctionSummaryHandlerRebuildsDeltaFromDurableSnapshot(t *testing.T) {
	t.Parallel()

	callerID := parsed.FunctionID("repo-1\x1fpkg\x1f\x1fhandler")
	calleeID := parsed.FunctionID("repo-1\x1fpkg\x1f\x1fvalidate")
	previousStore := parsed.NewStore()
	previousStore.Upsert(map[parsed.FunctionID]parsed.Effects{
		calleeID: {ParamToSink: []parsed.ParamSink{{Param: 0, SinkKind: "authz"}}},
		callerID: {ParamToCallArg: []parsed.CallArgFlow{{Callee: calleeID, Param: 0, Arg: 0}}},
	})
	writer := &recordingCodeFunctionSummaryWriter{previous: previousStore.Snapshot()}
	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{effects: map[parsed.FunctionID]parsed.Effects{
			callerID: {
				ParamToCallArg: []parsed.CallArgFlow{{Callee: calleeID, Param: 0, Arg: 0}},
				SourceToReturn: []string{"http_request"},
			},
		}},
		Writer: writer,
	}

	if _, err := handler.Handle(context.Background(), codeFunctionSummaryIntent()); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}

	if len(writer.snapshot.Functions) != 2 {
		t.Fatalf("snapshot functions = %d, want previous callee plus updated caller", len(writer.snapshot.Functions))
	}
	if _, ok := parsed.Load(writer.snapshot).Version(calleeID); !ok {
		t.Fatalf("snapshot dropped unchanged callee %q", calleeID)
	}
}

// TestCodeFunctionSummaryHandlerRejectsWrongDomain proves the handler refuses an
// intent for another domain.
func TestCodeFunctionSummaryHandlerRejectsWrongDomain(t *testing.T) {
	t.Parallel()

	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{},
		Writer: &recordingCodeFunctionSummaryWriter{},
	}
	intent := codeFunctionSummaryIntent()
	intent.Domain = reducercontract.DomainDataLineage
	if _, err := handler.Handle(context.Background(), intent); err == nil {
		t.Fatal("Handle accepted a non-summary domain")
	}
}

// stubCodeFunctionSourceLoader returns raw code_function_source envelopes built
// from its sources slice; the handler decodes them through the typed contracts
// seam.
type stubCodeFunctionSourceLoader struct {
	sources []interproc.Source
}

func (l stubCodeFunctionSourceLoader) LoadCodeFunctionSourceFacts(context.Context, string, string) ([]facts.Envelope, error) {
	envelopes := make([]facts.Envelope, 0, len(l.sources))
	for _, src := range l.sources {
		envelopes = append(envelopes, facts.Envelope{
			FactID:   "source:" + string(src.Port.Func),
			FactKind: code.FunctionSourceFactKind,
			Payload: map[string]any{
				"function_id": string(src.Port.Func),
				"kind":        src.Kind,
				"param_index": float64(src.Port.Slot.Index),
			},
		})
	}
	return envelopes, nil
}

type recordingCodeFunctionSourceWriter struct {
	calls int
	repos []string
	sets  [][]interproc.Source
}

func (w *recordingCodeFunctionSourceWriter) ReplaceSources(
	_ context.Context,
	repo string,
	sources []interproc.Source,
	_ time.Time,
) error {
	w.calls++
	w.repos = append(w.repos, repo)
	w.sets = append(w.sets, sources)
	return nil
}

// TestCodeFunctionSummaryHandlerPersistsSourcesWhenWired proves the handler also
// persists param-level sources when the optional source loader/writer are set.
func TestCodeFunctionSummaryHandlerPersistsSourcesWhenWired(t *testing.T) {
	t.Parallel()
	srcWriter := &recordingCodeFunctionSourceWriter{}
	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{},
		Writer: &recordingCodeFunctionSummaryWriter{},
		SourceLoader: stubCodeFunctionSourceLoader{sources: []interproc.Source{
			{Port: interproc.Port{Func: "repo-1\x1fpkg\x1f\x1fhandle", Slot: interproc.Slot{Kind: interproc.SlotParam, Index: 0}}, Kind: "http_request"},
		}},
		SourceWriter: srcWriter,
	}
	if _, err := handler.Handle(context.Background(), codeFunctionSummaryIntent()); err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if srcWriter.calls != 1 || len(srcWriter.sets) != 1 ||
		len(srcWriter.sets[0]) != 1 || srcWriter.sets[0][0].Kind != "http_request" {
		t.Fatalf("sources not persisted: %+v", srcWriter)
	}
}

// TestCodeFunctionSummaryHandlerReplacesEmptySourceSnapshot proves a generation
// with summaries but no current source ports still clears the repo's durable
// source snapshot.
func TestCodeFunctionSummaryHandlerReplacesEmptySourceSnapshot(t *testing.T) {
	t.Parallel()
	srcWriter := &recordingCodeFunctionSourceWriter{}
	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{effects: map[parsed.FunctionID]parsed.Effects{
			"repo-1\x1fpkg\x1f\x1fhandle": {ParamToReturn: []int{0}},
		}},
		Writer:       &recordingCodeFunctionSummaryWriter{},
		SourceLoader: stubCodeFunctionSourceLoader{},
		SourceWriter: srcWriter,
	}

	if _, err := handler.Handle(context.Background(), codeFunctionSummaryIntent()); err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if srcWriter.calls != 1 || len(srcWriter.repos) != 1 || srcWriter.repos[0] != "repo-1" {
		t.Fatalf("source replacement calls = %+v, want one repo-1 replacement", srcWriter)
	}
	if len(srcWriter.sets) != 1 || len(srcWriter.sets[0]) != 0 {
		t.Fatalf("source replacement set = %+v, want empty", srcWriter.sets)
	}
}

// TestCodeFunctionSummaryHandlerSkipsSourcesWhenUnwired proves source persistence
// is skipped (no panic) when the optional source loader/writer are absent.
func TestCodeFunctionSummaryHandlerSkipsSourcesWhenUnwired(t *testing.T) {
	t.Parallel()
	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{},
		Writer: &recordingCodeFunctionSummaryWriter{},
	}
	if _, err := handler.Handle(context.Background(), codeFunctionSummaryIntent()); err != nil {
		t.Fatalf("Handle error: %v", err)
	}
}

// stubCodeFunctionGraphIDLoader returns raw code_function_summary envelopes
// carrying a graph_uid per FunctionID in ids; the handler derives the
// FunctionID->uid map from them (the same facts the summary loader reads). An
// empty-string uid is emitted as a present-but-empty graph_uid so the
// unresolved-id-clears-stale-mapping behavior is preserved.
type stubCodeFunctionGraphIDLoader struct {
	ids map[parsed.FunctionID]string
}

func (l stubCodeFunctionGraphIDLoader) LoadCodeFunctionGraphIDFacts(context.Context, string, string) ([]facts.Envelope, error) {
	envelopes := make([]facts.Envelope, 0, len(l.ids))
	for id, uid := range l.ids {
		payload := map[string]any{"function_id": string(id)}
		if uid != "" {
			payload["graph_uid"] = uid
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID:   "summary:" + string(id),
			FactKind: code.FunctionSummaryFactKind,
			Payload:  payload,
		})
	}
	return envelopes, nil
}

type recordingCodeFunctionGraphIDWriter struct {
	calls int
	repos []string
	sets  []map[parsed.FunctionID]string
}

func (w *recordingCodeFunctionGraphIDWriter) ReplaceGraphIDs(
	_ context.Context,
	repo string,
	ids map[parsed.FunctionID]string,
	_ time.Time,
) error {
	w.calls++
	w.repos = append(w.repos, repo)
	w.sets = append(w.sets, ids)
	return nil
}

// TestCodeFunctionSummaryHandlerPersistsGraphIDsWhenWired proves the handler also
// persists the FunctionID->uid map when the optional graph-id loader/writer are set.
func TestCodeFunctionSummaryHandlerPersistsGraphIDsWhenWired(t *testing.T) {
	t.Parallel()
	gidWriter := &recordingCodeFunctionGraphIDWriter{}
	handler := Handler{
		Loader:        stubCodeFunctionSummaryLoader{},
		Writer:        &recordingCodeFunctionSummaryWriter{},
		GraphIDLoader: stubCodeFunctionGraphIDLoader{ids: map[parsed.FunctionID]string{"repo-1\x1fpkg\x1f\x1fview": "uid-view"}},
		GraphIDWriter: gidWriter,
	}
	if _, err := handler.Handle(context.Background(), codeFunctionSummaryIntent()); err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if gidWriter.calls != 1 || len(gidWriter.sets) != 1 ||
		gidWriter.sets[0]["repo-1\x1fpkg\x1f\x1fview"] != "uid-view" {
		t.Fatalf("graph ids not persisted: %+v", gidWriter)
	}
}

// TestCodeFunctionSummaryHandlerReplacesUnresolvedGraphIDs proves unresolved
// graph uids still reach the writer so stale mappings are cleared.
func TestCodeFunctionSummaryHandlerReplacesUnresolvedGraphIDs(t *testing.T) {
	t.Parallel()
	gidWriter := &recordingCodeFunctionGraphIDWriter{}
	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{effects: map[parsed.FunctionID]parsed.Effects{
			"repo-1\x1fpkg\x1f\x1fview": {ParamToReturn: []int{0}},
		}},
		Writer: &recordingCodeFunctionSummaryWriter{},
		GraphIDLoader: stubCodeFunctionGraphIDLoader{ids: map[parsed.FunctionID]string{
			"repo-1\x1fpkg\x1f\x1fview": "",
		}},
		GraphIDWriter: gidWriter,
	}

	if _, err := handler.Handle(context.Background(), codeFunctionSummaryIntent()); err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if gidWriter.calls != 1 || len(gidWriter.repos) != 1 || gidWriter.repos[0] != "repo-1" {
		t.Fatalf("graph-id replacement calls = %+v, want one repo-1 replacement", gidWriter)
	}
	if len(gidWriter.sets) != 1 || gidWriter.sets[0]["repo-1\x1fpkg\x1f\x1fview"] != "" {
		t.Fatalf("graph-id replacement set = %+v, want unresolved id retained", gidWriter.sets)
	}
}

// TestCodeFunctionSummaryHandlerDoesNotSolveInline proves #6923's fifth
// producer shape: the summary handler no longer runs the global value-flow
// fixpoint inline (there is no such field to wire — a compile-time proof),
// it always reports the refresh_affected_repos sub-signal so its ACK can
// become the fifth value-flow-refresh producer, and CanonicalWrites counts a
// full-snapshot replace that empties a repo (0 written + N removed) so that
// edge case still triggers the singleton refresh rather than going unnoticed.
func TestCodeFunctionSummaryHandlerDoesNotSolveInline(t *testing.T) {
	t.Parallel()

	fnA := parsed.FunctionID("repo-1\x1fpkg\x1f\x1fhandlerA")
	fnB := parsed.FunctionID("repo-1\x1fpkg\x1f\x1fhandlerB")
	previousStore := parsed.NewStore()
	previousStore.Upsert(map[parsed.FunctionID]parsed.Effects{
		fnA: {SourceToReturn: []string{"http_request"}},
		fnB: {SourceToReturn: []string{"http_request"}},
	})
	writer := &recordingCodeFunctionSummaryWriter{previous: previousStore.Snapshot()}
	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{},
		Writer: writer,
	}

	intent := codeFunctionSummaryIntent()
	intent.Payload = map[string]any{"full_snapshot": true, "repo_id": "repo-1"}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if writer.replaceCalls != 1 || len(writer.replaceSnapshot.Functions) != 0 {
		t.Fatalf("replace snapshot = %+v, want the repo emptied", writer.replaceSnapshot)
	}
	if result.CanonicalWrites != 2 {
		t.Fatalf("CanonicalWrites = %d, want 2 (0 written + 2 removed) so the zero-functions replace still triggers a solve", result.CanonicalWrites)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 1 {
		t.Fatalf("SubSignals[refresh_affected_repos] = %v, want 1 (summaries are fixpoint inputs by definition, no graph gate read)", got)
	}
}

// TestCodeFunctionSummaryHandlerRetriedEmptyReplaceStillEmits covers the
// ACK-failure retry of a repo-emptying full-snapshot replace: the re-run
// loads the already-emptied snapshot (0 previous, 0 persisted), and the
// replace itself must still count as one canonical write so the refresh
// singleton is reopened (#6923 review F7).
func TestCodeFunctionSummaryHandlerRetriedEmptyReplaceStillEmits(t *testing.T) {
	t.Parallel()

	writer := &recordingCodeFunctionSummaryWriter{previous: parsed.NewStore().Snapshot()}
	handler := Handler{
		Loader: stubCodeFunctionSummaryLoader{},
		Writer: writer,
	}
	intent := codeFunctionSummaryIntent()
	intent.Payload = map[string]any{"full_snapshot": true, "repo_id": "repo-1"}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if writer.replaceCalls != 1 {
		t.Fatalf("replace calls = %d, want 1", writer.replaceCalls)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1 (the replace itself) so a retried empty replace still emits the refresh", result.CanonicalWrites)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 1 {
		t.Fatalf("SubSignals[refresh_affected_repos] = %v, want 1", got)
	}
}
