// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"sort"
	"strings"
	"time"

	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

// BuildStats reports what a build decided before any write.
type BuildStats struct {
	// Edges counts desired edges, TRACKED_BY included.
	Edges int
	// AmbiguousSkipped counts TRACKED_BY candidates withheld because more
	// than one distinct Incident uid carries the link's fingerprint.
	AmbiguousSkipped int
	// UnmappedSkipped counts issue links whose link_type maps to no edge
	// (only Jira "Blocks" and "Relates" do) or whose direction is neither
	// inward nor outward.
	UnmappedSkipped int
	// UndecodableSkipped counts incident.record facts the tracking reconcile
	// could not decode; the incident routing handler quarantines them.
	UndecodableSkipped int
}

// IncidentURL is one active incident.record fact's identity and sanitized
// URL (sanitized_html_url, else source_url).
type IncidentURL struct {
	ProviderIncidentID string
	URL                string
}

// IncidentIndex maps an incident URL fingerprint to the distinct Incident
// uids that carry it.
type IncidentIndex map[string][]string

// BuildIncidentIndex indexes incidents by IncidentFingerprint. An incident
// with a blank id or a URL that does not sanitize is skipped.
func BuildIncidentIndex(incidents []IncidentURL) IncidentIndex {
	sets := map[string]map[string]struct{}{}
	for _, inc := range incidents {
		id := strings.TrimSpace(inc.ProviderIncidentID)
		fp := IncidentFingerprint(inc.URL)
		if id == "" || fp == "" {
			continue
		}
		if sets[fp] == nil {
			sets[fp] = map[string]struct{}{}
		}
		sets[fp][IncidentUID(id)] = struct{}{}
	}
	out := make(IncidentIndex, len(sets))
	for fp, set := range sets {
		uids := make([]string, 0, len(set))
		for uid := range set {
			uids = append(uids, uid)
		}
		sort.Strings(uids)
		out[fp] = uids
	}
	return out
}

// TrackingFor returns the item's desired TRACKED_BY row: every Incident uid
// that alone carries one of the item's link fingerprints. A fingerprint more
// than one distinct Incident carries is ambiguous and adds nothing.
func (idx IncidentIndex) TrackingFor(scopeID string, item pgworkitem.WorkItem) (TrackingRow, int) {
	row := TrackingRow{UID: itemUID(scopeID, item.Key), ScopeID: scopeID, Fence: Fence(item.Fence), IncidentUIDs: []string{}}
	ambiguous := 0
	seen := map[string]struct{}{}
	for _, link := range item.ExternalLinks {
		fp := strings.TrimSpace(link.URLFingerprint)
		uids := idx[fp]
		switch {
		case fp == "" || len(uids) == 0:
			continue
		case len(uids) > 1:
			ambiguous++
			continue
		}
		if _, dup := seen[uids[0]]; !dup {
			seen[uids[0]] = struct{}{}
			row.IncidentUIDs = append(row.IncidentUIDs, uids[0])
		}
	}
	sort.Strings(row.IncidentUIDs)
	return row, ambiguous
}

// BuildGraph builds the WorkItem nodes for the stored winning rows of one
// scope, their tombstone deletions, and each node's TRACKED_BY row. The rows
// must be the winners read back from work_items_current, so every node
// carries the fence the read model kept.
func BuildGraph(scopeID, generationID string, rows []pgworkitem.CurrentItem, deletions []pgworkitem.Deletion, incidents IncidentIndex) (Write, []TrackingRow, BuildStats) {
	write := Write{ScopeID: scopeID, GenerationID: generationID}
	var stats BuildStats
	tracking := make([]TrackingRow, 0, len(rows))
	for _, row := range rows {
		if row.ScopeID != scopeID {
			continue
		}
		item := row.WorkItem
		item.Fence = item.OrGeneration(generationID)
		node, unmapped := buildNode(scopeID, item)
		stats.UnmappedSkipped += unmapped
		stats.Edges += len(node.RepositoryIDs) + len(node.Edges)
		if node.ParentKey != "" {
			stats.Edges++
		}
		write.Nodes = append(write.Nodes, node)
		track, ambiguous := incidents.TrackingFor(scopeID, item)
		stats.AmbiguousSkipped += ambiguous
		stats.Edges += len(track.IncidentUIDs)
		tracking = append(tracking, track)
	}
	for _, del := range deletions {
		write.Deletions = append(write.Deletions, Deletion{
			UID:   itemUID(scopeID, del.Key),
			Fence: Fence(del.OrGeneration(generationID)),
		})
	}
	sort.Slice(write.Nodes, func(i, j int) bool { return write.Nodes[i].UID < write.Nodes[j].UID })
	sort.Slice(write.Deletions, func(i, j int) bool { return write.Deletions[i].UID < write.Deletions[j].UID })
	sort.Slice(tracking, func(i, j int) bool { return tracking[i].UID < tracking[j].UID })
	return write, tracking, stats
}

// BuildTracking builds the desired TRACKED_BY row of every stored row, each
// under the row's own work item scope. A row whose fence has no generation
// takes generationID, the same default BuildGraph gives the node. With a nil
// index every row has an empty set: those are the rows the projector claims
// before it reads the active incidents.
func BuildTracking(rows []pgworkitem.CurrentItem, generationID string, incidents IncidentIndex) ([]TrackingRow, BuildStats) {
	var stats BuildStats
	tracking := make([]TrackingRow, 0, len(rows))
	for _, row := range rows {
		item := row.WorkItem
		item.Fence = item.OrGeneration(generationID)
		track, ambiguous := incidents.TrackingFor(row.ScopeID, item)
		stats.AmbiguousSkipped += ambiguous
		stats.Edges += len(track.IncidentUIDs)
		tracking = append(tracking, track)
	}
	sort.Slice(tracking, func(i, j int) bool { return tracking[i].UID < tracking[j].UID })
	return tracking, stats
}

// itemUID is NodeUID over a trimmed read-model key, so a node, its tracking
// row, and its tombstone always agree on the uid.
func itemUID(scopeID string, key pgworkitem.Key) string {
	return NodeUID(scopeID, strings.TrimSpace(key.Provider), strings.TrimSpace(key.ProviderWorkItemID))
}

func buildNode(scopeID string, item pgworkitem.WorkItem) (Node, int) {
	key := strings.TrimSpace(item.WorkItemKey)
	parent := strings.TrimSpace(item.ParentKey)
	if parent == key {
		parent = ""
	}
	node := Node{
		UID:           itemUID(scopeID, item.Key),
		Provider:      strings.TrimSpace(item.Provider),
		Key:           key,
		ParentKey:     parent,
		Fence:         Fence(item.Fence),
		Properties:    nodeProperties(item, key, parent),
		RepositoryIDs: cleanSorted(item.LinkedRepositoryIDs),
	}
	edges, unmapped := issueLinkEdges(key, item.IssueLinks)
	node.Edges = edges
	return node, unmapped
}

// issueLinkEdges maps Jira issue links to BLOCKS and RELATES_TO. BLOCKS
// normalizes to blocker -> blocked: an outward "Blocks" link means this item
// blocks the target, an inward one means the target blocks this item.
// RELATES_TO is symmetric, so both reports normalize to one edge from the
// lexically smaller work_item_key. Any other link type writes nothing.
func issueLinkEdges(self string, links []pgworkitem.IssueLink) ([]Edge, int) {
	seen := map[Edge]struct{}{}
	unmapped := 0
	for _, link := range links {
		target := strings.TrimSpace(link.TargetWorkItemKey)
		if target == "" || target == self {
			continue
		}
		direction := Direction("")
		switch strings.ToLower(strings.TrimSpace(link.Direction)) {
		case "outward":
			direction = Outbound
		case "inward":
			direction = Inbound
		}
		var edge Edge
		switch strings.ToLower(strings.TrimSpace(link.LinkType)) {
		case "blocks":
			if direction == "" {
				unmapped++
				continue
			}
			edge = Edge{Type: RelBlocks, Direction: direction, TargetKey: target}
		case "relates":
			edge = Edge{Type: RelRelatesTo, Direction: Outbound, TargetKey: target}
			if target < self {
				edge.Direction = Inbound
			}
		default:
			unmapped++
			continue
		}
		seen[edge] = struct{}{}
	}
	edges := make([]Edge, 0, len(seen))
	for e := range seen {
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool { return edgeKey(edges[i]) < edgeKey(edges[j]) })
	return edges, unmapped
}

func edgeKey(e Edge) string { return e.Type + "|" + string(e.Direction) + "|" + e.TargetKey }

// EdgeKey is the keep-list identity the writer compares stored edges with.
func EdgeKey(e Edge) string { return edgeKey(e) }

// nodeProperties is the WorkItem property set. It is the read model's own
// non-personal columns: assignee and reporter identity are never stored.
func nodeProperties(item pgworkitem.WorkItem, key, parent string) map[string]any {
	return map[string]any{
		"name":                  key,
		"work_item_key":         key,
		"provider":              item.Provider,
		"provider_work_item_id": item.ProviderWorkItemID,
		"project_key":           item.ProjectKey,
		"project_name":          item.ProjectName,
		"issue_type":            item.IssueType,
		"status":                item.Status,
		"priority":              item.Priority,
		"resolution":            item.Resolution,
		"summary":               item.Summary,
		"source_url":            item.SourceURL,
		"parent_key":            parent,
		"epic_key":              item.EpicKey,
		"sprint_name":           item.SprintName,
		"sprint_state":          item.SprintState,
		"labels":                nonNil(item.Labels),
		"components":            nonNil(item.Components),
		"fix_versions":          nonNil(item.FixVersions),
		"created_at":            formatTime(item.CreatedAt),
		"updated_at":            formatTime(item.UpdatedAt),
		"resolved_at":           formatTime(item.ResolvedAt),
	}
}

func formatTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func cleanSorted(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if _, dup := seen[v]; v == "" || dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
