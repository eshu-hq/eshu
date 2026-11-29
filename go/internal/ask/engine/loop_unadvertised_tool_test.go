// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/ask/provider"
	"github.com/eshu-hq/eshu/go/internal/query/ask"
)

// advertisedFindCode is the toolset these tests advertise: one read-only tool.
func advertisedFindCode() []provider.Tool {
	return []provider.Tool{{Name: "find_code", Description: "find code"}}
}

// unadvertisedMixTurn returns one assistant turn mixing an advertised call with
// unadvertised names: the recursive "ask" tool, a real read-only tool that this
// engine did not advertise, a name absent from every catalog, casing and
// whitespace variants of the advertised name, and an empty name.
func unadvertisedMixTurn() provider.Completion {
	return provider.Completion{ToolCalls: []provider.ToolCall{
		{ID: "c-ask", Name: "ask", Arguments: map[string]any{"question": "recurse"}},
		{ID: "c-ok", Name: "find_code", Arguments: map[string]any{"q": "x"}},
		{ID: "c-story", Name: "get_service_story", Arguments: map[string]any{"service_name": "api"}},
		{ID: "c-none", Name: "no_such_tool"},
		{ID: "c-case", Name: "Find_Code"},
		{ID: "c-space", Name: " find_code "},
		{ID: "c-empty", Name: ""},
	}}
}

// unadvertisedRefusedIDs lists the call IDs in unadvertisedMixTurn that must be
// refused before dispatch.
var unadvertisedRefusedIDs = map[string]bool{
	"c-ask": true, "c-story": true, "c-none": true,
	"c-case": true, "c-space": true, "c-empty": true,
}

func unadvertisedTestOptions() Options {
	opts := DefaultOptions()
	opts.MaxToolCallsPerTurn = 8
	return opts
}

// assertOnlyAdvertisedDispatched checks the runner saw only the advertised
// call, every refused call left an unsupported trace entry with the refusal
// reason, and every call got a matching RoleTool message so the thread stays
// valid for the provider. A nil replay skips the message assertions.
func assertOnlyAdvertisedDispatched(t *testing.T, runner *recordingRunner, ans Answer, replay []provider.Message) {
	t.Helper()
	if len(runner.calls) != 1 || runner.calls[0].name != "find_code" {
		names := make([]string, 0, len(runner.calls))
		for _, c := range runner.calls {
			names = append(names, c.name)
		}
		t.Fatalf("runner dispatched %q, want only [find_code]", names)
	}
	if len(ans.Trace) != 7 {
		t.Fatalf("trace entries = %d, want 7", len(ans.Trace))
	}
	refused := 0
	for _, te := range ans.Trace {
		if te.Tool == "find_code" {
			if !te.Supported || te.Err != "" {
				t.Errorf("advertised trace entry = %+v, want supported dispatch", te)
			}
			continue
		}
		refused++
		if te.Supported || te.TruthClass != ask.AnswerTruthUnsupported || te.Err != errRefusedNotAdvertised {
			t.Errorf("refused trace entry for %q = %+v, want unsupported with Err %q", te.Tool, te, errRefusedNotAdvertised)
		}
	}
	if refused != len(unadvertisedRefusedIDs) {
		t.Errorf("refused trace entries = %d, want %d", refused, len(unadvertisedRefusedIDs))
	}
	if n := countLimitation(ans.Limitations, limitationUnadvertisedTool); n != 1 {
		t.Errorf("limitation %q appears %d times in %q, want exactly once", limitationUnadvertisedTool, n, ans.Limitations)
	}
	if replay == nil {
		return
	}
	toolMsgs := 0
	for _, m := range replay {
		if m.Role != provider.RoleTool {
			continue
		}
		toolMsgs++
		if !unadvertisedRefusedIDs[m.ToolCallID] {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(m.Text), &body); err != nil {
			t.Fatalf("refusal tool result %q is not JSON: %v", m.Text, err)
		}
		if body["refused"] != true || body["supported"] != false {
			t.Errorf("refusal tool result for %s = %s, want refused=true supported=false", m.ToolCallID, m.Text)
		}
	}
	if toolMsgs != 7 {
		t.Errorf("RoleTool messages replayed = %d, want 7 (one per call)", toolMsgs)
	}
}

// TestAskRefusesUnadvertisedToolNames is the regression for issue #11840: the
// engine must not dispatch a tool name it never advertised to the provider,
// including the recursive "ask" tool, while advertised calls in the same turn
// still dispatch.
func TestAskRefusesUnadvertisedToolNames(t *testing.T) {
	t.Parallel()

	adapter := &scriptedAdapter{
		turns:    []provider.Completion{unadvertisedMixTurn(), {Text: "done"}},
		errOnIdx: -1,
	}
	runner := &recordingRunner{env: supportedEnvelope()}
	eng, err := New(adapter, runner, advertisedFindCode(), unadvertisedTestOptions())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ans, err := eng.Ask(context.Background(), "what is x?")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if adapter.calls != 2 {
		t.Fatalf("adapter calls = %d, want 2 (loop continues after refusal)", adapter.calls)
	}
	assertOnlyAdvertisedDispatched(t, runner, ans, adapter.received[1])
}

// TestAskStreamRefusesUnadvertisedToolNames covers the same contract on the
// streaming path, including a KindTraceEntry event per refused call.
func TestAskStreamRefusesUnadvertisedToolNames(t *testing.T) {
	t.Parallel()

	adapter := &scriptedStreamingAdapter{
		turns: []provider.Completion{unadvertisedMixTurn(), {Text: "done"}},
	}
	runner := &recordingRunner{env: supportedEnvelope()}
	eng, err := New(adapter, runner, advertisedFindCode(), unadvertisedTestOptions())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var traceEvents []TraceEntry
	var startedIDs []string
	ans, err := eng.AskStream(context.Background(), "what is x?", func(ev StreamEvent) {
		switch {
		case ev.Kind == KindTraceEntry && ev.TraceEntry != nil:
			traceEvents = append(traceEvents, *ev.TraceEntry)
		case ev.Kind == KindToolCallStarted:
			startedIDs = append(startedIDs, ev.ToolCallID)
		}
	})
	if err != nil {
		t.Fatalf("AskStream: %v", err)
	}
	if adapter.calls != 2 {
		t.Fatalf("adapter calls = %d, want 2 (loop continues after refusal)", adapter.calls)
	}
	assertOnlyAdvertisedDispatched(t, runner, ans, nil)
	if len(traceEvents) != 7 {
		t.Fatalf("trace events = %d, want 7", len(traceEvents))
	}
	if len(startedIDs) != 1 || startedIDs[0] != "c-ok" {
		t.Errorf("tool_call_started IDs = %q, want only [c-ok]: a refused call never starts", startedIDs)
	}
	for _, te := range traceEvents {
		if te.Tool != "find_code" && te.Err != errRefusedNotAdvertised {
			t.Errorf("streamed trace for %q has Err %q, want %q", te.Tool, te.Err, errRefusedNotAdvertised)
		}
	}
}

// countLimitation returns how many times want appears in limitations.
func countLimitation(limitations []string, want string) int {
	n := 0
	for _, l := range limitations {
		if l == want {
			n++
		}
	}
	return n
}

// TestAskUnadvertisedToolNamesStayWithinBudget proves repeated bad names cannot
// bypass the loop bounds: each refusal counts toward MaxToolCallsPerTurn and
// every refusing turn spends one of MaxIterations.
func TestAskUnadvertisedToolNamesStayWithinBudget(t *testing.T) {
	t.Parallel()

	bad := make([]provider.ToolCall, 0, 10)
	for i := range 10 {
		bad = append(bad, provider.ToolCall{ID: fmt.Sprintf("b%d", i), Name: "ask"})
	}
	opts := Options{MaxIterations: 3, MaxToolCallsPerTurn: 4}
	turns := make([]provider.Completion, 0, 10)
	for range 10 {
		turns = append(turns, provider.Completion{ToolCalls: bad})
	}
	adapter := &scriptedAdapter{turns: turns, errOnIdx: -1}
	runner := &recordingRunner{env: supportedEnvelope()}
	eng, err := New(adapter, runner, advertisedFindCode(), opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ans, err := eng.Ask(context.Background(), "what is x?")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("runner calls = %d, want 0", len(runner.calls))
	}
	if adapter.calls != opts.MaxIterations {
		t.Errorf("adapter calls = %d, want MaxIterations %d", adapter.calls, opts.MaxIterations)
	}
	if want := opts.MaxIterations * opts.MaxToolCallsPerTurn; len(ans.Trace) != want {
		t.Errorf("trace entries = %d, want %d (truncated per turn)", len(ans.Trace), want)
	}
	if !ans.Partial || ans.TerminationReason != terminationMaxIterations {
		t.Errorf("Partial=%v termination=%q, want partial max-iterations stop", ans.Partial, ans.TerminationReason)
	}
}

// TestAskWithNoAdvertisedToolsDispatchesNothing pins the empty-toolset edge: an
// engine that advertised no tools refuses every call the provider returns.
func TestAskWithNoAdvertisedToolsDispatchesNothing(t *testing.T) {
	t.Parallel()

	adapter := &scriptedAdapter{
		turns: []provider.Completion{
			{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "find_code"}}},
			{Text: "done"},
		},
		errOnIdx: -1,
	}
	runner := &recordingRunner{env: supportedEnvelope()}
	eng, err := New(adapter, runner, []provider.Tool{}, DefaultOptions())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ans, err := eng.Ask(context.Background(), "what is x?")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("runner calls = %d, want 0 with an empty advertised toolset", len(runner.calls))
	}
	if len(ans.Trace) != 1 || ans.Trace[0].Err != errRefusedNotAdvertised {
		t.Fatalf("trace = %+v, want one refused entry", ans.Trace)
	}
}
