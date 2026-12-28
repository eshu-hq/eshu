// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// racePG is the Postgres side of the TRACKED_BY race proof: the stored
// work_items_current winners and the active incident.record URLs. Each read
// takes its snapshot first and then fires the hook scripted for that read
// point, so the hook models a commit that lands just after the read.
type racePG struct {
	items     map[string]pgworkitem.CurrentItem
	incidents map[string]IncidentURL
	hooks     map[string]func()
}

func (pg *racePG) fire(point string) {
	if hook := pg.hooks[point]; hook != nil {
		delete(pg.hooks, point)
		hook()
	}
}

func (pg *racePG) ListCurrent(_ context.Context, scopeID string, keys []pgworkitem.Key) ([]pgworkitem.CurrentItem, error) {
	var out []pgworkitem.CurrentItem
	for _, key := range keys {
		if item, ok := pg.items[key.ProviderWorkItemID]; ok && item.ScopeID == scopeID {
			out = append(out, item)
		}
	}
	pg.fire("list_current")
	return out, nil
}

func (pg *racePG) ListByLinkFingerprints(_ context.Context, fps []string) ([]pgworkitem.CurrentItem, error) {
	var out []pgworkitem.CurrentItem
	for _, item := range pg.items {
		for _, link := range item.ExternalLinks {
			if slices.Contains(fps, link.URLFingerprint) {
				out = append(out, item)
				break
			}
		}
	}
	pg.fire("by_link")
	return out, nil
}

func (pg *racePG) ListActiveIncidentURLs(context.Context) ([]IncidentURL, error) {
	out := make([]IncidentURL, 0, len(pg.incidents))
	for _, inc := range pg.incidents {
		out = append(out, inc)
	}
	pg.fire("incidents")
	return out, nil
}

// truth is the Postgres-derived TRACKED_BY set of item id: the incident uids
// the stored row's links name among the active incidents.
func (pg *racePG) truth(id string) []string {
	item, ok := pg.items[id]
	if !ok {
		return nil
	}
	urls := make([]IncidentURL, 0, len(pg.incidents))
	for _, inc := range pg.incidents {
		urls = append(urls, inc)
	}
	row, _ := BuildIncidentIndex(urls).TrackingFor(item.ScopeID, item.WorkItem)
	return row.IncidentUIDs
}

// raceNode is one WorkItem in the in-memory graph: its fence, the TRACKED_BY
// sources pointing at it, and the tracking claim token it carries.
type raceNode struct {
	fence   Fence
	claim   string
	tracked map[string]bool
}

// raceGraph models the Neo4j writer's statement semantics on WorkItem nodes:
// fenced node create/update/delete, and TRACKED_BY merge/retract gated on
// the stored node carrying the row's exact fence and the writer's claim.
// Each statement runs atomically, as under the node write lock.
type raceGraph struct {
	nodes  map[string]*raceNode
	claims []string
}

func (g *raceGraph) WriteWorkItemGraph(_ context.Context, w Write) (WriteStats, error) {
	for _, n := range w.Nodes {
		fence := n.Fence.OrGeneration(w.GenerationID)
		node, ok := g.nodes[n.UID]
		switch {
		case !ok:
			g.nodes[n.UID] = &raceNode{fence: fence, tracked: map[string]bool{}}
		case !node.fence.After(fence):
			node.fence = fence
		}
	}
	for _, d := range w.Deletions {
		fence := d.Fence.OrGeneration(w.GenerationID)
		if node, ok := g.nodes[d.UID]; ok && !node.fence.After(fence) {
			delete(g.nodes, d.UID)
		}
	}
	return WriteStats{}, nil
}

func (g *raceGraph) winner(row TrackingRow) *raceNode {
	node, ok := g.nodes[row.UID]
	if !ok || node.fence != row.Fence {
		return nil
	}
	return node
}

// ClaimIncidentTracking models TrackingClaimCypher: stamp claim on each node
// that carries the row's exact fence.
func (g *raceGraph) ClaimIncidentTracking(_ context.Context, rows []TrackingRow, claim string) (ClaimResult, error) {
	g.claims = append(g.claims, claim)
	claimed := 0
	for _, row := range rows {
		if node := g.winner(row); node != nil {
			node.claim = claim
			claimed++
		}
	}
	return ClaimResult{Claimed: claimed, Counted: true}, nil
}

// owned is a node that still carries both the row's fence and claim.
func (g *raceGraph) owned(row TrackingRow, claim string) *raceNode {
	if node := g.winner(row); node != nil && node.claim == claim {
		return node
	}
	return nil
}

// WriteIncidentTracking models the merge, retract, and release statements,
// each its own transaction, gated on the node's fence and claim.
func (g *raceGraph) WriteIncidentTracking(_ context.Context, rows []TrackingRow, claim string) (WriteStats, error) {
	for _, row := range rows {
		if node := g.owned(row, claim); node != nil {
			for _, uid := range row.IncidentUIDs {
				node.tracked[uid] = true
			}
		}
	}
	for _, row := range rows {
		if node := g.owned(row, claim); node != nil {
			for uid := range node.tracked {
				if !slices.Contains(row.IncidentUIDs, uid) {
					delete(node.tracked, uid)
				}
			}
		}
	}
	released := 0
	for _, row := range rows {
		if node, ok := g.nodes[row.UID]; ok && node.claim == claim {
			node.claim = ""
			released++
		}
	}
	return WriteStats{TrackingReleased: released}, nil
}

func (g *raceGraph) ReleaseIncidentTracking(_ context.Context, rows []TrackingRow, claim string) error {
	for _, row := range rows {
		if node, ok := g.nodes[row.UID]; ok && node.claim == claim {
			node.claim = ""
		}
	}
	return nil
}

func (g *raceGraph) edges(uid string) []string {
	node, ok := g.nodes[uid]
	if !ok {
		return nil
	}
	out := []string{}
	for inc := range node.tracked {
		out = append(out, inc)
	}
	sort.Strings(out)
	return out
}

const (
	raceScope  = "jira:acme"
	raceItemID = "10001"
	raceURL    = "https://acme.pagerduty.com/incidents/PX"
	raceOther  = "https://acme.pagerduty.com/incidents/PY"
)

var raceT0 = time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)

func raceItem(gen string, token int64, urls ...string) pgworkitem.CurrentItem {
	links := make([]pgworkitem.ExternalLink, 0, len(urls))
	for _, u := range urls {
		links = append(links, pgworkitem.ExternalLink{URLFingerprint: IncidentFingerprint(u)})
	}
	return pgworkitem.CurrentItem{ScopeID: raceScope, WorkItem: pgworkitem.WorkItem{
		Fence:         fenced.Fence{GenerationID: gen, Token: token, ObservedAt: raceT0.Add(time.Duration(token) * time.Second)},
		Key:           pgworkitem.Key{Provider: "jira", ProviderWorkItemID: raceItemID},
		WorkItemKey:   "PROJ-1",
		ExternalLinks: links,
	}}
}

func incidentRecord(id, url string) facts.Envelope {
	return facts.Envelope{FactKind: factsincident.IncidentRecordFactKind, SchemaVersion: "1.0.0", Payload: map[string]any{
		"provider": "pagerduty", "provider_incident_id": id, "source_url": url,
	}}
}

// raceHarness wires one Projector over one racePG and raceGraph, so W
// (ProjectWorkItems) and R (ReconcileIncidentTracking) share the stores.
type raceHarness struct {
	t     *testing.T
	pg    *racePG
	graph *raceGraph
	p     *Projector
}

func newRaceHarness(t *testing.T) *raceHarness {
	pg := &racePG{items: map[string]pgworkitem.CurrentItem{}, incidents: map[string]IncidentURL{}, hooks: map[string]func(){}}
	graph := &raceGraph{nodes: map[string]*raceNode{}}
	return &raceHarness{t: t, pg: pg, graph: graph, p: &Projector{Rows: pg, Incidents: pg, Writer: graph}}
}

// commitItem stores item as the work_items_current winner, as the fenced
// read-model upsert does before the handler projects it.
func (h *raceHarness) commitItem(item pgworkitem.CurrentItem) {
	h.pg.items[item.ProviderWorkItemID] = item
}

// project runs W for item's generation.
func (h *raceHarness) project(item pgworkitem.CurrentItem) {
	h.t.Helper()
	write := pgworkitem.Write{ScopeID: raceScope, GenerationID: item.GenerationID, Items: []pgworkitem.WorkItem{item.WorkItem}}
	if _, err := h.p.ProjectWorkItems(context.Background(), write); err != nil {
		h.t.Fatalf("ProjectWorkItems() error = %v", err)
	}
}

// commitIncident activates (or, with tombstone, retires) incident id and
// runs R for the incident generation, as the routing handler does after
// its commit.
func (h *raceHarness) commitIncident(id, url string, tombstone bool) {
	h.t.Helper()
	if tombstone {
		delete(h.pg.incidents, id)
	} else {
		h.pg.incidents[id] = IncidentURL{ProviderIncidentID: id, URL: url}
	}
	if err := h.p.ReconcileIncidentTracking(context.Background(), "pd:acme", "pd-gen", []facts.Envelope{incidentRecord(id, url)}); err != nil {
		h.t.Fatalf("ReconcileIncidentTracking() error = %v", err)
	}
}

func (h *raceHarness) assertConverged() {
	h.t.Helper()
	uid := NodeUID(raceScope, "jira", raceItemID)
	if got, want := h.graph.edges(uid), h.pg.truth(raceItemID); !slices.Equal(got, nonNil(want)) {
		h.t.Fatalf("TRACKED_BY = %v, want the Postgres-derived set %v", got, want)
	}
}

// TestTrackedByConvergesUnderWriterReconcileInterleavings drives W and R
// through the scripted lost-edge interleavings of the #12263 F1 ruling and
// asserts the final TRACKED_BY set equals the Postgres-derived set.
func TestTrackedByConvergesUnderWriterReconcileInterleavings(t *testing.T) {
	t.Parallel()
	cases := map[string]func(h *raceHarness){
		// R commits while W is between its row read and its node write, so
		// R finds no node; W must still pick the incident up.
		"incident commits between the row read and the node write": func(h *raceHarness) {
			item := raceItem("g1", 1, raceURL)
			h.commitItem(item)
			h.pg.hooks["list_current"] = func() { h.commitIncident("PX", raceURL, false) }
			h.project(item)
		},
		// Case 1: W read the incidents before X committed, and R runs before
		// W's node exists at HEAD order; W's stale read must not decide.
		"incident commits right after the writer's incident read": func(h *raceHarness) {
			item := raceItem("g1", 1, raceURL)
			h.commitItem(item)
			h.pg.hooks["incidents"] = func() { h.commitIncident("PX", raceURL, false) }
			h.project(item)
		},
		// Case 2: the node exists, R merges X, and a replay of W holding a
		// stale incident read must not retract it.
		"writer replay holds a stale set while the reconcile merges": func(h *raceHarness) {
			item := raceItem("g1", 1, raceURL)
			h.commitItem(item)
			h.project(item)
			h.pg.hooks["incidents"] = func() { h.commitIncident("PX", raceURL, false) }
			h.project(item)
		},
		// Case 3: X is tombstoned while W holds a set that still has it.
		"incident tombstoned while the writer holds a stale set": func(h *raceHarness) {
			item := raceItem("g1", 1, raceURL)
			h.commitItem(item)
			h.commitIncident("PX", raceURL, false)
			h.project(item)
			h.pg.hooks["incidents"] = func() { h.commitIncident("PX", raceURL, true) }
			h.project(item)
		},
		// Case 4: R read a row fence that a newer W then replaced; R's stale
		// row must change nothing.
		"reconcile with a stale row fence against a newer writer": func(h *raceHarness) {
			old := raceItem("g1", 1, raceURL)
			h.commitItem(old)
			h.project(old)
			h.pg.incidents["PX"] = IncidentURL{ProviderIncidentID: "PX", URL: raceURL}
			h.pg.hooks["by_link"] = func() {
				newer := raceItem("g2", 2, raceOther)
				h.commitItem(newer)
				h.project(newer)
			}
			if err := h.p.ReconcileIncidentTracking(context.Background(), "pd:acme", "pd-gen", []facts.Envelope{incidentRecord("PX", raceURL)}); err != nil {
				t.Fatal(err)
			}
		},
		// Case 5: an older W generation finishes after a newer one.
		"two writer generations": func(h *raceHarness) {
			h.pg.incidents["PX"] = IncidentURL{ProviderIncidentID: "PX", URL: raceURL}
			old := raceItem("g1", 1)
			h.commitItem(old)
			h.pg.hooks["list_current"] = func() {
				newer := raceItem("g2", 2, raceURL)
				h.commitItem(newer)
				h.project(newer)
			}
			h.project(old)
		},
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newRaceHarness(t)
			script(h)
			h.assertConverged()
		})
	}
}

// TestTrackedByMovedIncidentURLKeepsTheOldItemEdgeUntilItReprojects pins
// the documented reach of R: it re-reads only the items that link a URL the
// incident generation carries. When incident PX moves from raceURL to
// raceOther, the item linking only raceURL keeps its edge until its own work
// item write re-projects it, and that write converges.
func TestTrackedByMovedIncidentURLKeepsTheOldItemEdgeUntilItReprojects(t *testing.T) {
	t.Parallel()
	h := newRaceHarness(t)
	item := raceItem("g1", 1, raceURL)
	h.commitItem(item)
	h.commitIncident("PX", raceURL, false)
	h.project(item)
	h.assertConverged()

	h.commitIncident("PX", raceOther, false)
	uid := NodeUID(raceScope, "jira", raceItemID)
	if got := h.graph.edges(uid); len(got) != 1 || len(h.pg.truth(raceItemID)) != 0 {
		t.Fatalf("after the URL move edges = %v, truth = %v; want the stale edge kept and an empty truth", got, h.pg.truth(raceItemID))
	}
	h.project(item)
	h.assertConverged()
}
