// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// MaxScopes caps the number of active AWS scopes inspected per request.
	MaxScopes = 2000
	// MaxWarningsPerScope caps the number of active finding-service aws_warning
	// facts processed per scope (SQL fetches MaxWarningsPerScope+1 to detect
	// per-scope truncation).
	MaxWarningsPerScope = 64
)

// ActiveWarningsScopedSQL reads active-generation finding-service aws_warning
// facts for a scoped caller's granted scope_ids ($1), with optional account_id
// ($2) and region ($3) filters, bounded by candidate scope cap ($4 = MaxScopes+1,
// $5 = MaxScopes) and per-scope warning probe cap ($6 = MaxWarningsPerScope+1).
// Anchored on ingestion_scopes_pkey and fact_records_scope_generation_idx.
const ActiveWarningsScopedSQL = `
WITH candidate_scopes AS MATERIALIZED (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.scope_id = ANY($1::text[])
      AND s.source_system = 'aws'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND LOWER(split_part(s.scope_id, ':', 4)) NOT IN ('config', 'health', 'trustedadvisor', 'trusted_advisor', 'organizations', 'org')
      AND ($2 = '' OR split_part(s.scope_id, ':', 2) = $2)
      AND ($3 = '' OR split_part(s.scope_id, ':', 3) IN ($3, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $4
),
bounded_scopes AS (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $5
)
SELECT
    bs.scope_id,
    COALESCE(w.account_id, '') AS account_id,
    COALESCE(w.region, '') AS region,
    COALESCE(w.service_kind, '') AS service_kind,
    COALESCE(w.warning_kind, '') AS warning_kind,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    COALESCE(w.stream, '') AS stream,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation,
        fr.payload->'attributes'->>'stream' AS stream
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $6
) AS w ON TRUE
UNION ALL
SELECT '', '', '', '', '', '', '', '', '', TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $5
`

// ActiveWarningsByAccountSQL reads active-generation finding-service aws_warning
// facts for an unscoped caller filtering by account_id ($1) and optional region
// ($2), bounded by $3 = MaxScopes+1, $4 = MaxScopes, $5 = MaxWarningsPerScope+1.
// Anchored on ingestion_scopes_aws_account_region_idx and
// fact_records_scope_generation_idx.
const ActiveWarningsByAccountSQL = `
WITH candidate_scopes AS MATERIALIZED (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.source_system = 'aws'
      AND split_part(s.scope_id, ':', 2) = $1
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND LOWER(split_part(s.scope_id, ':', 4)) NOT IN ('config', 'health', 'trustedadvisor', 'trusted_advisor', 'organizations', 'org')
      AND ($2 = '' OR split_part(s.scope_id, ':', 3) IN ($2, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $3
),
bounded_scopes AS (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $4
)
SELECT
    bs.scope_id,
    COALESCE(w.account_id, '') AS account_id,
    COALESCE(w.region, '') AS region,
    COALESCE(w.service_kind, '') AS service_kind,
    COALESCE(w.warning_kind, '') AS warning_kind,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    COALESCE(w.stream, '') AS stream,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation,
        fr.payload->'attributes'->>'stream' AS stream
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $5
) AS w ON TRUE
UNION ALL
SELECT '', '', '', '', '', '', '', '', '', TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $4
`

// ActiveWarningsAllSQL reads active-generation finding-service aws_warning facts
// across active AWS scopes for an unscoped caller without an account_id filter,
// with optional region ($1), bounded by $2 = MaxScopes+1, $3 = MaxScopes,
// $4 = MaxWarningsPerScope+1. Anchored on ingestion_scopes_source_idx and
// fact_records_scope_generation_idx.
const ActiveWarningsAllSQL = `
WITH candidate_scopes AS MATERIALIZED (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.source_system = 'aws'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND LOWER(split_part(s.scope_id, ':', 4)) NOT IN ('config', 'health', 'trustedadvisor', 'trusted_advisor', 'organizations', 'org')
      AND ($1 = '' OR split_part(s.scope_id, ':', 3) IN ($1, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $2
),
bounded_scopes AS (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $3
)
SELECT
    bs.scope_id,
    COALESCE(w.account_id, '') AS account_id,
    COALESCE(w.region, '') AS region,
    COALESCE(w.service_kind, '') AS service_kind,
    COALESCE(w.warning_kind, '') AS warning_kind,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    COALESCE(w.stream, '') AS stream,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation,
        fr.payload->'attributes'->>'stream' AS stream
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $4
) AS w ON TRUE
UNION ALL
SELECT '', '', '', '', '', '', '', '', '', TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $3
`

// Filter restricts active-generation security findings coverage warning reads.
type Filter struct {
	Scoped          bool
	AllowedScopeIDs []string
	AccountID       string
	Region          string
	SourceService   string
}

// GapSummary aggregates distinct affected scope counts per canonical finding service.
type GapSummary struct {
	UnreadByService        map[string]int
	CappedByService        map[string]int
	NotSubscribedByService map[string]int
	ScopesTruncated        bool
	WarningsTruncated      bool
}

// Store reads active security findings coverage warnings over a PostgreSQL db.Queryer.
type Store struct {
	reader db.Queryer
}

// NewStore builds a bounded security findings coverage warning reader over reader.
// Returns nil when reader is nil.
func NewStore(reader db.Queryer) *Store {
	if reader == nil {
		return nil
	}
	return &Store{reader: reader}
}

// SummarizeGaps returns distinct affected scope counts by gap category and service.
func (s *Store) SummarizeGaps(ctx context.Context, filter Filter) (GapSummary, error) {
	if s == nil || s.reader == nil {
		return GapSummary{}, fmt.Errorf("security findings coverage reader is required")
	}
	if filter.Scoped && len(filter.AllowedScopeIDs) == 0 {
		return GapSummary{}, nil
	}

	wantService := ""
	if rawSvc := strings.TrimSpace(filter.SourceService); rawSvc != "" {
		canonical, ok := CanonicalFindingService(rawSvc)
		if !ok {
			return GapSummary{}, nil
		}
		wantService = canonical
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
			ActiveWarningsScopedSQL,
			array.StringArray(filter.AllowedScopeIDs),
			accountID,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxWarningsPerScope+1,
		)
	case accountID != "":
		rows, err = s.reader.QueryContext(
			ctx,
			ActiveWarningsByAccountSQL,
			accountID,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxWarningsPerScope+1,
		)
	default:
		rows, err = s.reader.QueryContext(
			ctx,
			ActiveWarningsAllSQL,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxWarningsPerScope+1,
		)
	}
	if err != nil {
		return GapSummary{}, fmt.Errorf("read security findings coverage warnings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	unreadScopes := map[string]map[string]struct{}{}
	cappedScopes := map[string]map[string]struct{}{}
	notSubScopes := map[string]map[string]struct{}{}
	rowsPerScope := map[string]int{}
	var (
		scopesTruncated   bool
		warningsTruncated bool
	)

	for rows.Next() {
		var (
			scopeID     string
			warnAccount string
			warnRegion  string
			serviceKind string
			warningKind string
			effect      string
			errorCode   string
			operation   string
			stream      string
			truncated   bool
		)
		if err := rows.Scan(
			&scopeID,
			&warnAccount,
			&warnRegion,
			&serviceKind,
			&warningKind,
			&effect,
			&errorCode,
			&operation,
			&stream,
			&truncated,
		); err != nil {
			return GapSummary{}, fmt.Errorf("scan security findings coverage warning: %w", err)
		}
		if truncated {
			scopesTruncated = true
			continue
		}
		rowsPerScope[scopeID]++
		if rowsPerScope[scopeID] > MaxWarningsPerScope {
			warningsTruncated = true
			continue
		}
		service, ok := matchCoverageWarningFilter(serviceKind, wantService, scopeID, warnAccount, warnRegion, accountID, region)
		if !ok {
			continue
		}

		recordClassifiedGap(
			ClassifyWarningGap(service, warningKind, effect, errorCode, operation, stream),
			service,
			scopeID,
			unreadScopes,
			cappedScopes,
			notSubScopes,
		)
	}
	if err := rows.Err(); err != nil {
		return GapSummary{}, fmt.Errorf("iterate security findings coverage warnings: %w", err)
	}

	return GapSummary{
		UnreadByService:        countGapScopes(unreadScopes),
		CappedByService:        countGapScopes(cappedScopes),
		NotSubscribedByService: countGapScopes(notSubScopes),
		ScopesTruncated:        scopesTruncated,
		WarningsTruncated:      warningsTruncated,
	}, nil
}

func matchCoverageWarningFilter(
	serviceKind, wantService, scopeID, warnAccount, warnRegion, accountID, region string,
) (string, bool) {
	service, ok := CanonicalFindingService(serviceKind)
	if !ok {
		return "", false
	}
	if wantService != "" && service != wantService {
		return "", false
	}
	scopeAcct, scopeRegion, rawSlice, _ := cloudjoin.ParseAWSScopeID(scopeID)
	if !secfinding.WarningCoversSlice(service, rawSlice) {
		return "", false
	}
	if !secfinding.WarningAccountMatches(warnAccount, scopeAcct) {
		return "", false
	}
	if accountID != "" && strings.TrimSpace(warnAccount) != "" && strings.TrimSpace(warnAccount) != accountID {
		return "", false
	}
	if region != "" {
		effRegion := strings.TrimSpace(warnRegion)
		if effRegion == "" {
			effRegion = scopeRegion
		}
		if effRegion != "" && effRegion != region {
			return "", false
		}
	}
	return service, true
}

func recordClassifiedGap(
	kind GapKind,
	service, scopeID string,
	unreadScopes, cappedScopes, notSubScopes map[string]map[string]struct{},
) {
	switch kind {
	case GapNone:
		return
	case GapUnread:
		recordGapScope(unreadScopes, service, scopeID)
	case GapCapped:
		recordGapScope(cappedScopes, service, scopeID)
	case GapNotSubscribed:
		recordGapScope(notSubScopes, service, scopeID)
	}
}

func recordGapScope(dst map[string]map[string]struct{}, service, scopeID string) {
	if dst[service] == nil {
		dst[service] = map[string]struct{}{}
	}
	dst[service][scopeID] = struct{}{}
}

func countGapScopes(src map[string]map[string]struct{}) map[string]int {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]int, len(src))
	for svc, scopes := range src {
		if len(scopes) > 0 {
			out[svc] = len(scopes)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
