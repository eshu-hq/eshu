// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/ask/provider"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/toolcatalog"
)

// scriptedAdapter replays a pre-configured sequence of Completion values, one
// per Complete call. It records all messages seen per call for replay assertions.
type scriptedAdapter struct {
	turns    []provider.Completion
	turnErr  error // returned on the first call if non-nil
	errOnIdx int   // which call index triggers the error (-1 means none)
	calls    int
	received [][]provider.Message // messages per call
}

func (a *scriptedAdapter) Complete(_ context.Context, msgs []provider.Message, _ []provider.Tool) (provider.Completion, error) {
	idx := a.calls
	a.calls++
	// Copy the message slice for later assertion.
	copied := make([]provider.Message, len(msgs))
	copy(copied, msgs)
	a.received = append(a.received, copied)

	if a.turnErr != nil && idx == a.errOnIdx {
		return provider.Completion{}, a.turnErr
	}
	if idx < len(a.turns) {
		return a.turns[idx], nil
	}
	// Default to an empty final turn so the loop can finish.
	return provider.Completion{Text: "default final"}, nil
}

func (a *scriptedAdapter) ModelID() string { return "scripted-model" }

// recordingRunner records calls and returns a scripted result or error.
type recordingRunner struct {
	env    *query.ResponseEnvelope
	value  any // plain-JSON value when env is nil
	runErr error
	calls  []runCall
}

type runCall struct {
	name string
	args map[string]any
}

// RunnerFunc adapts a function to the Runner interface for focused tests.
type RunnerFunc func(context.Context, string, map[string]any) (RunResult, error)

// Run implements Runner.
func (f RunnerFunc) Run(ctx context.Context, name string, args map[string]any) (RunResult, error) {
	return f(ctx, name, args)
}

func (r *recordingRunner) Run(_ context.Context, name string, args map[string]any) (RunResult, error) {
	r.calls = append(r.calls, runCall{name: name, args: args})
	if r.runErr != nil {
		return RunResult{}, r.runErr
	}
	return RunResult{Envelope: r.env, Value: r.value}, nil
}

// supportedEnvelope returns a minimal *query.ResponseEnvelope that
// NewAnswerPacket treats as Supported == true.
func supportedEnvelope() *query.ResponseEnvelope {
	return &query.ResponseEnvelope{
		Truth: &query.TruthEnvelope{
			Level: query.TruthLevelExact,
			Basis: query.TruthBasisAuthoritativeGraph,
		},
	}
}

// scriptedStreamingAdapter replays a pre-configured sequence of Completion
// values via CompleteStream, calling emit once per token delta in the scripted
// deltas slice for each turn, then returning the Completion. It implements
// provider.StreamingAdapter so engine.AskStream can use it directly.
type scriptedStreamingAdapter struct {
	// turns is indexed by call count. The Completion at turns[i] is returned
	// on the (i+1)-th CompleteStream call.
	turns []provider.Completion
	// tokenDeltas maps call index → list of token delta strings emitted.
	tokenDeltas [][]string
	calls       int
}

// Complete is a no-op synchronous fallback (satisfies provider.Adapter).
func (a *scriptedStreamingAdapter) Complete(_ context.Context, _ []provider.Message, _ []provider.Tool) (provider.Completion, error) {
	idx := a.calls
	a.calls++
	if idx < len(a.turns) {
		return a.turns[idx], nil
	}
	return provider.Completion{Text: "default final"}, nil
}

func (a *scriptedStreamingAdapter) ModelID() string { return "scripted-streaming-model" }

// CompleteStream emits tokenDeltas[i] for call i, then returns turns[i].
func (a *scriptedStreamingAdapter) CompleteStream(_ context.Context, _ []provider.Message, _ []provider.Tool, emit func(provider.StreamEvent)) (provider.Completion, error) {
	idx := a.calls
	a.calls++
	if idx < len(a.tokenDeltas) {
		for _, delta := range a.tokenDeltas[idx] {
			emit(provider.StreamEvent{Kind: provider.StreamEventToken, TextDelta: delta})
		}
	}
	if idx < len(a.turns) {
		return a.turns[idx], nil
	}
	return provider.Completion{Text: "default final"}, nil
}

// testAdvertisedTools returns the production-shaped advertised toolset for
// loop tests: every read-only MCP tool except the recursive "ask" tool, the
// same set askwiring hands the engine. The engine refuses any tool call whose
// name is not in its advertised toolset, so loop tests that expect dispatch
// must advertise the tools they call. extra adds fixture-only tool names that
// are not in the MCP catalog.
func testAdvertisedTools(extra ...string) []provider.Tool {
	defs := toolcatalog.ReadOnlyTools()
	filtered := make([]toolcatalog.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		if d.Name != "ask" {
			filtered = append(filtered, d)
		}
	}
	for _, name := range extra {
		filtered = append(filtered, toolcatalog.ToolDefinition{Name: name})
	}
	return Toolset(nil, filtered)
}
