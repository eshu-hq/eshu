// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	statuscloud "github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
)

// AWSWarningFactKind names the raw cloud warning fact_kind stored in fact_records
// and aggregated by ReadAWSCloudScanStatuses and ListGenerationLifecycleQuery.
const AWSWarningFactKind = "aws_warning"

// AWSWarningPerRowLimit bounds per-row aws_warning LATERAL json_agg payload size
// across ListGenerationLifecycleQuery and AWSCloudScanStatusQuery. SQL fetches
// AWSWarningPerRowLimit+1 (257) newest rows so parseAWSWarningsJSON detects
// truncation accurately without reading unbounded warning histories.
const AWSWarningPerRowLimit = 256

// AWSCloudScanStatusQuery reads the per-scope AWS scan status rows the
// status snapshot aggregates.
const AWSCloudScanStatusQuery = `
WITH paged_statuses AS (
    SELECT
        aws_scan_status.collector_instance_id,
        aws_scan_status.account_id,
        aws_scan_status.region,
        aws_scan_status.service_kind,
        aws_scan_status.scope_id,
        aws_scan_status.generation_id,
        aws_scan_status.status,
        aws_scan_status.commit_status,
        aws_scan_status.failure_class,
        aws_scan_status.failure_message,
        aws_scan_status.api_call_count,
        aws_scan_status.throttle_count,
        aws_scan_status.warning_count,
        aws_scan_status.resource_count,
        aws_scan_status.relationship_count,
        aws_scan_status.tag_observation_count,
        aws_scan_status.budget_exhausted,
        aws_scan_status.credential_failed,
        aws_scan_status.last_started_at,
        aws_scan_status.last_observed_at,
        aws_scan_status.last_completed_at,
        aws_scan_status.last_successful_at,
        aws_scan_status.updated_at
    FROM aws_scan_status
    ORDER BY aws_scan_status.collector_instance_id ASC, aws_scan_status.account_id ASC, aws_scan_status.region ASC, aws_scan_status.service_kind ASC
    LIMIT $1
)
SELECT
    aws_scan_status.collector_instance_id,
    aws_scan_status.account_id,
    aws_scan_status.region,
    aws_scan_status.service_kind,
    aws_scan_status.scope_id,
    aws_scan_status.generation_id,
    aws_scan_status.status,
    aws_scan_status.commit_status,
    aws_scan_status.failure_class,
    aws_scan_status.failure_message,
    aws_scan_status.api_call_count,
    aws_scan_status.throttle_count,
    aws_scan_status.warning_count,
    aws_scan_status.resource_count,
    aws_scan_status.relationship_count,
    aws_scan_status.tag_observation_count,
    aws_scan_status.budget_exhausted,
    aws_scan_status.credential_failed,
    aws_scan_status.last_started_at,
    aws_scan_status.last_observed_at,
    aws_scan_status.last_completed_at,
    aws_scan_status.last_successful_at,
    aws_scan_status.updated_at,
    COALESCE(warnings.aws_warnings_json, '[]') AS aws_warnings_json
FROM paged_statuses AS aws_scan_status
LEFT JOIN LATERAL (
    SELECT
        COALESCE(
            json_agg(
                json_build_object(
                    'warning_kind', w.warning_kind,
                    'error_class', w.error_class,
                    'service_kind', w.service_kind,
                    'effect', w.effect
                )
            ),
            '[]'::json
        )::text AS aws_warnings_json
    FROM (
        SELECT
            COALESCE(fr.payload->>'warning_kind', '') AS warning_kind,
            COALESCE(fr.payload->>'error_class', '') AS error_class,
            COALESCE(fr.payload->>'service_kind', '') AS service_kind,
            COALESCE(fr.payload->'attributes'->>'effect', '') AS effect
        FROM fact_records AS fr
        WHERE aws_scan_status.scope_id <> ''
          AND aws_scan_status.generation_id <> ''
          AND fr.scope_id = aws_scan_status.scope_id
          AND fr.generation_id = aws_scan_status.generation_id
          AND fr.fact_kind = 'aws_warning'
          AND fr.is_tombstone = FALSE
          AND (
              NULLIF(BTRIM(aws_scan_status.service_kind), '') IS NULL
              OR LOWER(BTRIM(aws_scan_status.service_kind)) IN ('all', 'aws')
              OR fr.payload->>'service_kind' = aws_scan_status.service_kind
          )
        ORDER BY fr.observed_at DESC, fr.fact_id ASC
        LIMIT 257
    ) AS w
) AS warnings ON TRUE
ORDER BY aws_scan_status.collector_instance_id ASC, aws_scan_status.account_id ASC, aws_scan_status.region ASC, aws_scan_status.service_kind ASC
`

const awsCloudScanStatusSummaryQuery = `
SELECT
    aws_scan_status.collector_instance_id,
    aws_scan_status.account_id,
    aws_scan_status.region,
    aws_scan_status.service_kind,
    aws_scan_status.scope_id,
    aws_scan_status.generation_id,
    aws_scan_status.status,
    aws_scan_status.commit_status,
    aws_scan_status.failure_class,
    aws_scan_status.failure_message,
    aws_scan_status.api_call_count,
    aws_scan_status.throttle_count,
    aws_scan_status.warning_count,
    aws_scan_status.resource_count,
    aws_scan_status.relationship_count,
    aws_scan_status.tag_observation_count,
    aws_scan_status.budget_exhausted,
    aws_scan_status.credential_failed,
    aws_scan_status.last_started_at,
    aws_scan_status.last_observed_at,
    aws_scan_status.last_completed_at,
    aws_scan_status.last_successful_at,
    aws_scan_status.updated_at,
    '[]'::text AS aws_warnings_json
FROM aws_scan_status
ORDER BY aws_scan_status.collector_instance_id ASC, aws_scan_status.account_id ASC, aws_scan_status.region ASC, aws_scan_status.service_kind ASC
LIMIT $1
`

const awsCloudScanStatusLimit = 1000

// ReadAWSCloudScanStatuses reads AWS scan statuses without fact warnings.
func ReadAWSCloudScanStatuses(ctx context.Context, queryer db.Queryer) ([]statuscloud.AWSScanStatus, bool, error) {
	return readAWSCloudScanStatusesWithWarnings(ctx, queryer, true)
}

func readAWSCloudScanStatusesWithWarnings(ctx context.Context, queryer db.Queryer, includeFactWarnings bool) ([]statuscloud.AWSScanStatus, bool, error) {
	query := awsCloudScanStatusSummaryQuery
	if includeFactWarnings {
		query = AWSCloudScanStatusQuery
	}
	rows, err := queryer.QueryContext(ctx, query, awsCloudScanStatusLimit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list AWS cloud scan statuses: %w", err)
	}
	defer func() { _ = rows.Close() }()

	output := []statuscloud.AWSScanStatus{}
	for rows.Next() {
		var row statuscloud.AWSScanStatus
		var lastStartedAt sql.NullTime
		var lastObservedAt sql.NullTime
		var lastCompletedAt sql.NullTime
		var lastSuccessfulAt sql.NullTime
		var awsWarningsJSON string
		if err := rows.Scan(
			&row.CollectorInstanceID,
			&row.AccountID,
			&row.Region,
			&row.ServiceKind,
			&row.ScopeID,
			&row.GenerationID,
			&row.Status,
			&row.CommitStatus,
			&row.FailureClass,
			&row.FailureMessage,
			&row.APICallCount,
			&row.ThrottleCount,
			&row.WarningCount,
			&row.ResourceCount,
			&row.RelationshipCount,
			&row.TagObservationCount,
			&row.BudgetExhausted,
			&row.CredentialFailed,
			&lastStartedAt,
			&lastObservedAt,
			&lastCompletedAt,
			&lastSuccessfulAt,
			&row.UpdatedAt,
			&awsWarningsJSON,
		); err != nil {
			return nil, false, fmt.Errorf("list AWS cloud scan statuses: %w", err)
		}
		warnings, err := parseAWSWarningsJSON(awsWarningsJSON)
		if err != nil {
			return nil, false, fmt.Errorf("list AWS cloud scan statuses: %w", err)
		}
		if warnings.warningCount > 0 {
			row.FactWarningCount = warnings.warningCount
			row.DeniedServices = warnings.deniedServices
			row.SkippedServices = warnings.skippedServices
			row.WarningsTruncated = warnings.truncated
			if warnings.warningCount > row.WarningCount {
				row.WarningCount = warnings.warningCount
			}
		}
		if warnings.truncated {
			slog.WarnContext(
				ctx,
				"aws scan status aws_warning rollup truncated at per-row limit",
				slog.String("scope_id", row.ScopeID),
				slog.String("generation_id", row.GenerationID),
				slog.String("service_kind", row.ServiceKind),
				slog.Int("warning_limit", AWSWarningPerRowLimit),
			)
		}
		row.LastStartedAt = scalars.NullableTimeUTC(lastStartedAt)
		row.LastObservedAt = scalars.NullableTimeUTC(lastObservedAt)
		row.LastCompletedAt = scalars.NullableTimeUTC(lastCompletedAt)
		row.LastSuccessfulAt = scalars.NullableTimeUTC(lastSuccessfulAt)
		row.UpdatedAt = row.UpdatedAt.UTC()
		output = append(output, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("list AWS cloud scan statuses: %w", err)
	}
	if len(output) > awsCloudScanStatusLimit {
		return output[:awsCloudScanStatusLimit], true, nil
	}
	return output, false, nil
}

type awsWarningSummaryItem struct {
	WarningKind string `json:"warning_kind"`
	ErrorClass  string `json:"error_class"`
	ServiceKind string `json:"service_kind"`
	// Effect is the warning's attributes.effect, which tells a cut posture
	// read from a service that failed or was skipped.
	Effect string `json:"effect"`
}

type awsWarningRollup struct {
	warningCount    int
	deniedServices  []string
	skippedServices []string
	truncated       bool
}

func parseAWSWarningsJSON(raw string) (awsWarningRollup, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return awsWarningRollup{}, nil
	}
	var items []awsWarningSummaryItem
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return awsWarningRollup{}, fmt.Errorf("decode aws warnings JSON: %w", err)
	}
	truncated := len(items) > AWSWarningPerRowLimit
	if truncated {
		items = items[:AWSWarningPerRowLimit]
	}
	deniedSet := make(map[string]struct{}, len(items))
	skippedSet := make(map[string]struct{}, len(items))
	count := 0
	for _, item := range items {
		count++
		service := strings.TrimSpace(item.ServiceKind)
		if service == "" {
			continue
		}
		// A cut posture read shares warning_kind loader_failed with a failed
		// loader, but the service's other reads completed, so it is neither
		// denied nor skipped. It still counts as a warning. Only Inspector2 has a
		// posture read: the effect on another service's warning is an ordinary
		// loader failure, as the finding reducer reads it.
		if item.Effect == cloud.AWSWarningEffectPostureTruncated && isPostureService(service) {
			continue
		}
		warningKind := strings.ToLower(strings.TrimSpace(item.WarningKind))
		errorClass := strings.ToLower(strings.TrimSpace(item.ErrorClass))
		switch {
		case warningKind == "permission_denied" || errorClass == "access_denied" || errorClass == "permission_denied":
			deniedSet[service] = struct{}{}
		case warningKind == "service_skipped":
			skippedSet[service] = struct{}{}
		case warningKind == "loader_failed":
			switch errorClass {
			case "throttled", "not_found", "network_timeout", "loader_error":
				skippedSet[service] = struct{}{}
			}
		}
	}
	return awsWarningRollup{
		warningCount:    count,
		deniedServices:  sortedAWSWarningServices(deniedSet),
		skippedServices: sortedAWSWarningServices(skippedSet),
		truncated:       truncated,
	}, nil
}

func sortedAWSWarningServices(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return slices.Clip(out)
}

// isPostureService reports whether service names Inspector2, the one service
// whose read emits vulnerability posture rows.
func isPostureService(service string) bool {
	canonical, ok := secfinding.WarningCoverageService(service)
	return ok && canonical == "inspector2"
}
