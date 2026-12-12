// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"fmt"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// MaxScopes caps the number of active AWS scopes inspected per request.
	MaxScopes = 2000
	// MaxWarningsPerScope caps the number of active finding-service aws_warning
	// facts fetched per scope.
	MaxWarningsPerScope = 64
)

// GapKind classifies a security findings collection coverage gap.
type GapKind string

const (
	// GapNone indicates the warning does not represent a security findings gap.
	GapNone GapKind = ""
	// GapUnread indicates the source service was not read in the active generation.
	GapUnread GapKind = "unread"
	// GapCapped indicates the source service was truncated at a configured cap.
	GapCapped GapKind = "capped"
	// GapNotSubscribed indicates the source service is not subscribed in the scope.
	GapNotSubscribed GapKind = "not_subscribed"
)

// ActiveWarningsScopedSQL reads active-generation finding-service aws_warning
// facts for a scoped caller's granted scope_ids ($1), with optional account_id
// ($2) and region ($3) filters, bounded by candidate scope cap ($4 = MaxScopes+1,
// $5 = MaxScopes) and per-scope warning cap ($6 = MaxWarningsPerScope).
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
      AND ($2 = '' OR split_part(s.scope_id, ':', 2) = $2)
      AND ($3 = '' OR split_part(s.scope_id, ':', 3) = $3)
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
    COALESCE(w.error_class, '') AS error_class,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->>'error_class' AS error_class,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation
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
// ($2), bounded by $3 = MaxScopes+1, $4 = MaxScopes, $5 = MaxWarningsPerScope.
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
      AND ($2 = '' OR split_part(s.scope_id, ':', 3) = $2)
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
    COALESCE(w.error_class, '') AS error_class,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->>'error_class' AS error_class,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation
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
// $4 = MaxWarningsPerScope. Anchored on ingestion_scopes_source_idx and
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
      AND ($1 = '' OR split_part(s.scope_id, ':', 3) = $1)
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
    COALESCE(w.error_class, '') AS error_class,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->>'error_class' AS error_class,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation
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

// CanonicalFindingService normalizes an AWS service token to a canonical
// CloudSecurityFinding source service (guardduty, securityhub, inspector2).
// Trusted Advisor and non-finding services return ("", false).
func CanonicalFindingService(serviceKind string) (string, bool) {
	service, ok := secfinding.WarningCoverageService(serviceKind)
	if !ok || service == "trustedadvisor" {
		return "", false
	}
	return service, true
}

// ClassifyWarningGap classifies an aws_warning fact for a canonical finding service
// into GapNotSubscribed, GapCapped, GapUnread, or GapNone.
func ClassifyWarningGap(service, warningKind, errorClass, effect, errorCode, operation string) GapKind {
	canonicalService, ok := CanonicalFindingService(service)
	if !ok {
		return GapNone
	}
	eff := strings.ToLower(strings.TrimSpace(effect))
	wk := strings.ToLower(strings.TrimSpace(warningKind))
	ec := strings.ToLower(strings.TrimSpace(errorCode))
	op := strings.TrimSpace(operation)
	_ = errorClass

	// Inspector2 posture-truncated applies to compute vulnerability posture,
	// never CloudSecurityFinding reads (#12540).
	if canonicalService == "inspector2" && eff == cloud.AWSWarningEffectPostureTruncated {
		return GapNone
	}

	// 1. Not subscribed (takes precedence over generic service_skipped).
	if eff == "not-subscribed" || eff == "not_subscribed" ||
		strings.HasSuffix(eff, "-not-subscribed") || strings.HasSuffix(eff, "_not_subscribed") {
		return GapNotSubscribed
	}

	// 2. Cut at a configured finding or finding-pagination cap.
	if eff == "findings-cap-truncated" || strings.HasSuffix(eff, "-findings-cap-truncated") {
		return GapCapped
	}
	if (eff == "pagination-cap-truncated" || eff == "pagination-token-cycle") && isFindingPaginationOp(op) {
		return GapCapped
	}

	// 3. Unread / claim budget exhausted / finding read unavailable.
	if eff == "loader-failed" ||
		ec == "claimbudgetexhausted" ||
		strings.Contains(eff, "budget-exhausted") ||
		strings.HasSuffix(eff, "-findings-unavailable") ||
		strings.HasSuffix(eff, "-account-status-unavailable") ||
		wk == awsv1.WarningKindServiceSkipped ||
		(wk == awsv1.WarningKindLoaderFailed && eff == "") {
		return GapUnread
	}

	return GapNone
}

func isFindingPaginationOp(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "listfindings", "getfindings", "listdetectors":
		return true
	default:
		return false
	}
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
			MaxWarningsPerScope,
		)
	case accountID != "":
		rows, err = s.reader.QueryContext(
			ctx,
			ActiveWarningsByAccountSQL,
			accountID,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxWarningsPerScope,
		)
	default:
		rows, err = s.reader.QueryContext(
			ctx,
			ActiveWarningsAllSQL,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxWarningsPerScope,
		)
	}
	if err != nil {
		return GapSummary{}, fmt.Errorf("read security findings coverage warnings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	unreadScopes := map[string]map[string]struct{}{}
	cappedScopes := map[string]map[string]struct{}{}
	notSubScopes := map[string]map[string]struct{}{}
	var scopesTruncated bool

	for rows.Next() {
		var (
			scopeID     string
			warnAccount string
			warnRegion  string
			serviceKind string
			warningKind string
			errorClass  string
			effect      string
			errorCode   string
			operation   string
			truncated   bool
		)
		if err := rows.Scan(
			&scopeID,
			&warnAccount,
			&warnRegion,
			&serviceKind,
			&warningKind,
			&errorClass,
			&effect,
			&errorCode,
			&operation,
			&truncated,
		); err != nil {
			return GapSummary{}, fmt.Errorf("scan security findings coverage warning: %w", err)
		}
		if truncated {
			scopesTruncated = true
			continue
		}
		service, ok := CanonicalFindingService(serviceKind)
		if !ok {
			continue
		}
		if wantService != "" && service != wantService {
			continue
		}
		scopeAcct, scopeRegion, rawSlice, _ := cloudjoin.ParseAWSScopeID(scopeID)
		if !secfinding.WarningCoversSlice(service, rawSlice) {
			continue
		}
		if !secfinding.WarningAccountMatches(warnAccount, scopeAcct) {
			continue
		}
		if accountID != "" && strings.TrimSpace(warnAccount) != "" && strings.TrimSpace(warnAccount) != accountID {
			continue
		}
		if region != "" {
			effRegion := strings.TrimSpace(warnRegion)
			if effRegion == "" {
				effRegion = scopeRegion
			}
			if effRegion != "" && effRegion != region {
				continue
			}
		}

		switch ClassifyWarningGap(service, warningKind, errorClass, effect, errorCode, operation) {
		case GapUnread:
			recordGapScope(unreadScopes, service, scopeID)
		case GapCapped:
			recordGapScope(cappedScopes, service, scopeID)
		case GapNotSubscribed:
			recordGapScope(notSubScopes, service, scopeID)
		}
	}
	if err := rows.Err(); err != nil {
		return GapSummary{}, fmt.Errorf("iterate security findings coverage warnings: %w", err)
	}

	return GapSummary{
		UnreadByService:        countGapScopes(unreadScopes),
		CappedByService:        countGapScopes(cappedScopes),
		NotSubscribedByService: countGapScopes(notSubScopes),
		ScopesTruncated:        scopesTruncated,
	}, nil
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
