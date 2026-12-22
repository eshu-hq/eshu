// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

type workItemEvidenceQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// PostgresEvidenceStore reads active work-item source facts from Postgres.
//
// Package query keeps this type available as PostgresWorkItemEvidenceStore
// through a type alias in work_item_alias.go (#6642).
type PostgresEvidenceStore struct {
	DB     workItemEvidenceQueryer
	reader db.Queryer
}

// NewPostgresEvidenceStore creates a Postgres-backed work-item evidence
// store. Package query keeps this constructor available as
// NewPostgresWorkItemEvidenceStore through a forwarder in work_item_alias.go
// (#6642).
func NewPostgresEvidenceStore(db workItemEvidenceQueryer) PostgresEvidenceStore {
	return PostgresEvidenceStore{DB: db}
}

// NewPostgresEvidenceStoreWithReadStore reads work-item facts through a guarded
// query-only port.
func NewPostgresEvidenceStoreWithReadStore(reader db.Queryer) PostgresEvidenceStore {
	return PostgresEvidenceStore{reader: reader}
}

type legacyWorkItemQueryer struct{ database workItemEvidenceQueryer }

func (q legacyWorkItemQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.database.QueryContext(ctx, query, args...)
}

// ListWorkItemEvidence returns one bounded page of active work-item source
// evidence. filter.Limit is the store's "+1" lookahead fetch bound (the
// caller's requested page size plus one); the returned EvidencePage's
// Truncated and NextCursorFactID are derived from how many facts were
// actually fetched, not from how many decoded, so a malformed fact inside the
// visible window can never corrupt pagination (#4733).
func (s PostgresEvidenceStore) ListWorkItemEvidence(
	ctx context.Context,
	filter EvidenceFilter,
) (EvidencePage, error) {
	filter = normalizeWorkItemEvidenceFilter(filter)
	if s.DB == nil && s.reader == nil {
		return EvidencePage{}, fmt.Errorf("work-item evidence database is required")
	}
	if !filter.hasScope() {
		return EvidencePage{}, fmt.Errorf("scope_id, project_key, work_item_key, provider_work_item_id, url_fingerprint, or observed_after is required")
	}
	if filter.Limit <= 0 || filter.Limit > evidenceMaxLimit+1 {
		return EvidencePage{}, fmt.Errorf("limit must be between 1 and %d for internal pagination", evidenceMaxLimit+1)
	}

	facts, err := s.queryWorkItemEvidenceRows(ctx, filter)
	if err != nil {
		return EvidencePage{}, err
	}
	return buildWorkItemEvidencePage(facts, filter.Limit), nil
}

func (s PostgresEvidenceStore) queryWorkItemEvidenceRows(
	ctx context.Context,
	filter EvidenceFilter,
) ([]workItemEvidenceFactRow, error) {
	queryer := s.reader
	if queryer == nil {
		queryer = legacyWorkItemQueryer{database: s.DB}
	}
	rows, err := queryer.QueryContext(
		ctx,
		listWorkItemEvidenceQuery,
		array.Of(EvidenceFactKinds),
		filter.ScopeID,
		filter.WorkItemKey,
		filter.ProviderWorkItemID,
		filter.ProjectKey,
		filter.URLFingerprint,
		nullableWorkItemEvidenceTime(filter.ObservedAfter),
		filter.AfterFactID,
		array.Of(filter.AllowedRepositoryIDs),
		filter.Limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list work-item evidence: %w", err)
	}
	defer func() { _ = rows.Close() }()

	facts := make([]workItemEvidenceFactRow, 0, filter.Limit)
	for rows.Next() {
		var factID string
		var factKind string
		var scopeID string
		var generationID string
		var sourceConfidence string
		var observedAt sql.NullTime
		var schemaVersion string
		var payloadBytes []byte
		if err := rows.Scan(
			&factID,
			&factKind,
			&scopeID,
			&generationID,
			&sourceConfidence,
			&observedAt,
			&schemaVersion,
			&payloadBytes,
		); err != nil {
			return nil, fmt.Errorf("scan work-item evidence: %w", err)
		}
		payload, err := payloadstore.UnmarshalFactPayload(payloadBytes)
		if err != nil {
			return nil, fmt.Errorf("decode work-item evidence payload: %w", err)
		}
		facts = append(facts, workItemEvidenceFactRow{
			FactID:           factID,
			FactKind:         factKind,
			ScopeID:          scopeID,
			GenerationID:     generationID,
			SourceConfidence: sourceConfidence,
			ObservedAt:       advisory.FormatNullTime(observedAt),
			SchemaVersion:    schemaVersion,
			Payload:          payload,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list work-item evidence: %w", err)
	}
	return facts, nil
}

func nullableWorkItemEvidenceTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value.UTC()
}
