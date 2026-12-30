// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"log/slog"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// unionRetiredRepositoryIDs returns the deduplicated retired Repository ids
// across every collected retirement entry, in first-seen order. Entries
// accumulate across driver retries, and a retry that matched nothing after
// an earlier attempt committed still leaves that attempt's ids behind, so
// the union — not the last entry — is the repair set.
func unionRetiredRepositoryIDs(entries []sourcecypher.WriteCountEntry) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, entry := range entries {
		for _, id := range entry.RetiredIDs {
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// reportRepositoryRetirement publishes what the committed path-conflict
// retirement deleted (#7324).
func (w *CanonicalNodeWriter) reportRepositoryRetirement(
	ctx context.Context,
	mat canonical.CanonicalMaterialization,
	collector *sourcecypher.WriteCountsCollector,
) {
	if collector == nil || mat.Repository == nil {
		return
	}
	entries := collector.Entries()
	fields := []any{
		"scope_id", mat.ScopeID,
		"generation_id", mat.GenerationID,
		"repo_id", mat.Repository.RepoID,
		"path", mat.Repository.Path,
	}
	if len(entries) == 0 {
		slog.DebugContext(ctx, "canonical repository retirement not counted: executor reported no write summary",
			append(fields, "deletes_counted", false, "attribution", false)...)
		return
	}
	if w.retiredRepositoryObserver != nil {
		if retired := unionRetiredRepositoryIDs(entries); len(retired) > 0 {
			if err := w.retiredRepositoryObserver(ctx, retired); err != nil {
				slog.WarnContext(ctx, "canonical repository retirement observer failed",
					append(fields, "retired_ids", retired, "error", err)...)
			}
		}
	}
	last := entries[len(entries)-1]
	counters := last.Counters
	if counters.NodesDeleted == 0 {
		return
	}
	outcome, level := telemetry.RepositoryRetirementOutcomeClean, slog.LevelInfo
	if counters.RelationshipsDeleted > 0 {
		outcome, level = telemetry.RepositoryRetirementOutcomeDroppedRelationships, slog.LevelWarn
	}
	if w.instruments != nil && w.instruments.CanonicalRepositoryRetirements != nil {
		w.instruments.CanonicalRepositoryRetirements.Add(ctx, 1, metric.WithAttributes(telemetry.AttrOutcome(outcome)))
	}
	fields = append(fields,
		"nodes_deleted", counters.NodesDeleted,
		"relationships_deleted", counters.RelationshipsDeleted,
		"deletes_counted", true,
		"outcome", outcome,
	)
	if last.Dropped == nil {
		slog.Log(ctx, level, "canonical repository retired", append(fields, "attribution", false)...)
		return
	}
	split := summarizeDroppedEdges(last.Dropped)
	if w.instruments != nil && w.instruments.CanonicalRepositoryRetiredRelationships != nil {
		for bucket, count := range split.buckets {
			w.instruments.CanonicalRepositoryRetiredRelationships.Add(ctx, count, metric.WithAttributes(
				telemetry.AttrDirection(bucket.direction),
				telemetry.AttrEdgeClass(bucket.class),
			))
		}
	}
	slog.Log(ctx, level, "canonical repository retired", append(fields,
		"attribution", true,
		"dropped_incoming", split.incoming,
		"dropped_outgoing", split.outgoing,
		"dropped_by_type", split.byType,
	)...)
}

type retiredRelationshipBucket struct {
	direction string
	class     string
}

type droppedEdgeSplit struct {
	buckets  map[retiredRelationshipBucket]int64
	incoming int64
	outgoing int64
	byType   map[string]int64
}

const droppedEdgeTypeLogCap = 10

func summarizeDroppedEdges(dropped []sourcecypher.DroppedEdge) droppedEdgeSplit {
	split := droppedEdgeSplit{buckets: map[retiredRelationshipBucket]int64{}}
	byTypeCounts := map[string]int64{}
	for _, edge := range dropped {
		direction := telemetry.RetiredRelationshipDirectionIncoming
		if edge.Direction == sourcecypher.DroppedEdgeOutgoing {
			direction = telemetry.RetiredRelationshipDirectionOutgoing
		}
		var class string
		switch {
		case edge.EvidenceSource == "":
			class = telemetry.RetiredRelationshipClassOther
		case strings.HasPrefix(edge.EvidenceSource, "projector/"):
			class = telemetry.RetiredRelationshipClassProjector
		default:
			class = telemetry.RetiredRelationshipClassReducer
		}
		split.buckets[retiredRelationshipBucket{direction: direction, class: class}]++
		if direction == telemetry.RetiredRelationshipDirectionOutgoing {
			split.outgoing++
		} else {
			split.incoming++
		}
		byTypeCounts[direction+":"+edge.Type]++
	}
	type typeCount struct {
		name  string
		count int64
	}
	ranked := make([]typeCount, 0, len(byTypeCounts))
	for name, count := range byTypeCounts {
		ranked = append(ranked, typeCount{name: name, count: count})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].count != ranked[j].count {
			return ranked[i].count > ranked[j].count
		}
		return ranked[i].name < ranked[j].name
	})
	split.byType = make(map[string]int64, min(len(ranked), droppedEdgeTypeLogCap)+1)
	for i, entry := range ranked {
		if i >= droppedEdgeTypeLogCap {
			break
		}
		split.byType[entry.name] = entry.count
	}
	split.byType["overflow_n"] = int64(max(len(ranked)-droppedEdgeTypeLogCap, 0))
	return split
}
