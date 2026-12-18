// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// PostgresRegressionReader implements remediation.RegressionReader over active
// reducer_aws_cloud_runtime_drift_finding rows with finding_kind =
// launch_template_ami_regression.
type PostgresRegressionReader struct {
	DB db.Queryer
}

// NewPostgresRegressionReader builds a PostgresRegressionReader over queryer,
// returning nil when queryer is nil.
func NewPostgresRegressionReader(queryer db.Queryer) *PostgresRegressionReader {
	if queryer == nil {
		return nil
	}
	return &PostgresRegressionReader{DB: queryer}
}

var _ remediation.RegressionReader = (*PostgresRegressionReader)(nil)

type driftRegressionPayload struct {
	ARN      string                                     `json:"arn"`
	Evidence []pgstatus.AWSCloudRuntimeDriftEvidenceRow `json:"evidence"`
}

// ListAMIRegressions loads active Launch Template AMI patch regression signals
// bounded by filter.
func (r *PostgresRegressionReader) ListAMIRegressions(ctx context.Context, filter remediation.RegressionFilter) ([]remediation.AMIRegressionSignal, error) {
	if r == nil || r.DB == nil {
		return nil, nil
	}
	limit := filter.Limit
	if limit <= 0 || limit > remediation.MaxResultLimit {
		limit = remediation.MaxResultLimit
	}

	var b strings.Builder
	b.WriteString(`SELECT fr.scope_id, fr.observed_at, fr.payload
FROM fact_records AS fr
JOIN ingestion_scopes AS s
  ON s.scope_id = fr.scope_id
 AND s.active_generation_id = fr.generation_id
JOIN scope_generations AS g
  ON g.scope_id = fr.scope_id
 AND g.generation_id = fr.generation_id
 AND g.status = 'active'
WHERE fr.fact_kind = 'reducer_aws_cloud_runtime_drift_finding'
  AND fr.domain_family = 'reducer_derived'
  AND fr.is_tombstone = FALSE
  AND fr.payload->>'finding_kind' = $1`)
	args := []any{
		cloudruntime.FindingKindLaunchTemplateAMIRegression,
	}
	if len(filter.ScopeIDs) > 0 {
		args = append(args, array.StringArray(filter.ScopeIDs))
		fmt.Fprintf(&b, " AND fr.scope_id = ANY($%d::text[])", len(args))
	}
	acct := strings.TrimSpace(filter.AccountID)
	region := strings.ToLower(strings.TrimSpace(filter.Region))
	switch {
	case acct != "" && region != "":
		exact := fmt.Sprintf("aws:%s:%s", acct, region)
		prefix := fmt.Sprintf("aws:%s:%s:%%", escapeLike(acct), escapeLike(region))
		args = append(args, exact, prefix)
		fmt.Fprintf(&b, " AND (fr.scope_id = $%d OR fr.scope_id LIKE $%d ESCAPE '\\')", len(args)-1, len(args))
	case acct != "":
		args = append(args, fmt.Sprintf("aws:%s:%%", escapeLike(acct)))
		fmt.Fprintf(&b, " AND fr.scope_id LIKE $%d ESCAPE '\\'", len(args))
	case region != "":
		escapedRegion := escapeLike(region)
		args = append(args, fmt.Sprintf("aws:%%:%s", escapedRegion), fmt.Sprintf("aws:%%:%s:%%", escapedRegion))
		fmt.Fprintf(&b, " AND (fr.scope_id LIKE $%d ESCAPE '\\' OR fr.scope_id LIKE $%d ESCAPE '\\')", len(args)-1, len(args))
	}
	b.WriteString(" ORDER BY fr.scope_id ASC, fr.fact_id ASC")
	args = append(args, limit)
	fmt.Fprintf(&b, " LIMIT $%d", len(args))

	rows, err := r.DB.QueryContext(db.WithQuerySummary(ctx, "remediation_progress.ami_regressions"), b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("query active launch_template_ami_regression findings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []remediation.AMIRegressionSignal
	for rows.Next() {
		var scopeID string
		var observedAt time.Time
		var rawPayload []byte
		if err := rows.Scan(&scopeID, &observedAt, &rawPayload); err != nil {
			return nil, fmt.Errorf("scan launch_template_ami_regression finding: %w", err)
		}
		var payload driftRegressionPayload
		if err := json.Unmarshal(rawPayload, &payload); err != nil {
			continue
		}
		sig := signalFromDriftFinding(scopeID, observedAt, payload)
		if filter.AccountID != "" && !strings.EqualFold(sig.AccountID, strings.TrimSpace(filter.AccountID)) {
			continue
		}
		if filter.Region != "" && !strings.EqualFold(sig.Region, strings.TrimSpace(filter.Region)) {
			continue
		}
		out = append(out, sig)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate launch_template_ami_regression findings: %w", err)
	}
	return out, nil
}

func signalFromDriftFinding(scopeID string, observedAt time.Time, payload driftRegressionPayload) remediation.AMIRegressionSignal {
	obs := observedAt.UTC()
	sig := remediation.AMIRegressionSignal{
		RegressedAt: &obs,
	}
	if parts := strings.Split(strings.TrimSpace(scopeID), ":"); len(parts) >= 3 && parts[0] == "aws" {
		sig.AccountID = parts[1]
		sig.Region = parts[2]
	}
	if arn := strings.TrimSpace(payload.ARN); arn != "" {
		if parts := strings.Split(arn, ":"); len(parts) >= 6 {
			if sig.Region == "" {
				sig.Region = parts[3]
			}
			if sig.AccountID == "" {
				sig.AccountID = parts[4]
			}
			res := parts[5]
			if _, after, ok := strings.Cut(res, "/"); ok && strings.HasPrefix(after, "lt-") {
				sig.LaunchTemplateID = after
			}
		}
	}
	for _, ev := range payload.Evidence {
		val := strings.TrimSpace(ev.Value)
		switch strings.TrimSpace(ev.Key) {
		case "regression_reason":
			sig.Reason = val
		case "prior_ami_id":
			sig.PreviousAMIID = val
		case "current_ami_id":
			sig.RegressedAMIID = val
		case "linked_git_repo_id":
			sig.RepositoryID = val
		case "launch_template_id":
			if val != "" {
				sig.LaunchTemplateID = val
			}
		case "launch_template_name":
			sig.LaunchTemplateName = val
		case "cloud_resource_uid":
			sig.ResourceID = val
		}
	}
	return sig
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
