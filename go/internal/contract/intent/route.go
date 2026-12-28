// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"context"
	"sort"
	"strings"
	"time"
)

// EdgeWriter writes and retracts canonical graph edges for one shared
// projection domain.
type EdgeWriter interface {
	RetractEdges(ctx context.Context, domain string, rows []Row, evidenceSource string) error
	WriteEdges(ctx context.Context, domain string, rows []Row, evidenceSource string) (WriteReport, error)
}

// PartitionLeaseManager manages partition leases for shared projection workers.
type PartitionLeaseManager interface {
	ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error)
	ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error
}

// AcceptedGenerationLookup returns the accepted generation for one bounded
// acceptance key.
type AcceptedGenerationLookup func(key AcceptanceKey) (string, bool)

// AcceptedGenerationPrefetch batches acceptance resolution for a set of intents.
type AcceptedGenerationPrefetch func(ctx context.Context, intents []Row) (AcceptedGenerationLookup, error)

const (
	// UnroutableReasonMissingRequiredField marks a row whose required MATCH
	// identifiers are absent.
	UnroutableReasonMissingRequiredField = "missing_required_field"
	// UnroutableReasonNoStatementForType marks a row whose type has no write
	// statement in this binary.
	UnroutableReasonNoStatementForType = "no_statement_for_type"
	// UnroutableReasonCodeCallShortfallWaitExceeded is the bounded unroutable
	// reason for code-call shortfall waits.
	UnroutableReasonCodeCallShortfallWaitExceeded = "code_call_shortfall_wait_exceeded"
)

// UnroutableRow identifies one intent row a canonical edge write could not route.
type UnroutableRow struct {
	IntentID         string
	ProjectionDomain string
	PartitionKey     string
	RepositoryID     string
	ScopeID          string
	GenerationID     string
	EvidenceSource   string
	Reason           string
	DecidedAt        time.Time
}

// WriteReport carries what a canonical edge write could not do.
type WriteReport struct {
	UnroutableRows []UnroutableRow
	SubmittedRows  int
	MatchedRows    int
}

// CarriesNoEdge reports whether a row exists to drive a retract or another
// control action rather than to write an edge of its own.
func CarriesNoEdge(row Row) bool {
	if IsRepoRefreshRow(row) {
		return true
	}
	action, ok := row.Payload["action"]
	if !ok {
		return false
	}
	s, isStr := action.(string)
	return isStr && s != "upsert"
}

// FilterUpsertRows returns rows whose payload action is "upsert" or absent.
func FilterUpsertRows(rows []Row) []Row {
	var result []Row
	for _, row := range rows {
		action, ok := row.Payload["action"]
		if ok {
			if s, isStr := action.(string); isStr && s != "upsert" {
				continue
			}
		}
		result = append(result, row)
	}
	return result
}

// RowRepoID extracts the repo id a row keys its readiness on.
func RowRepoID(row Row) string {
	repoID := payloadStr(row.Payload, "repo_id")
	if repoID == "" {
		repoID = strings.TrimSpace(row.RepositoryID)
	}
	return repoID
}

// UniqueRepositoryIDs returns the distinct, sorted, non-empty repository IDs.
func UniqueRepositoryIDs(rows []Row) []string {
	seen := make(map[string]struct{}, len(rows))
	repositoryIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		repositoryID := strings.TrimSpace(row.RepositoryID)
		if repositoryID == "" {
			continue
		}
		if _, ok := seen[repositoryID]; ok {
			continue
		}
		seen[repositoryID] = struct{}{}
		repositoryIDs = append(repositoryIDs, repositoryID)
	}
	sort.Strings(repositoryIDs)
	return repositoryIDs
}

// UnroutableRowForCodeCallShortfallWaitExceeded builds the dead-letter row.
func UnroutableRowForCodeCallShortfallWaitExceeded(row Row, evidenceSource string, decidedAt time.Time) UnroutableRow {
	return UnroutableRow{
		IntentID:         row.IntentID,
		ProjectionDomain: row.ProjectionDomain,
		PartitionKey:     row.PartitionKey,
		RepositoryID:     RowRepoID(row),
		ScopeID:          row.ScopeID,
		GenerationID:     row.GenerationID,
		EvidenceSource:   evidenceSource,
		Reason:           UnroutableReasonCodeCallShortfallWaitExceeded,
		DecidedAt:        decidedAt.UTC(),
	}
}
