// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/decode"
	workitemdecode "github.com/eshu-hq/eshu/go/internal/query/decode/workitem"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func (s PostgresIncidentContextStore) readIncidentReviewWorkItemEvidence(
	ctx context.Context,
	evidence []model.IncidentContextEvidenceEdge,
) ([]model.IncidentContextEvidenceEdge, error) {
	commitSHA := incidentSelectedCommitSHA(evidence)
	if commitSHA == "" {
		return nil, nil
	}
	// A scoped caller with no grant reads no review evidence: every read
	// below would otherwise run with empty grant arrays, which their SQL
	// reads as unscoped (see access.go).
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return nil, nil
	}
	pullRequests, err := s.readIncidentPullRequestsByCommit(ctx, commitSHA)
	if err != nil {
		return nil, err
	}
	issueKeys := incidentReviewIssueKeys(pullRequests)
	workItems, err := s.readIncidentWorkItemsByKeys(ctx, issueKeys)
	if err != nil {
		return nil, err
	}
	projectMetadata, err := s.readIncidentWorkItemProjectMetadata(ctx, workItems)
	if err != nil {
		return nil, err
	}
	statusMetadata, err := s.readIncidentWorkItemStatusMetadata(ctx, workItems)
	if err != nil {
		return nil, err
	}
	return buildIncidentReviewWorkItemEvidence(incidentReviewWorkItemInput{
		CommitSHA:       commitSHA,
		PullRequests:    pullRequests,
		WorkItems:       workItems,
		ProjectMetadata: projectMetadata,
		StatusMetadata:  statusMetadata,
	}), nil
}

func incidentSelectedCommitSHA(edges []model.IncidentContextEvidenceEdge) string {
	for _, edge := range edges {
		if edge.Slot != model.IncidentSlotCommit {
			continue
		}
		switch edge.TruthLabel {
		case model.IncidentTruthExact, model.IncidentTruthDerived:
			return strings.TrimSpace(edge.Value["commit_sha"])
		default:
			return ""
		}
	}
	return ""
}

func (s PostgresIncidentContextStore) readIncidentPullRequestsByCommit(
	ctx context.Context,
	commitSHA string,
) ([]incidentPullRequestEvidence, error) {
	// The grant binds in SQL before the limit (#11871): without it,
	// out-of-grant rows fill the LIMIT window and hide in-grant rows from a
	// scoped caller. An empty grant reads nothing at all.
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return nil, nil
	}
	rows, err := s.queryer().QueryContext(
		ctx,
		incidentsql.ListPullRequestsByCommitQuery,
		commitSHA,
		incidentRuntimeEvidenceLimit+1,
		array.Of(access.AllowedRepositoryIDs),
		array.Of(access.AllowedScopeIDs),
	)
	if err != nil {
		return nil, fmt.Errorf("list incident pull requests by commit: %w", err)
	}
	defer func() { _ = rows.Close() }()
	pullRequests := make([]incidentPullRequestEvidence, 0)
	for rows.Next() {
		var pullRequest incidentPullRequestEvidence
		if err := rows.Scan(
			&pullRequest.TriggerID,
			&pullRequest.Provider,
			&pullRequest.RepositoryFullName,
			&pullRequest.CommitSHA,
			&pullRequest.Number,
			&pullRequest.URL,
			&pullRequest.Title,
		); err != nil {
			return nil, fmt.Errorf("scan incident pull request: %w", err)
		}
		pullRequests = append(pullRequests, pullRequest)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan incident pull requests: %w", err)
	}
	return pullRequests, nil
}

func (s PostgresIncidentContextStore) readIncidentWorkItemsByKeys(
	ctx context.Context,
	keys []string,
) ([]incidentWorkItemRecord, error) {
	// The grant binds in SQL before the limit (#11871): without it,
	// out-of-grant rows fill the LIMIT window and hide in-grant rows from a
	// scoped caller. An empty grant reads nothing at all.
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return nil, nil
	}
	records := make([]incidentWorkItemRecord, 0)
	for _, key := range keys {
		rows, err := s.queryIncidentContextRows(
			ctx,
			incidentsql.ListWorkItemRecordsByKeyQuery,
			key,
			incidentRuntimeEvidenceLimit+1,
			array.Of(access.AllowedRepositoryIDs),
			array.Of(access.AllowedScopeIDs),
		)
		if err != nil {
			return nil, fmt.Errorf("list incident work item records: %w", err)
		}
		for _, row := range rows {
			record, ok := decodeIncidentWorkItemRecord(row)
			if !ok {
				continue
			}
			records = append(records, record)
		}
	}
	return records, nil
}

func (s PostgresIncidentContextStore) readIncidentWorkItemProjectMetadata(
	ctx context.Context,
	records []incidentWorkItemRecord,
) ([]incidentWorkItemProjectMetadata, error) {
	projectIDs := incidentWorkItemProjectIDs(records)
	metadata := make([]incidentWorkItemProjectMetadata, 0, len(projectIDs))
	for _, projectID := range projectIDs {
		rows, err := s.queryIncidentContextRows(
			ctx,
			incidentsql.ListWorkItemProjectMetadataByIDQuery,
			projectID,
			incidentRuntimeEvidenceLimit+1,
		)
		if err != nil {
			return nil, fmt.Errorf("list incident work item project metadata: %w", err)
		}
		for _, row := range rows {
			decoded, ok := decodeIncidentWorkItemProjectMetadata(row)
			if !ok {
				continue
			}
			metadata = append(metadata, decoded)
		}
	}
	return metadata, nil
}

func (s PostgresIncidentContextStore) readIncidentWorkItemStatusMetadata(
	ctx context.Context,
	records []incidentWorkItemRecord,
) ([]incidentWorkItemStatusMetadata, error) {
	statusIDs := incidentWorkItemStatusIDs(records)
	metadata := make([]incidentWorkItemStatusMetadata, 0, len(statusIDs))
	for _, statusID := range statusIDs {
		rows, err := s.queryIncidentContextRows(
			ctx,
			incidentsql.ListWorkItemStatusMetadataByIDQuery,
			statusID,
			incidentRuntimeEvidenceLimit+1,
		)
		if err != nil {
			return nil, fmt.Errorf("list incident work item status metadata: %w", err)
		}
		for _, row := range rows {
			decoded, ok := decodeIncidentWorkItemStatusMetadata(row)
			if !ok {
				continue
			}
			metadata = append(metadata, decoded)
		}
	}
	return metadata, nil
}

func incidentWorkItemProjectIDs(records []incidentWorkItemRecord) []string {
	ids := make([]string, 0)
	for _, record := range records {
		ids = appendIncidentReviewDistinct(ids, record.ProjectID)
	}
	return ids
}

func incidentWorkItemStatusIDs(records []incidentWorkItemRecord) []string {
	ids := make([]string, 0)
	for _, record := range records {
		ids = appendIncidentReviewDistinct(ids, record.StatusID)
	}
	return ids
}

func incidentReviewIssueKeys(
	pullRequests []incidentPullRequestEvidence,
) []string {
	keys := make([]string, 0)
	for _, pullRequest := range pullRequests {
		for _, key := range incidentIssueKeys(pullRequest.Title) {
			keys = appendIncidentIssueKey(keys, key)
		}
	}
	return keys
}

func appendIncidentIssueKey(keys []string, value string) []string {
	return appendIncidentReviewDistinct(keys, value)
}

func appendIncidentReviewDistinct(values []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// decodeIncidentWorkItemRecord decodes one work_item.record fact row through
// the typed seam. ok is false when the fact is missing its required identity
// anchor (provider_work_item_id or work_item_key) — the caller drops it
// rather than emitting an empty-identity row.
func decodeIncidentWorkItemRecord(row incidentContextFactRow) (incidentWorkItemRecord, bool) {
	record, err := workitemdecode.DecodeRecord(workitemdecode.DecodeInput{FactID: row.FactID, SchemaVersion: row.SchemaVersion, Payload: row.Payload})
	if err != nil {
		workitemdecode.LogEvidenceDecodeDrop(err)
		return incidentWorkItemRecord{}, false
	}
	return incidentWorkItemRecord{
		FactID:      row.FactID,
		Provider:    record.Provider,
		WorkItemID:  record.ProviderWorkItemID,
		WorkItemKey: record.WorkItemKey,
		Summary:     decode.DerefString(record.Summary),
		StatusID:    decode.DerefString(record.StatusID),
		StatusName:  decode.DerefString(record.StatusName),
		ProjectID:   decode.DerefString(record.ProjectID),
		ProjectKey:  decode.DerefString(record.ProjectKey),
		SourceURL:   decode.DerefString(record.SourceURL),
	}, true
}

// decodeIncidentWorkItemProjectMetadata decodes one
// work_item.project_metadata fact row through the typed seam. ok is false
// when the fact failed decode (only "provider" is required for this kind).
func decodeIncidentWorkItemProjectMetadata(row incidentContextFactRow) (incidentWorkItemProjectMetadata, bool) {
	metadata, err := workitemdecode.DecodeProjectMetadata(workitemdecode.DecodeInput{FactID: row.FactID, SchemaVersion: row.SchemaVersion, Payload: row.Payload})
	if err != nil {
		workitemdecode.LogEvidenceDecodeDrop(err)
		return incidentWorkItemProjectMetadata{}, false
	}
	return incidentWorkItemProjectMetadata{
		FactID:          row.FactID,
		Provider:        metadata.Provider,
		ProjectID:       decode.DerefString(metadata.ProjectID),
		ProjectKey:      decode.DerefString(metadata.ProjectKey),
		VisibilityState: decode.DerefString(metadata.VisibilityState),
	}, true
}

// decodeIncidentWorkItemStatusMetadata decodes one work_item.status_metadata
// fact row through the typed seam. ok is false when the fact is missing its
// required status_id anchor.
func decodeIncidentWorkItemStatusMetadata(row incidentContextFactRow) (incidentWorkItemStatusMetadata, bool) {
	metadata, err := workitemdecode.DecodeStatusMetadata(workitemdecode.DecodeInput{FactID: row.FactID, SchemaVersion: row.SchemaVersion, Payload: row.Payload})
	if err != nil {
		workitemdecode.LogEvidenceDecodeDrop(err)
		return incidentWorkItemStatusMetadata{}, false
	}
	return incidentWorkItemStatusMetadata{
		FactID:            row.FactID,
		Provider:          metadata.Provider,
		StatusID:          metadata.StatusID,
		ProjectID:         decode.DerefString(metadata.ProjectID),
		StatusCategory:    decode.DerefString(metadata.StatusCategory),
		StatusCategoryKey: decode.DerefString(metadata.StatusCategoryKey),
	}, true
}
