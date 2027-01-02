// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// MaxHops bounds a role chain. A principal that reaches a role only past this
// bound fails the claim closed (ErrHopBoundExceeded) instead of being
// silently truncated.
const MaxHops = 8

// ErrHopBoundExceeded means some principal reaches a role only through a
// chain longer than MaxHops. The plugin refuses the claim rather than emit a
// partial closure.
var ErrHopBoundExceeded = errors.New("role chain exceeds the hop bound")

// chain is one reachable pair and the shortest path that reaches it.
type chain struct {
	From, To string
	// Via lists the intermediate role uids, in order, excluding both ends.
	Via []string
}

// hops is the number of assumptions the chain takes.
func (c chain) hops() int { return len(c.Via) + 1 }

// reach walks g breadth-first from every node and returns every pair it
// reaches, one hop included, keyed "from>to". A visited set makes it
// cycle-safe, and a node never reaches itself. Successors are sorted, so the
// first shortest path found, and therefore Via, is deterministic. When withVia
// is true (the live view), a node still undiscovered after MaxHops levels
// returns ErrHopBoundExceeded. When withVia is false (the ever view used for
// retraction), paths beyond MaxHops are not expanded because no valid prior
// generation could have emitted a chain longer than MaxHops.
//
// Every reached pair becomes an intent, so the walk stops with
// ErrIntentQuotaExceeded the moment it passes limit: memory stays bounded by
// the quota rather than by the square of the principal count. withVia records
// paths only for the view whose chains are upserted; Via is nil otherwise and
// hops() is not meaningful on those pairs.
func reach(ctx context.Context, g trustGraph, limit int, withVia bool) (map[string]chain, error) {
	out := map[string]chain{}
	sources := make([]string, 0, len(g.next))
	for uid := range g.next {
		sources = append(sources, uid)
	}
	slices.Sort(sources)
	for _, src := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		parent := map[string]string{src: ""}
		frontier := []string{src}
		for depth := 1; len(frontier) > 0; depth++ {
			if depth > MaxHops && !withVia {
				break
			}
			var nextFrontier []string
			for _, at := range frontier {
				for _, to := range g.next[at] {
					if _, seen := parent[to]; seen {
						continue
					}
					if depth > MaxHops {
						return nil, ErrHopBoundExceeded
					}
					parent[to] = at
					nextFrontier = append(nextFrontier, to)
					if len(out) == limit {
						return nil, fmt.Errorf("%w: more than %d pairs", ErrIntentQuotaExceeded, limit)
					}
					c := chain{From: src, To: to}
					if withVia {
						c.Via = pathVia(parent, src, to)
					}
					out[src+">"+to] = c
				}
			}
			frontier = nextFrontier
		}
	}
	return out, nil
}

// pathVia rebuilds the intermediate nodes between src and to from the BFS
// parent map.
func pathVia(parent map[string]string, src, to string) []string {
	var rev []string
	for at := parent[to]; at != src; at = parent[at] {
		rev = append(rev, at)
	}
	slices.Reverse(rev)
	return rev
}
