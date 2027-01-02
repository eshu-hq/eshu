// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pilot

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

const coexistAccount = "123456789012"

func coexistARN(name string) string { return "arn:aws:iam::" + coexistAccount + ":role/" + name }

func coexistUID(name string) string {
	return payload.CloudResourceUID(coexistAccount, "aws-global", "aws_iam_role", coexistARN(name))
}

func coexistRole(name string) reducer.Fact {
	arn := coexistARN(name)
	return reducer.Fact{
		Kind: "aws_resource", SchemaVersion: "1.0.0", StableKey: "res:" + name, ObservedAt: time.Unix(1700000000, 0).UTC(),
		Payload: map[string]any{
			"account_id": coexistAccount, "region": "aws-global", "resource_type": "aws_iam_role",
			"resource_id": arn, "arn": arn,
		},
	}
}

// coexistTrust says role trusts principal: an edge principal -> role.
func coexistTrust(role, principal string) reducer.Fact {
	return reducer.Fact{
		Kind: "aws_iam_permission", SchemaVersion: "1.0.0", StableKey: "perm:" + role + "<" + principal,
		ObservedAt: time.Unix(1700000000, 0).UTC(),
		Payload: map[string]any{
			"account_id": coexistAccount, "region": "aws-global", "principal_arn": coexistARN(role),
			"policy_source": "trust", "effect": "Allow", "assume_principals": []any{coexistARN(principal)},
		},
	}
}

func edgesOnPair(g *memGraph, src, dst string) map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]int{}
	for _, e := range g.edges {
		if e.Type == "CAN_ASSUME" && e.Source == src && e.Target == dst {
			key, _ := e.Props["writer_key"].(string)
			out[key]++
		}
	}
	return out
}

// TestPackAndPluginEdgesCoexistOnOnePair covers the moment both writers hold
// CAN_ASSUME on the same pair. Gen-1 has a -> b -> c, so the plugin writes the
// chain a>c. Gen-2 adds a direct trust a -> c: the pack writes a one-hop a>c,
// and the plugin, now seeing a one-hop pair, retracts its chain. In either
// run order the pair must hold two relationships while both are current, and
// each writer's retract must delete only its own.
func TestPackAndPluginEdgesCoexistOnOnePair(t *testing.T) {
	t.Parallel()
	gen1 := []reducer.Fact{
		coexistRole("a"), coexistRole("b"), coexistRole("c"),
		coexistTrust("b", "a"), coexistTrust("c", "b"),
	}
	gen2 := append(append([]reducer.Fact{}, gen1...), coexistTrust("c", "a"))
	a, c := coexistUID("a"), coexistUID("c")

	for _, packFirst := range []bool{true, false} {
		name := "plugin first"
		if packFirst {
			name = "pack first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newMemGraph(coexistUID("a"), coexistUID("b"), c)
			host := processHost(t, g)
			runPack(t, g, "gen-1", gen1)
			runGeneration(t, host, "gen-1", 1, gen1)
			if got := edgesOnPair(g, a, c); got[pilotSource] != 1 || got[packWriterKey] != 0 {
				t.Fatalf("after gen-1 a>c = %v, want the plugin chain alone", got)
			}

			if packFirst {
				runPack(t, g, "gen-2", gen2)
				if got := edgesOnPair(g, a, c); got[pilotSource] != 1 || got[packWriterKey] != 1 {
					t.Fatalf("pack gen-2 on a>c = %v, want both writers' edges side by side", got)
				}
				runGeneration(t, host, "gen-2", 1, gen2)
			} else {
				runGeneration(t, host, "gen-2", 1, gen2)
				if got := edgesOnPair(g, a, c); got[pilotSource] != 0 || got[packWriterKey] != 0 {
					t.Fatalf("plugin gen-2 on a>c = %v, want its chain retracted and no pack edge yet", got)
				}
				runPack(t, g, "gen-2", gen2)
			}
			if got := edgesOnPair(g, a, c); got[pilotSource] != 0 || got[packWriterKey] != 1 {
				t.Fatalf("after gen-2 a>c = %v, want only the pack's one-hop edge", got)
			}
		})
	}
}
