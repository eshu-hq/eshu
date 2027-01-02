// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pilot

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

// resourceUIDs computes, with core's own identity function, the CloudResource
// uid of every aws_resource fact. Core's AWS materialization creates exactly
// these nodes, so seeding the graph with them proves the plugin's endpoint
// uids: an edge to a uid core would not create matches nothing and is lost.
func resourceUIDs(fs []reducer.Fact) []string {
	var out []string
	for _, f := range fs {
		if f.Kind != "aws_resource" {
			continue
		}
		id, _ := f.Payload["resource_id"].(string)
		if id == "" {
			id, _ = f.Payload["arn"].(string)
		}
		account, _ := f.Payload["account_id"].(string)
		region, _ := f.Payload["region"].(string)
		typ, _ := f.Payload["resource_type"].(string)
		out = append(out, payload.CloudResourceUID(account, region, typ, id))
	}
	return out
}

func processHost(t testing.TB, g *memGraph) *extensionhost.Host {
	t.Helper()
	return newPilotHost(t, extensionhost.ProcessRunner{Command: pilotBinary(t)}, staticGrants(pilotGrants(t)), g)
}

func runGeneration(t testing.TB, host *extensionhost.Host, gen string, attempt int, fs []reducer.Fact) extensionhost.Result {
	t.Helper()
	res, err := host.Run(context.Background(), extensionhost.Input{
		Claim: pilotClaim(gen, attempt, time.Now().Add(5*time.Minute)), Facts: fs,
	})
	if err != nil {
		t.Fatalf("host.Run(%s attempt %d): %v", gen, attempt, err)
	}
	if res.State != reducer.StateComplete {
		t.Fatalf("host.Run(%s) state = %s, want complete", gen, res.State)
	}
	return res
}

func pluginDigest(t testing.TB, g *memGraph) goldenSet {
	t.Helper()
	lines, err := canonicalEdgeLines(g.ownedBy(pilotSource))
	if err != nil {
		t.Fatal(err)
	}
	return digest(lines)
}

func pairSet(edges []memEdge) map[string]bool {
	out := make(map[string]bool, len(edges))
	for _, e := range edges {
		out[e.Source+">"+e.Target] = true
	}
	return out
}

func TestPilotUIDMatchesCoreCloudResourceUID(t *testing.T) {
	t.Parallel()
	const arn = "arn:aws:iam::123456789012:role/ci"
	// The same vector the pilot module pins in its own reduce_test.go.
	const want = "5b877da67514c673f188369f02a50c918c5b232cdcdc6660cd61bec76dfc6cbd"
	if got := payload.CloudResourceUID("123456789012", "aws-global", "aws_iam_role", arn); got != want {
		t.Fatalf("core CloudResourceUID = %s, pilot vector %s", got, want)
	}
}

// TestPilotThroughProcessRunnerMatchesGolden runs the real pilot binary out of
// process through the host for two generations and checks the graph itself,
// not the plugin output, against the pilot's committed golden digests.
func TestPilotThroughProcessRunnerMatchesGolden(t *testing.T) {
	t.Parallel()
	gen1, gen2 := corpus(t)
	want := pilotGolden(t)
	g := newMemGraph(resourceUIDs(gen1)...)
	host := processHost(t, g)

	res1 := runGeneration(t, host, "gen-1", 1, gen1)
	if got := pluginDigest(t, g); got != want.Gen1Upserts {
		t.Fatalf("graph after gen-1 = %+v, golden %+v", got, want.Gen1Upserts)
	}
	gen1Pairs := pairSet(g.ownedBy(pilotSource))

	res2 := runGeneration(t, host, "gen-2", 1, gen2)
	if got := pluginDigest(t, g); got != want.Gen2Upserts {
		t.Fatalf("graph after gen-2 = %+v, golden %+v", got, want.Gen2Upserts)
	}
	gen2Pairs := pairSet(g.ownedBy(pilotSource))
	dropped := 0
	for pair := range gen1Pairs {
		if !gen2Pairs[pair] {
			dropped++
		}
	}
	if dropped == 0 {
		t.Fatal("gen-2 tombstones dropped no pair; the corpus no longer exercises retraction")
	}
	// Every run also retracts the pairs a one-hop trust already covers, so
	// gen-1 commits its upserts plus those retracts; the pack parity test pins
	// that one-hop count exactly. Gen-2's whole intent set is in the golden.
	wantCommitted2 := want.Gen2Upserts.Count + want.Gen2Retracts.Count
	if res1.Committed <= want.Gen1Upserts.Count || res2.Committed != wantCommitted2 || res1.Unrouted+res2.Unrouted != 0 {
		t.Fatalf("committed gen-1=%d gen-2=%d unrouted=%d, want more than %d, exactly %d, and 0",
			res1.Committed, res2.Committed, res1.Unrouted+res2.Unrouted, want.Gen1Upserts.Count, wantCommitted2)
	}
	if g.nodeWrites+g.nodeRetracts != 0 {
		t.Fatalf("pilot touched nodes: %d writes, %d retracts", g.nodeWrites, g.nodeRetracts)
	}
	for _, e := range g.ownedBy(pilotSource) {
		if e.Props["writer_key"] != pilotSource || e.Props["mechanism"] != "role_chain" ||
			e.Props["scope_id"] != pilotScopeID || e.Props["rule_pack"] != pilotProducer {
			t.Fatalf("plugin edge carries the wrong host stamps: %v", e.Props)
		}
	}
}

// TestPilotConcurrentRetriesConverge runs one claim eight times at once, each
// a retry with its own fencing token, on a graph already holding gen-1. Every
// interleaving must leave the gen-2 golden graph.
func TestPilotConcurrentRetriesConverge(t *testing.T) {
	t.Parallel()
	gen1, gen2 := corpus(t)
	want := pilotGolden(t)
	g := newMemGraph(resourceUIDs(gen1)...)
	host := processHost(t, g)
	runGeneration(t, host, "gen-1", 1, gen1)

	const retries = 8
	var wg sync.WaitGroup
	errs := make(chan error, retries)
	for attempt := 1; attempt <= retries; attempt++ {
		wg.Add(1)
		go func(attempt int) {
			defer wg.Done()
			res, err := host.Run(context.Background(), extensionhost.Input{
				Claim: pilotClaim("gen-2", attempt, time.Now().Add(5*time.Minute)), Facts: gen2,
			})
			if err == nil && res.State != reducer.StateComplete {
				err = fmt.Errorf("attempt %d state %s", attempt, res.State)
			}
			errs <- err
		}(attempt)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := pluginDigest(t, g); got != want.Gen2Upserts {
		t.Fatalf("graph after %d concurrent retries = %+v, golden %+v", retries, got, want.Gen2Upserts)
	}
}

// TestPilotGrantGatesCommitNothing proves the three gates fail closed on the
// real binary: no grant refuses activation, and an edge grant bound to
// another domain or scope kind refuses the claim with an empty graph.
func TestPilotGrantGatesCommitNothing(t *testing.T) {
	t.Parallel()
	gen1, _ := corpus(t)
	uids := resourceUIDs(gen1)

	if _, err := extensionhost.NewHost(extensionhost.Config{
		Manifest: pilotManifest(t), Runner: extensionhost.ProcessRunner{Command: pilotBinary(t)},
		Grants: staticGrants(nil), Nodes: newMemGraph(), Edges: newMemGraph(),
	}); !errors.Is(err, extensionhost.ErrGrantDenied) {
		t.Fatalf("NewHost without grants = %v, want ErrGrantDenied", err)
	}

	mutations := map[string]func(*reducercontract.ReducerGrant){
		"other domain": func(g *reducercontract.ReducerGrant) { g.Domain = "iam_role_chain_other" },
		"other scope":  func(g *reducercontract.ReducerGrant) { g.Scope = "repository" },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			grants := pilotGrants(t)
			for i := range grants {
				if grants[i].Surface == reducercontract.ReducerSurfaceEdgeType {
					mutate(&grants[i])
				}
			}
			g := newMemGraph(uids...)
			host := newPilotHost(t, extensionhost.ProcessRunner{Command: pilotBinary(t)}, staticGrants(grants), g)
			_, err := host.Run(context.Background(), extensionhost.Input{
				Claim: pilotClaim("gen-1", 1, time.Now().Add(5*time.Minute)), Facts: gen1,
			})
			if !errors.Is(err, extensionhost.ErrGrantDenied) {
				t.Fatalf("host.Run under a mismatched grant = %v, want ErrGrantDenied", err)
			}
			if n := len(g.ownedBy(pilotSource)); n != 0 {
				t.Fatalf("%d edges committed under a mismatched grant", n)
			}
		})
	}
	t.Run("positive control", func(t *testing.T) {
		t.Parallel()
		g := newMemGraph(uids...)
		runGeneration(t, processHost(t, g), "gen-1", 1, gen1)
		if len(g.ownedBy(pilotSource)) == 0 {
			t.Fatal("matching grants committed nothing")
		}
	})
}

// TestPilotRefusesExpiredClaim proves the plugin, not only the host, refuses
// work past its deadline: nothing is committed.
func TestPilotRefusesExpiredClaim(t *testing.T) {
	t.Parallel()
	gen1, _ := corpus(t)
	g := newMemGraph(resourceUIDs(gen1)...)
	host := processHost(t, g)
	_, err := host.Run(context.Background(), extensionhost.Input{
		Claim: pilotClaim("gen-1", 1, time.Now().Add(-time.Minute)), Facts: gen1,
	})
	if err == nil {
		t.Fatal("expired claim ran")
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("expired claim failed as a cancellation, want a refusal: %v", err)
	}
	if n := len(g.ownedBy(pilotSource)); n != 0 {
		t.Fatalf("expired claim committed %d edges", n)
	}
}
