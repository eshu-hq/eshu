// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pilot

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

const packWriterKey = "iam_can_assume"

type snapshotReader struct{ envs []facts.Envelope }

func (r snapshotReader) WithSnapshot(_ context.Context, read func(rulepack.FactReader) error) error {
	return read(r)
}

func (r snapshotReader) ListFactsByKind(_ context.Context, scopeID, generationID string, kinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, e := range r.envs {
		if e.ScopeID == scopeID && e.GenerationID == generationID && slices.Contains(kinds, e.FactKind) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (r snapshotReader) ListActiveFactsByKinds(_ context.Context, kinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, e := range r.envs {
		if slices.Contains(kinds, e.FactKind) {
			out = append(out, e)
		}
	}
	return out, nil
}

// envelopes turns the pilot's facts into the core envelopes the pack reads.
// Tombstoned facts are dropped, as the fact store's active read does.
func envelopes(gen string, fs []reducer.Fact) []facts.Envelope {
	out := make([]facts.Envelope, 0, len(fs))
	for _, f := range fs {
		if f.Tombstone {
			continue
		}
		out = append(out, facts.Envelope{
			FactID: f.StableKey, FactKind: f.Kind, ScopeID: pilotScopeID, GenerationID: gen,
			SourceConfidence: facts.SourceConfidenceObserved, Payload: f.Payload,
		})
	}
	return out
}

// discardAdmissions drops the pack's admission decisions.
type discardAdmissions struct{}

func (discardAdmissions) WriteAdmissionDecisions(context.Context, []decision.AdmissionDecisionWrite) error {
	return nil
}

// runPack runs the bundled iam_can_assume pack for one generation through
// edges, always retracting its scope before writing.
func runPack(t *testing.T, edges rulepack.EdgeWriter, gen string, fs []reducer.Fact) {
	t.Helper()
	runPackWithPrior(t, edges, gen, fs, nil)
}

// runPackWithPrior runs the bundled pack like runPack but wires prior as the
// handler's PriorGenerationCheck, the seam production fills from the reducer
// handlers (registry/defaults_additive_domains_rulepack.go). A check that
// reports no prior generation on attempt 1 is the first-generation path that
// may skip the prior-output retract.
func runPackWithPrior(t *testing.T, edges rulepack.EdgeWriter, gen string, fs []reducer.Fact, prior reducercontract.PriorGenerationCheck) {
	t.Helper()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded: %v", err)
	}
	var cp rulepack.CompiledPack
	for _, p := range packs {
		if p.Domain == reducercontract.DomainIAMCanAssumeMaterialization {
			cp = p
		}
	}
	if cp.Domain == "" {
		t.Fatal("bundled iam_can_assume pack not found")
	}
	h := rulepack.Handler{
		Pack: cp, Reader: snapshotReader{envs: envelopes(gen, fs)}, Edges: edges, AdmissionWriter: discardAdmissions{},
		ReadinessLookup:      func(phase.PhaseKey, phase.Phase) (bool, bool) { return true, true },
		PriorGenerationCheck: prior,
	}
	_, err = h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "pack-" + gen, ScopeID: pilotScopeID, GenerationID: gen, Domain: cp.Domain,
		EntityKeys: []string{"aws_resource_materialization:" + pilotScopeID}, AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("pack Handle(%s): %v", gen, err)
	}
}

func packEdges(g *memGraph) []memEdge {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []memEdge
	for _, e := range g.edges {
		if e.Props["writer_key"] == packWriterKey {
			out = append(out, e)
		}
	}
	return out
}

// shortestHops is an independent oracle: plain breadth-first search over the
// pack's one-hop CAN_ASSUME edges, giving the shortest hop count of every
// reachable ordered pair. It shares no code with the pilot.
func shortestHops(edges []memEdge) map[string]int {
	next := map[string][]string{}
	for _, e := range edges {
		next[e.Source] = append(next[e.Source], e.Target)
	}
	out := map[string]int{}
	for src := range next {
		dist := map[string]int{src: 0}
		queue := []string{src}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, n := range next[cur] {
				if _, seen := dist[n]; seen {
					continue
				}
				dist[n] = dist[cur] + 1
				out[src+">"+n] = dist[n]
				queue = append(queue, n)
			}
		}
	}
	return out
}

// TestPilotMatchesPackPlusIndependentClosure runs the bundled Tier-2 pack and
// the pilot into one graph, generation after generation, and proves:
//
//   - every plugin edge is a pair whose shortest path over the pack's one-hop
//     edges is two or more hops, with that hop count, and every such pair has
//     a plugin edge (so the pilot's trust admission equals the pack's);
//   - each plugin edge's via list is a real path over pack edges;
//   - the pack's edges survive the plugin's retracts and the plugin's edges
//     survive the pack's scope retract (writer fences hold both ways);
//   - the plugin's gen-1 commit count is its upserts plus exactly one retract
//     per one-hop pair.
func TestPilotMatchesPackPlusIndependentClosure(t *testing.T) {
	t.Parallel()
	gen1, gen2 := corpus(t)
	want := pilotGolden(t)
	g := newMemGraph(resourceUIDs(gen1)...)
	host := processHost(t, g)

	for _, step := range []struct {
		gen   string
		facts []reducer.Fact
		want  goldenSet
	}{{"gen-1", gen1, want.Gen1Upserts}, {"gen-2", gen2, want.Gen2Upserts}} {
		runPack(t, g, step.gen, step.facts)
		pack := packEdges(g)
		if len(pack) == 0 {
			t.Fatalf("%s: pack wrote no CAN_ASSUME edges", step.gen)
		}
		res := runGeneration(t, host, step.gen, 1, step.facts)

		if got := len(packEdges(g)); got != len(pack) {
			t.Fatalf("%s: plugin run changed the pack's edges: %d -> %d", step.gen, len(pack), got)
		}
		if got := pluginDigest(t, g); got != step.want {
			t.Fatalf("%s: plugin graph %+v, golden %+v", step.gen, got, step.want)
		}

		oracle := shortestHops(pack)
		packPairs := pairSet(pack)
		plugin := g.ownedBy(pilotSource)
		multi := 0
		for _, hops := range oracle {
			if hops >= 2 {
				multi++
			}
		}
		if len(plugin) != multi {
			t.Fatalf("%s: plugin wrote %d chains, oracle finds %d multi-hop pairs", step.gen, len(plugin), multi)
		}
		for _, e := range plugin {
			pair := e.Source + ">" + e.Target
			hops, err := intValue(e.Props["hop_count"])
			if err != nil {
				t.Fatal(err)
			}
			if oracle[pair] != hops {
				t.Fatalf("%s: %s hop_count %d, oracle shortest %d", step.gen, pair, hops, oracle[pair])
			}
			via, err := stringsValue(e.Props["via"])
			if err != nil {
				t.Fatal(err)
			}
			path := append(append([]string{e.Source}, via...), e.Target)
			for i := 1; i < len(path); i++ {
				if !packPairs[path[i-1]+">"+path[i]] {
					t.Fatalf("%s: %s via %v uses %s>%s, which is no pack edge", step.gen, pair, via, path[i-1], path[i])
				}
			}
		}
		if step.gen == "gen-1" {
			if wantCommitted := step.want.Count + len(pack); res.Committed != wantCommitted {
				t.Fatalf("gen-1 committed %d, want %d upserts + %d one-hop retracts", res.Committed, step.want.Count, len(pack))
			}
		}
		t.Logf("%s: pack one-hop edges %d, plugin chains %d, committed %s", step.gen, len(pack), len(plugin), strconv.Itoa(res.Committed))
	}
}
