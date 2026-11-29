// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"errors"
	"fmt"
	"time"
)

// The admin_replay_requests ledger records a count and a string list per
// key. The helpers below encode each keyed operation's outcome into that
// shape and rebuild the duplicate answer from it (#11759). Every recorded
// string comes from PostgreSQL or a formatted timestamp, so none can hold
// the NUL byte the JSONB work_item_ids column rejects.

// errUnreadableOutcome reports a completed key whose recorded list does not
// decode for the operation.
var errUnreadableOutcome = errors.New("recorded idempotency outcome does not decode for this operation")

// workItemReplayBody is the dead-letter and skip duplicate answer: the
// recorded count and work item ids. The ledger holds no rows, so it carries
// no items.
func workItemReplayBody(claim ReplayIdempotencyClaim, key string) map[string]any {
	return map[string]any{
		"count":           claim.ReplayedCount,
		"work_item_ids":   orEmptyStrings(claim.WorkItemIDs),
		"idempotency_key": key,
		"duplicate":       true,
	}
}

// backfillOutcome records the request id and its creation time at full
// precision.
func backfillOutcome(row *BackfillRequest) []string {
	return []string{row.BackfillRequestID, row.CreatedAt.UTC().Format(time.RFC3339Nano)}
}

// backfillBody is the backfill answer, keyless or first keyed.
func backfillBody(row *BackfillRequest) map[string]any {
	result := map[string]any{
		"backfill_request_id": row.BackfillRequestID,
		"created_at":          row.CreatedAt.Format(time.RFC3339),
	}
	if row.ScopeID != nil {
		result["scope_id"] = *row.ScopeID
	}
	if row.GenerationID != nil {
		result["generation_id"] = *row.GenerationID
	}
	if row.OperatorNote != nil {
		result["operator_note"] = *row.OperatorNote
	}
	return map[string]any{"status": "accepted", "backfill_request": result}
}

// backfillReplayBody rebuilds the first backfill answer from the recorded
// id and time plus the request's own inputs, which the fingerprint proved
// equal to the first request's. The store persists only non-empty trimmed
// inputs, so only those become fields again.
func backfillReplayBody(claim ReplayIdempotencyClaim, in BackfillInput, key string) (map[string]any, error) {
	if len(claim.WorkItemIDs) != 2 {
		return nil, fmt.Errorf("%w: backfill recorded %d values, want 2", errUnreadableOutcome, len(claim.WorkItemIDs))
	}
	createdAt, err := time.Parse(time.RFC3339Nano, claim.WorkItemIDs[1])
	if err != nil {
		return nil, fmt.Errorf("%w: backfill created_at: %w", errUnreadableOutcome, err)
	}
	body := backfillBody(&BackfillRequest{
		BackfillRequestID: claim.WorkItemIDs[0],
		ScopeID:           optionalString(in.ScopeID),
		GenerationID:      optionalString(in.GenerationID),
		OperatorNote:      optionalString(in.OperatorNote),
		CreatedAt:         createdAt,
	})
	body["idempotency_key"], body["duplicate"] = key, true
	return body, nil
}

// optionalString is nil for an empty value, as the store leaves the column
// NULL.
func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// workspaceReindexBody is the workspace reindex answer for the formatted
// fleet watermark.
func workspaceReindexBody(req reindexRequest, requestedAt string) map[string]any {
	return map[string]any{
		"status":       "accepted",
		"ingester":     req.Ingester,
		"scope":        req.Scope,
		"force":        true,
		"requested_at": requestedAt,
		"detail":       reindexAcceptedDetail,
	}
}

// workspaceReindexReplayBody answers the recorded fleet watermark verbatim:
// the client keeps it as its fleet_requested_at handle.
func workspaceReindexReplayBody(claim ReplayIdempotencyClaim, req reindexRequest, key string) (map[string]any, error) {
	if len(claim.WorkItemIDs) != 1 {
		return nil, fmt.Errorf("%w: workspace reindex recorded %d values, want 1", errUnreadableOutcome, len(claim.WorkItemIDs))
	}
	body := workspaceReindexBody(req, claim.WorkItemIDs[0])
	body["idempotency_key"], body["duplicate"] = key, true
	return body, nil
}

// repositoryReindexEntry is one recorded repository watermark, with
// requested_at already formatted.
type repositoryReindexEntry struct {
	repositoryID, scopeID, requestedAt string
}

// repositoryReindexOutcome flattens the entries into repository_id,
// scope_id, requested_at triples.
func repositoryReindexOutcome(entries []repositoryReindexEntry) []string {
	out := make([]string, 0, 3*len(entries))
	for _, entry := range entries {
		out = append(out, entry.repositoryID, entry.scopeID, entry.requestedAt)
	}
	return out
}

// repositoryReindexBody is the repository reindex answer.
func repositoryReindexBody(req reindexRequest, entries []repositoryReindexEntry) map[string]any {
	repositories := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		repositories = append(repositories, map[string]any{
			"repository_id": entry.repositoryID,
			"scope_id":      entry.scopeID,
			"requested_at":  entry.requestedAt,
		})
	}
	return map[string]any{
		"status":       "accepted",
		"ingester":     req.Ingester,
		"scope":        req.Scope,
		"force":        true,
		"repositories": repositories,
		"detail":       repositoryReindexAcceptedDetail,
	}
}

// repositoryReindexReplayBody rebuilds the repositories from the recorded
// triples.
func repositoryReindexReplayBody(claim ReplayIdempotencyClaim, req reindexRequest, key string) (map[string]any, error) {
	ids := claim.WorkItemIDs
	if len(ids)%3 != 0 || len(ids)/3 != claim.ReplayedCount {
		return nil, fmt.Errorf("%w: repository reindex recorded %d values for count %d", errUnreadableOutcome, len(ids), claim.ReplayedCount)
	}
	entries := make([]repositoryReindexEntry, 0, len(ids)/3)
	for i := 0; i < len(ids); i += 3 {
		entries = append(entries, repositoryReindexEntry{repositoryID: ids[i], scopeID: ids[i+1], requestedAt: ids[i+2]})
	}
	body := repositoryReindexBody(req, entries)
	body["idempotency_key"], body["duplicate"] = key, true
	return body, nil
}
