// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TrustedAdvisorCheckGroup is one grouped breakdown row returned by
// TrustedAdvisorStore.CountChecks.
type TrustedAdvisorCheckGroup struct {
	Key                 string `json:"key"`
	CheckCount          int64  `json:"check_count"`
	TotalErrorResources int64  `json:"total_error_resources"`
	TotalWarnResources  int64  `json:"total_warning_resources"`
	TotalOKResources    int64  `json:"total_ok_resources"`
	TotalSuppressed     int64  `json:"total_suppressed_resources"`
}

// TrustedAdvisorCheckSummary summarizes Trusted Advisor check counts and
// optional grouped breakdowns.
type TrustedAdvisorCheckSummary struct {
	TotalChecks         int64                      `json:"total_checks"`
	ErrorChecks         int64                      `json:"error_checks"`
	WarningChecks       int64                      `json:"warning_checks"`
	OKChecks            int64                      `json:"ok_checks"`
	TotalErrorResources int64                      `json:"total_error_resources"`
	TotalWarnResources  int64                      `json:"total_warning_resources"`
	TotalOKResources    int64                      `json:"total_ok_resources"`
	TotalSuppressed     int64                      `json:"total_suppressed_resources"`
	Groups              []TrustedAdvisorCheckGroup `json:"groups,omitempty"`
	Truncated           bool                       `json:"truncated,omitempty"`
}

// CountChecks returns Trusted Advisor check counts and optional bounded
// grouped rollups by status|source|account_id|aws_service|category in
// deterministic order.
func (s *TrustedAdvisorStore) CountChecks(
	ctx context.Context,
	filter TrustedAdvisorCheckFilter,
	groupBy string,
	limit int,
) (TrustedAdvisorCheckSummary, error) {
	if s == nil || s.DB == nil {
		return TrustedAdvisorCheckSummary{}, fmt.Errorf("trusted advisor store database is required")
	}
	dim := strings.ToLower(strings.TrimSpace(groupBy))
	if dim == "" {
		return s.countChecksTotals(ctx, filter)
	}
	clamped := clampLimit(limit)
	query, args, err := buildTACheckRollupSQL(filter, dim, clamped+1)
	if err != nil {
		return TrustedAdvisorCheckSummary{}, err
	}
	summary, err := s.countChecksTotals(ctx, filter)
	if err != nil {
		return TrustedAdvisorCheckSummary{}, err
	}
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_trusted_advisor_checks.rollup"), query, args...)
	if err != nil {
		return TrustedAdvisorCheckSummary{}, fmt.Errorf("rollup cloud_trusted_advisor_checks_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var g TrustedAdvisorCheckGroup
		if err := rows.Scan(
			&g.Key, &g.CheckCount, &g.TotalErrorResources, &g.TotalWarnResources,
			&g.TotalOKResources, &g.TotalSuppressed,
		); err != nil {
			return TrustedAdvisorCheckSummary{}, fmt.Errorf("scan cloud_trusted_advisor_checks_current rollup row: %w", err)
		}
		summary.Groups = append(summary.Groups, g)
	}
	if err := rows.Err(); err != nil {
		return TrustedAdvisorCheckSummary{}, fmt.Errorf("iterate cloud_trusted_advisor_checks_current rollup rows: %w", err)
	}
	if len(summary.Groups) > clamped {
		summary.Groups = summary.Groups[:clamped]
		summary.Truncated = true
	}
	return summary, nil
}

func (s *TrustedAdvisorStore) countChecksTotals(ctx context.Context, filter TrustedAdvisorCheckFilter) (TrustedAdvisorCheckSummary, error) {
	query, args := buildTACheckCountSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_trusted_advisor_checks.count"), query, args...)
	if err != nil {
		return TrustedAdvisorCheckSummary{}, fmt.Errorf("count cloud_trusted_advisor_checks_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return TrustedAdvisorCheckSummary{}, fmt.Errorf("iterate cloud_trusted_advisor_checks_current count: %w", err)
		}
		return TrustedAdvisorCheckSummary{}, nil
	}
	var out TrustedAdvisorCheckSummary
	if err := rows.Scan(
		&out.TotalChecks, &out.ErrorChecks, &out.WarningChecks, &out.OKChecks,
		&out.TotalErrorResources, &out.TotalWarnResources, &out.TotalOKResources, &out.TotalSuppressed,
	); err != nil {
		return TrustedAdvisorCheckSummary{}, fmt.Errorf("scan cloud_trusted_advisor_checks_current count: %w", err)
	}
	if err := rows.Err(); err != nil {
		return TrustedAdvisorCheckSummary{}, fmt.Errorf("iterate cloud_trusted_advisor_checks_current count: %w", err)
	}
	return out, nil
}

// CountResources returns the exact number of Trusted Advisor flagged resource
// rows matching filter.
func (s *TrustedAdvisorStore) CountResources(ctx context.Context, filter TrustedAdvisorResourceFilter) (int64, error) {
	if s == nil || s.DB == nil {
		return 0, fmt.Errorf("trusted advisor store database is required")
	}
	query, args := buildTAResourceCountSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_trusted_advisor_resources.count"), query, args...)
	if err != nil {
		return 0, fmt.Errorf("count cloud_trusted_advisor_resources_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("iterate cloud_trusted_advisor_resources_current count: %w", err)
		}
		return 0, nil
	}
	var total int64
	if err := rows.Scan(&total); err != nil {
		return 0, fmt.Errorf("scan cloud_trusted_advisor_resources_current count: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate cloud_trusted_advisor_resources_current count: %w", err)
	}
	return total, nil
}

func appendTACheckWhere(b *strings.Builder, f TrustedAdvisorCheckFilter) []any {
	var args []any
	b.WriteString("\nFROM cloud_trusted_advisor_checks_current\nWHERE TRUE")
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		fmt.Fprintf(b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	appendEqCond(b, &args, "account_id", f.AccountID)
	appendEqCond(b, &args, "check_id", f.CheckID)
	appendEqCond(b, &args, "status", f.Status)
	appendEqCond(b, &args, "source", f.Source)
	appendPartialEqCond(b, &args, "aws_service", f.AWSService)
	appendEqCond(b, &args, "category", f.Category)
	return args
}

func buildTACheckCountSQL(f TrustedAdvisorCheckFilter) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT
    COUNT(*)::bigint,
    COALESCE(SUM(CASE WHEN status = 'ERROR' THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(CASE WHEN status = 'WARNING' THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(CASE WHEN status = 'OK' THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(error_count), 0)::bigint,
    COALESCE(SUM(warning_count), 0)::bigint,
    COALESCE(SUM(ok_count), 0)::bigint,
    COALESCE(SUM(suppressed_count), 0)::bigint`)
	args := appendTACheckWhere(&b, f)
	return b.String(), args
}

func buildTACheckRollupSQL(f TrustedAdvisorCheckFilter, dim string, limit int) (string, []any, error) {
	var groupExpr string
	switch dim {
	case "status":
		groupExpr = "COALESCE(NULLIF(status, ''), 'UNKNOWN')"
	case "source":
		groupExpr = "COALESCE(NULLIF(source, ''), 'UNKNOWN')"
	case "account_id":
		groupExpr = "COALESCE(NULLIF(account_id, ''), 'UNKNOWN')"
	case "aws_service":
		groupExpr = "COALESCE(NULLIF(aws_service, ''), 'UNKNOWN')"
	case "category":
		groupExpr = "COALESCE(NULLIF(category, ''), 'UNKNOWN')"
	default:
		return "", nil, fmt.Errorf("unsupported trusted advisor group_by %q", dim)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `SELECT
    %s AS group_key,
    COUNT(*)::bigint AS check_count,
    COALESCE(SUM(error_count), 0)::bigint AS error_count,
    COALESCE(SUM(warning_count), 0)::bigint AS warning_count,
    COALESCE(SUM(ok_count), 0)::bigint,
    COALESCE(SUM(suppressed_count), 0)::bigint`, groupExpr)
	args := appendTACheckWhere(&b, f)
	b.WriteString(" GROUP BY 1 ORDER BY check_count DESC, error_count DESC, warning_count DESC, group_key ASC")
	args = append(args, limit)
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if f.Offset > 0 {
		args = append(args, f.Offset)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args, nil
}

func buildTAResourceCountSQL(f TrustedAdvisorResourceFilter) (string, []any) {
	var b strings.Builder
	b.WriteString("SELECT COUNT(*)::bigint\nFROM cloud_trusted_advisor_resources_current\nWHERE TRUE")
	var args []any
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	appendEqCond(&b, &args, "account_id", f.AccountID)
	appendEqCond(&b, &args, "check_id", f.CheckID)
	appendEqCond(&b, &args, "status", f.Status)
	appendPartialEqCond(&b, &args, "target_resource_id", f.TargetResourceID)
	appendPartialEqCond(&b, &args, "resource_arn", f.ResourceARN)
	if !f.IncludeExcluded {
		b.WriteString(" AND is_excluded = FALSE")
	}
	return b.String(), args
}
