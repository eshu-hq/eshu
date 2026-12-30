// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// RetirementReport is the attributed path-conflict retirement statement's
// RETURN payload: the pre-delete incident-edge collection plus the retired
// Repository ids, one per RETURN row. The zero value is unattributed: the
// executor reported no RETURN rows (a backend that cannot return records,
// or a statement that is not the retirement).
type RetirementReport struct {
	// Dropped carries the first RETURN row's incident-edge collection.
	// Non-nil, even when empty, means the executor consumed the RETURN
	// record: an empty slice is an attributed edgeless retirement. Only
	// the first row's collection feeds the dropped-edge metrics; later
	// rows of a multi-node retirement are counted in the summary
	// relationships_deleted but not in the per-type split (#7324 item).
	Dropped []DroppedEdge
	// RetiredIDs carries every RETURN row's retired Repository id. Unlike
	// Dropped it drains all rows: a path holding two stale repositories
	// must invalidate both fingerprint sets (#8316).
	RetiredIDs []string
}

// ReportRetirementWriteCounts appends one entry carrying the retirement
// statement's RETURN payload. Bolt seams that consumed the statement's
// RETURN record pass what they collected; every other call passes the zero
// report, leaving the entry unattributed.
func ReportRetirementWriteCounts(ctx context.Context, cypher string, params map[string]any, counters WriteCounters, report RetirementReport) {
	WriteCountsCollectorFromContext(ctx).Add(WriteCountEntry{Cypher: cypher, Parameters: params, Counters: counters, Dropped: report.Dropped, RetiredIDs: report.RetiredIDs})
}

// IsRepositoryPathCleanupCypher reports whether cypher is the ATTRIBUTED
// path-conflict retirement statement. Bolt seams use it to decide whether a
// RETURN record is waiting to be consumed; identity is the constant
// itself, the same equality the Rule 1 guard pins. The bare retirement
// shape (node.RepositoryPathCleanupBareCypher, what the graph backend writers
// emit) carries no RETURN record, so it is deliberately not matched here:
// CollectRetirementReport leaves its result untouched and its entry
// stays unattributed.
func IsRepositoryPathCleanupCypher(cypher string) bool {
	return cypher == node.RepositoryPathCleanupCypher
}

// CollectRetirementReport consumes the retirement statement's RETURN records
// ahead of the summary Consume, returning the entry payload for
// ReportRetirementWriteCounts. It returns the zero report for every other
// statement without touching the result, so uncaptured and non-retirement
// runs pay one string comparison per statement. A retirement whose MATCH
// matched nothing yields zero records (steady state) and also returns the
// zero report; a matched edgeless retirement yields one record holding an
// empty dropped list, which parses to a non-nil empty slice (attributed,
// empty split). A record error here needs no separate return: the caller's
// Consume re-surfaces it and fails the statement the same way.
func CollectRetirementReport(ctx context.Context, cypher string, result neo4jdriver.ResultWithContext) RetirementReport {
	var report RetirementReport
	if !IsRepositoryPathCleanupCypher(cypher) {
		return report
	}
	if result == nil {
		return report
	}
	for result.Next(ctx) {
		record := result.Record()
		if record == nil {
			continue
		}
		if value, found := record.Get("retired_id"); found {
			if retiredID, ok := value.(string); ok && retiredID != "" {
				report.RetiredIDs = append(report.RetiredIDs, retiredID)
			}
		}
		if report.Dropped != nil {
			continue
		}
		value, found := record.Get("dropped")
		if !found {
			continue
		}
		report.Dropped = ParseDroppedEdges(value)
	}
	return report
}

// CollectRetiredRepositoryIDs drains the retirement statement's RETURN
// records for retired Repository ids (#8316), one per row. It is the
// id-only view of CollectRetirementReport for callers that never touch the
// dropped-edge metrics: same no-touch rule for other statements, same zero
// rows in steady state.
func CollectRetiredRepositoryIDs(ctx context.Context, cypher string, result neo4jdriver.ResultWithContext) []string {
	return CollectRetirementReport(ctx, cypher, result).RetiredIDs
}

// RetiredRepositoryObserver runs after a committed path-conflict retirement
// that deleted a Repository node, with the union of retired Repository ids
// across the call's reported attempts (#8316). The graph delete already
// committed, so an error is logged and never fails the write: the
// invalidation is best-effort, and the gap reconciliation re-derives any
// loss a failed observer call misses. Nil (the default) observes nothing.
type RetiredRepositoryObserver func(ctx context.Context, repoIDs []string) error

// unionRetiredRepositoryIDs returns the deduplicated retired Repository ids
// across every collected retirement entry, in first-seen order. Entries
// accumulate across driver retries, and a retry that matched nothing after
// an earlier attempt committed still leaves that attempt's ids behind, so
// the union — not the last entry — is the repair set.
func unionRetiredRepositoryIDs(entries []WriteCountEntry) []string {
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

// ParseDroppedEdges converts one RETURN dropped driver value to the entry
// payload: a list of {t, dir, src} maps. Malformed rows (not a map, or
// missing the type or direction) are skipped: the statement only ever
// collects well-formed maps, so anything else is driver-shape drift, not a
// dropped edge. A missing src becomes "": the writer classes it as other.
func ParseDroppedEdges(value any) []DroppedEdge {
	rows, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]DroppedEdge, 0, len(rows))
	for _, row := range rows {
		fields, ok := row.(map[string]any)
		if !ok {
			continue
		}
		direction, _ := fields["dir"].(string)
		edgeType, _ := fields["t"].(string)
		if direction == "" || edgeType == "" {
			continue
		}
		evidenceSource, _ := fields["src"].(string)
		out = append(out, DroppedEdge{Direction: direction, Type: edgeType, EvidenceSource: evidenceSource})
	}
	return out
}
