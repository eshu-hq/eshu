// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// WorkflowDeployTargetRecord is one bounded active ci.workflow_image_evidence
// row whose evidence_class is workflow_deploy_target and whose deploy target
// is an AWS Lambda function (`aws lambda update-function-code`). Account and
// region are set only when the workflow named a function ARN or a static
// --region literal.
type WorkflowDeployTargetRecord struct {
	FactID       string
	ScopeID      string
	RepositoryID string
	FunctionName string
	AccountID    string
	Region       string
	WorkflowPath string
	JobName      string
	StepName     string
	LineNumber   int
}

// listActiveWorkflowLambdaDeployTargetsSQL mirrors
// listActiveWorkflowImageEvidenceSQL's active-scope/active-generation joins and
// narrows to resolved Lambda deploy targets whose function name is one of the
// scope's observed Lambda names ($1), so an account with many unrelated
// workflows never trips the row cap.
const listActiveWorkflowLambdaDeployTargetsSQL = `
SELECT
    fact.fact_id,
    fact.scope_id,
    COALESCE(BTRIM(fact.payload->>'repository_id'), '') AS repository_id,
    COALESCE(BTRIM(fact.payload->>'deploy_target_name'), '') AS function_name,
    COALESCE(BTRIM(fact.payload->>'deploy_target_account_id'), '') AS account_id,
    COALESCE(BTRIM(fact.payload->>'deploy_target_region'), '') AS region,
    COALESCE(BTRIM(fact.payload->>'workflow_path'), '') AS workflow_path,
    COALESCE(BTRIM(fact.payload->>'job_name'), '') AS job_name,
    COALESCE(BTRIM(fact.payload->>'step_name'), '') AS step_name,
    COALESCE(BTRIM(fact.payload->>'line_number'), '') AS line_number
FROM ingestion_scopes AS scope
JOIN fact_records AS fact
  ON fact.scope_id = scope.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = fact.generation_id
WHERE scope.scope_kind IN ('repository', 'repository_ref')
  AND scope.source_system = 'git'
  AND scope.collector_kind = 'git'
  AND scope.status = 'active'
  AND generation.status = 'active'
  AND fact.fact_kind = 'ci.workflow_image_evidence'
  AND fact.source_system = 'git'
  AND fact.collector_kind = 'git'
  AND fact.is_tombstone = FALSE
  AND BTRIM(COALESCE(fact.payload->>'evidence_class', '')) = 'workflow_deploy_target'
  AND BTRIM(COALESCE(fact.payload->>'command_kind', '')) = 'aws_lambda_update_function_code'
  AND BTRIM(COALESCE(fact.payload->>'deploy_target_kind', '')) = 'aws_lambda_function'
  AND BTRIM(COALESCE(fact.payload->>'repository_id', '')) <> ''
  AND BTRIM(COALESCE(fact.payload->>'deploy_target_name', '')) = ANY($1::text[])
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $2
`

// ListActiveWorkflowLambdaDeployTargets loads active resolved Lambda
// deploy-target evidence whose function name is one of functionNames. It
// returns truncated = true when more than maxRows rows exist; callers must
// then fail closed rather than correlate a partial slice.
func (s *WorkflowImageStore) ListActiveWorkflowLambdaDeployTargets(
	ctx context.Context,
	functionNames []string,
) ([]WorkflowDeployTargetRecord, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, fmt.Errorf("workflow image store database is required")
	}
	names := normalizeFunctionNames(functionNames)
	if len(names) == 0 {
		return nil, false, nil
	}
	limit := s.maxRows
	if limit <= 0 {
		limit = DefaultMaxWorkflowImageRows
	}
	rows, err := s.db.QueryContext(ctx, listActiveWorkflowLambdaDeployTargetsSQL, array.Of(names), limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list active workflow lambda deploy targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var (
		records   []WorkflowDeployTargetRecord
		truncated bool
	)
	for rows.Next() {
		var (
			rec  WorkflowDeployTargetRecord
			line string
		)
		if err := rows.Scan(
			&rec.FactID,
			&rec.ScopeID,
			&rec.RepositoryID,
			&rec.FunctionName,
			&rec.AccountID,
			&rec.Region,
			&rec.WorkflowPath,
			&rec.JobName,
			&rec.StepName,
			&line,
		); err != nil {
			return nil, false, fmt.Errorf("scan active workflow lambda deploy target: %w", err)
		}
		if len(records) >= limit {
			truncated = true
			continue
		}
		if parsed, convErr := strconv.Atoi(line); convErr == nil && parsed > 0 {
			rec.LineNumber = parsed
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate active workflow lambda deploy targets: %w", err)
	}
	return records, truncated, nil
}

func normalizeFunctionNames(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
