// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// Filter restricts active-generation CloudTrail activity summary reads.
type Filter struct {
	Scoped          bool
	AllowedScopeIDs []string
	FindingUID      string
	AccountID       string
	Region          string
	AnchorKind      string
	AnchorValue     string
}

// RawSummaryRow is one active-generation aws_cloudtrail_activity_summary row
// read from PostgreSQL before typed factschema decoding.
type RawSummaryRow struct {
	ScopeID      string
	GenerationID string
	FactID       string
	ObservedAt   time.Time
	Payload      map[string]any
}

// ActiveSummaryPage carries active-generation summary rows and truncation flags.
type ActiveSummaryPage struct {
	Rows            []RawSummaryRow
	ScopesTruncated bool
	RowsTruncated   bool
}

// Store reads active-generation CloudTrail activity summaries over a
// PostgreSQL db.Queryer.
type Store struct {
	reader db.Queryer
}

// NewStore builds a bounded active-generation CloudTrail activity reader over
// reader. Returns nil when reader is nil.
func NewStore(reader db.Queryer) *Store {
	if reader == nil {
		return nil
	}
	return &Store{reader: reader}
}

// ListActiveSummaries returns active-generation aws_cloudtrail_activity_summary
// rows matching filter across authorized AWS scopes.
func (s *Store) ListActiveSummaries(ctx context.Context, filter Filter) (ActiveSummaryPage, error) {
	if s == nil || s.reader == nil {
		return ActiveSummaryPage{}, fmt.Errorf("cloudtrail activity reader is required")
	}
	if filter.Scoped && len(filter.AllowedScopeIDs) == 0 {
		return ActiveSummaryPage{}, nil
	}

	accountID := strings.TrimSpace(filter.AccountID)
	region := strings.TrimSpace(filter.Region)
	findingUID := strings.TrimSpace(filter.FindingUID)
	anchorKind := strings.TrimSpace(filter.AnchorKind)
	anchorValue := strings.TrimSpace(filter.AnchorValue)

	var (
		rows db.Rows
		err  error
	)
	switch {
	case filter.Scoped:
		rows, err = s.reader.QueryContext(
			ctx,
			ActiveSummariesScopedSQL,
			array.StringArray(filter.AllowedScopeIDs),
			accountID,
			region,
			findingUID,
			anchorKind,
			anchorValue,
			MaxScopes+1,
			MaxScopes,
			MaxRowsPerScope+1,
		)
	case accountID != "":
		rows, err = s.reader.QueryContext(
			ctx,
			ActiveSummariesByAccountSQL,
			accountID,
			region,
			findingUID,
			anchorKind,
			anchorValue,
			MaxScopes+1,
			MaxScopes,
			MaxRowsPerScope+1,
		)
	default:
		rows, err = s.reader.QueryContext(
			ctx,
			ActiveSummariesAllSQL,
			region,
			findingUID,
			anchorKind,
			anchorValue,
			MaxScopes+1,
			MaxScopes,
			MaxRowsPerScope+1,
		)
	}
	if err != nil {
		return ActiveSummaryPage{}, fmt.Errorf("read active cloudtrail activity summaries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var page ActiveSummaryPage
	perScope := map[string]int{}
	for rows.Next() {
		var (
			scopeID      string
			generationID string
			factID       string
			observedAt   time.Time
			rawPayload   []byte
			truncated    bool
		)
		if err := rows.Scan(&scopeID, &generationID, &factID, &observedAt, &rawPayload, &truncated); err != nil {
			return ActiveSummaryPage{}, fmt.Errorf("scan cloudtrail activity summary row: %w", err)
		}
		if truncated {
			page.ScopesTruncated = true
			continue
		}
		perScope[scopeID]++
		if perScope[scopeID] > MaxRowsPerScope {
			page.RowsTruncated = true
			continue
		}
		var payload map[string]any
		if len(rawPayload) > 0 {
			var err error
			payload, err = payloadstore.UnmarshalFactPayload(rawPayload)
			if err != nil {
				return ActiveSummaryPage{}, fmt.Errorf("unmarshal cloudtrail activity summary payload %s: %w", factID, err)
			}
		}
		page.Rows = append(page.Rows, RawSummaryRow{
			ScopeID:      scopeID,
			GenerationID: generationID,
			FactID:       factID,
			ObservedAt:   observedAt.UTC(),
			Payload:      payload,
		})
	}
	if err := rows.Err(); err != nil {
		return ActiveSummaryPage{}, fmt.Errorf("iterate cloudtrail activity summaries: %w", err)
	}
	return page, nil
}

// HasLookupPermissionDenied reports whether any authorized active AWS scope
// recorded an aws_warning with warning_kind=permission_denied and
// operation=LookupEvents.
func (s *Store) HasLookupPermissionDenied(ctx context.Context, filter Filter) (bool, error) {
	if s == nil || s.reader == nil {
		return false, fmt.Errorf("cloudtrail activity reader is required")
	}
	if filter.Scoped && len(filter.AllowedScopeIDs) == 0 {
		return false, nil
	}

	accountID := strings.TrimSpace(filter.AccountID)
	region := strings.TrimSpace(filter.Region)

	var (
		rows db.Rows
		err  error
	)
	switch {
	case filter.Scoped:
		rows, err = s.reader.QueryContext(
			ctx,
			LookupPermissionDeniedScopedSQL,
			array.StringArray(filter.AllowedScopeIDs),
			accountID,
			region,
			MaxScopes,
		)
	case accountID != "":
		rows, err = s.reader.QueryContext(
			ctx,
			LookupPermissionDeniedByAccountSQL,
			accountID,
			region,
			MaxScopes,
		)
	default:
		rows, err = s.reader.QueryContext(
			ctx,
			LookupPermissionDeniedAllSQL,
			region,
			MaxScopes,
		)
	}
	if err != nil {
		return false, fmt.Errorf("probe cloudtrail lookup permission_denied warnings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if rows.Next() {
		var marker int
		if err := rows.Scan(&marker); err != nil {
			return false, fmt.Errorf("scan cloudtrail lookup permission_denied probe: %w", err)
		}
		return true, nil
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate cloudtrail lookup permission_denied probe: %w", err)
	}
	return false, nil
}
