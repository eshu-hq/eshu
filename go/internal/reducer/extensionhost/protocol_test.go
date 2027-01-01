// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
)

// streamLines builds NDJSON for the raw helper. Intent frames take the next
// sequence number; the terminal's claim is left empty so the helper fills it
// from the request, and counts default to the real frame counts.
type streamBuilder struct {
	lines   []string
	seq     int
	intents int
}

func (b *streamBuilder) add(frame stream.Frame) *streamBuilder {
	b.seq++
	frame.Sequence = b.seq
	raw, _ := json.Marshal(frame)
	b.lines = append(b.lines, string(raw))
	return b
}

func (b *streamBuilder) node(n reducer.NodeIntent) *streamBuilder {
	b.intents++
	return b.add(stream.Frame{Type: stream.FrameNodeIntent, NodeIntent: &n})
}

func (b *streamBuilder) edge(e reducer.EdgeIntent) *streamBuilder {
	b.intents++
	return b.add(stream.Frame{Type: stream.FrameEdgeIntent, EdgeIntent: &e})
}

func (b *streamBuilder) terminal(mutate func(*stream.Terminal)) *streamBuilder {
	term := stream.Terminal{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1, State: reducer.StateComplete,
		Generation: reducer.Generation{ID: "gen-1"}, IntentCount: b.intents,
	}
	if mutate != nil {
		mutate(&term)
	}
	return b.add(stream.Frame{Type: stream.FrameTerminal, Terminal: &term})
}

func (b *streamBuilder) text() string { return strings.Join(b.lines, "\n") + "\n" }

func TestHostRejectsInvalidStreamsAndCommitsNothing(t *testing.T) {
	bigValue := strings.Repeat("x", 70000)
	valid := func() *streamBuilder { return (&streamBuilder{}).node(workloadNode("n1", "a")) }

	mutated := func(mutate func(*reducer.NodeIntent)) string {
		n := workloadNode("n1", "a")
		mutate(&n)
		return (&streamBuilder{}).node(n).terminal(nil).text()
	}
	tooMany := &streamBuilder{}
	for i := 0; i < 51; i++ {
		tooMany.node(workloadNode("k"+strings.Repeat("a", i), "id"+strings.Repeat("b", i)))
	}

	tests := []struct {
		name   string
		stream string
		is     []error
	}{
		{
			"duplicate idempotency key", (&streamBuilder{}).node(workloadNode("dup", "a")).node(workloadNode("dup", "b")).terminal(nil).text(),
			[]error{ErrProtocol, reducer.ErrDuplicateIdempotencyKey},
		},
		{
			"missing retraction_key", mutated(func(n *reducer.NodeIntent) { n.RetractionKey = "" }),
			[]error{ErrProtocol, reducer.ErrInvalidIntent},
		},
		{
			"bad truth layer", mutated(func(n *reducer.NodeIntent) { n.TruthLayer = "made_up" }),
			[]error{ErrProtocol, reducer.ErrInvalidIntent},
		},
		{
			"confidence above one", mutated(func(n *reducer.NodeIntent) { n.Confidence = 1.5 }),
			[]error{ErrProtocol, reducer.ErrInvalidIntent},
		},
		{
			"confidence below zero", mutated(func(n *reducer.NodeIntent) { n.Confidence = -0.1 }),
			[]error{ErrProtocol, reducer.ErrInvalidIntent},
		},
		{
			"secret-like property key", mutated(func(n *reducer.NodeIntent) { n.Properties = map[string]any{"password": "hunter2"} }),
			[]error{ErrProtocol, reducer.ErrUnsafeContent},
		},
		{
			"intent above max_bytes_per_intent", mutated(func(n *reducer.NodeIntent) { n.Properties = map[string]any{"blob": bigValue} }),
			[]error{ErrProtocol, reducer.ErrQuotaExceeded},
		},
		{
			"more intents than max_intents_per_claim", tooMany.terminal(nil).text(),
			[]error{ErrProtocol, reducer.ErrQuotaExceeded},
		},
		{
			"undeclared label", mutated(func(n *reducer.NodeIntent) { n.Label = "CloudResource" }),
			[]error{ErrProtocol, reducer.ErrUndeclaredSurface},
		},
		{"missing terminal", valid().text(), []error{ErrProtocol, stream.ErrMissingTerminal}},
		{"terminal claim echo mismatch", valid().terminal(func(t *stream.Terminal) {
			t.Claim = testClaim()
			t.Claim.WorkItemID = "work-other"
			t.Claim.ComponentID = testProducer
		}).text(), []error{ErrProtocol, stream.ErrClaimMismatch}},
		{
			"terminal count mismatch", valid().terminal(func(t *stream.Terminal) { t.IntentCount = 5 }).text(),
			[]error{ErrProtocol, stream.ErrCountMismatch},
		},
		{
			"trailing data after terminal", valid().terminal(nil).text() + `{"type":"status"}` + "\n",
			[]error{ErrProtocol, stream.ErrTrailingFrame},
		},
		{
			"sequence gap", strings.Replace(valid().terminal(nil).text(), `"seq":2`, `"seq":7`, 1),
			[]error{ErrProtocol, stream.ErrSequenceMismatch},
		},
		{"not json", "this is not ndjson\n", []error{ErrProtocol, stream.ErrInvalidFrame}},
		{"empty stdout", "", []error{ErrProtocol, stream.ErrMissingTerminal}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recorder{}
			host := newTestHost(t, helperRunner(t, "raw", tt.stream), allGrants(), rec, nil)
			_, err := host.Run(context.Background(), testInput())
			for _, want := range tt.is {
				if !errors.Is(err, want) {
					t.Fatalf("err = %v, want it to wrap %v", err, want)
				}
			}
			if isRetryable(err) {
				t.Fatalf("a protocol violation must not be retryable: %v", err)
			}
			assertNoWrites(t, rec)
		})
	}
}

func TestHostAcceptsAValidRawStream(t *testing.T) {
	rec := &recorder{}
	raw := (&streamBuilder{}).node(workloadNode("n1", "a")).edge(dependsEdge("e1", "a", "b")).terminal(nil).text()
	host := newTestHost(t, helperRunner(t, "raw", raw), allGrants(), rec, nil)
	res, err := host.Run(context.Background(), testInput())
	if err != nil || res.Committed != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestHostStreamOrderDoesNotChangeTheWrites(t *testing.T) {
	a := (&streamBuilder{}).node(workloadNode("n1", "a")).node(workloadNode("n2", "b")).edge(dependsEdge("e1", "a", "b")).terminal(nil).text()
	b := (&streamBuilder{}).edge(dependsEdge("e1", "a", "b")).node(workloadNode("n2", "b")).node(workloadNode("n1", "a")).terminal(nil).text()
	var rows [2][][]map[string]any
	for i, raw := range []string{a, b} {
		rec := &recorder{}
		host := newTestHost(t, helperRunner(t, "raw", raw), allGrants(), rec, nil)
		if _, err := host.Run(context.Background(), testInput()); err != nil {
			t.Fatal(err)
		}
		rows[i] = rec.nodeRows
	}
	if len(rows[0]) == 0 || !jsonEqual(rows[0], rows[1]) {
		t.Fatalf("order changed the writes:\n%v\n%v", rows[0], rows[1])
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
