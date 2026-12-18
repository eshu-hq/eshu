// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Bounds for the empty-deployments coverage probe. The probe reads the newest
// deploymentCoverageRunScan runs of the anchor to find their collector scopes,
// at most deploymentCoverageWarningsPerScope active warnings per scope, and at
// most deploymentCoverageMaxRows rows in total.
const (
	deploymentCoverageRunScan          = 500
	deploymentCoverageWarningsPerScope = 5
	deploymentCoverageMaxRows          = 50

	deploymentCoverageSource          = "provider_deployments_api"
	deploymentCoverageStatusChecked   = "checked"
	deploymentCoverageStatusFailed    = "unavailable"
	deploymentCoverageNextCallLimit   = 25
	deploymentCoverageOperation       = "cicd_deployment_coverage_read"
	deploymentsTruthReason            = "resolved from the indexed cicd_deployments_current current-state read model, which holds provider Deployments API objects only; workflow runs that deploy without a provider deployment are listed by list_ci_cd_runs"
	deploymentCoverageUnavailableText = "the deployment coverage probe failed, so this empty page is not checked against workflow runs or collector warnings; retry or call list_ci_cd_runs"
)

// deploymentCoverageWarningReasons are the ci.warning reasons the GitHub
// Actions collector emits when provider deployments were omitted from a
// generation (ghactionsruntime/source_deployments.go): the token lacked the
// Deployments read permission, or the deployments list was truncated.
var deploymentCoverageWarningReasons = []string{"deployment_permission_denied", "deployments_truncated"}

var errDeploymentCoverageUnanchored = errors.New("deployment coverage requires a repository_id or scope_id anchor")

// DeploymentCoverageFilter anchors the coverage probe an empty
// GET /api/v0/ci-cd/deployments page runs. At least one of RepositoryID or
// ScopeID must be set; Grant bounds which run scopes may contribute.
type DeploymentCoverageFilter struct {
	RepositoryID string
	ScopeID      string
	Grant        ReadModelGrant
}

// DeploymentCoverageWarning is one active ci.warning that reports provider
// deployment evidence the collector could not read for a scope.
type DeploymentCoverageWarning struct {
	ScopeID    string    `json:"scope_id"`
	Reason     string    `json:"reason"`
	Message    string    `json:"message,omitempty"`
	ObservedAt time.Time `json:"observed_at"`
}

// DeploymentCoverage reports, for the anchor of an empty deployments page,
// whether cicd_runs_current holds workflow runs and which active collector
// warnings explain omitted provider deployments for those runs' scopes.
type DeploymentCoverage struct {
	WorkflowRunsObserved bool
	Warnings             []DeploymentCoverageWarning
}

// deploymentCoverageSummary is the "deployment_coverage" response block.
// WorkflowRunsObserved is a pointer so an unavailable probe makes no claim.
type deploymentCoverageSummary struct {
	Status               string                      `json:"status"`
	Source               string                      `json:"source"`
	WorkflowRunsObserved *bool                       `json:"workflow_runs_observed,omitempty"`
	Warnings             []DeploymentCoverageWarning `json:"warnings"`
	Reason               string                      `json:"reason"`
}

// BuildDeploymentCoverageQuery returns the SQL and bound arguments for the
// coverage probe. The run_scopes CTE applies the anchor and caller grant to
// cicd_runs_current before its LIMIT, so only in-grant scopes reach the
// warning lookup. Each scope then reads its active-generation ci.warning facts
// through fact_records_scope_generation_idx with domain_family partition
// pruning. A scope with no warning still yields one row (NULL warning), which
// is how the caller learns that workflow runs exist.
func BuildDeploymentCoverageQuery(f DeploymentCoverageFilter) (string, []any) {
	args := &readModelArgs{}
	var preds []string
	if f.RepositoryID != "" {
		preds = append(preds, "repository_id = "+args.add(f.RepositoryID)+" AND repository_id <> ''")
	}
	if f.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(f.ScopeID))
	}
	if gp := readModelGrantPredicate(f.Grant, args); gp != "" {
		preds = append(preds, gp)
	}
	runCap := args.add(deploymentCoverageRunScan)
	reasons := args.add(array.Of(deploymentCoverageWarningReasons))
	perScope := args.add(deploymentCoverageWarningsPerScope)
	maxRows := args.add(deploymentCoverageMaxRows)
	query := `WITH run_scopes AS MATERIALIZED (
    SELECT DISTINCT recent.scope_id
    FROM (
        SELECT scope_id
        FROM cicd_runs_current` + readModelWhere(preds) + `
        ORDER BY started_at DESC
        LIMIT ` + runCap + `
    ) AS recent
)
SELECT run_scopes.scope_id,
       COALESCE(warning.reason, ''),
       COALESCE(warning.message, ''),
       warning.observed_at
FROM run_scopes
LEFT JOIN LATERAL (
    SELECT fact.payload->>'reason' AS reason,
           fact.payload->>'message' AS message,
           fact.observed_at,
           fact.fact_id
    FROM ingestion_scopes AS scope
    JOIN fact_records AS fact
      ON fact.scope_id = scope.scope_id
     AND fact.generation_id = scope.active_generation_id
    WHERE scope.scope_id = run_scopes.scope_id
      AND fact.fact_kind = 'ci.warning'
      AND fact.domain_family = 'kubernetes_runtime'
      AND fact.is_tombstone = FALSE
      AND fact.payload->>'reason' = ANY(` + reasons + `)
    ORDER BY fact.observed_at DESC, fact.fact_id ASC
    LIMIT ` + perScope + `
) AS warning ON TRUE
ORDER BY run_scopes.scope_id ASC, warning.observed_at DESC NULLS LAST, warning.fact_id ASC
LIMIT ` + maxRows
	return query, args.values
}

// DeploymentCoverage executes BuildDeploymentCoverageQuery. An empty grant
// reads nothing; an unanchored filter is refused rather than scanning every
// run.
func (s *PostgresReadModelStore) DeploymentCoverage(ctx context.Context, filter DeploymentCoverageFilter) (DeploymentCoverage, error) {
	if s == nil || s.reader == nil {
		return DeploymentCoverage{}, fmt.Errorf("cicd deployment coverage store is unavailable")
	}
	if filter.RepositoryID == "" && filter.ScopeID == "" {
		return DeploymentCoverage{}, errDeploymentCoverageUnanchored
	}
	out := DeploymentCoverage{Warnings: []DeploymentCoverageWarning{}}
	if filter.Grant.Empty() {
		return out, nil
	}
	query, args := BuildDeploymentCoverageQuery(filter)
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return DeploymentCoverage{}, fmt.Errorf("query cicd deployment coverage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var scopeID, reason, message string
		var observedAt sql.NullTime
		if err := rows.Scan(&scopeID, &reason, &message, &observedAt); err != nil {
			return DeploymentCoverage{}, fmt.Errorf("scan cicd deployment coverage row: %w", err)
		}
		out.WorkflowRunsObserved = true
		if reason == "" || !observedAt.Valid {
			continue
		}
		out.Warnings = append(out.Warnings, DeploymentCoverageWarning{
			ScopeID: scopeID, Reason: reason, Message: message, ObservedAt: observedAt.Time.UTC(),
		})
	}
	if err := rows.Err(); err != nil {
		return DeploymentCoverage{}, fmt.Errorf("iterate cicd deployment coverage: %w", err)
	}
	return out, nil
}

// attachDeploymentCoverage explains an empty, anchored first deployments page.
// cicd_deployments_current holds provider Deployments API objects only, so an
// empty page proves no provider deployment, not that nothing deployed. The
// block reports whether the anchor has workflow runs and any active ci.warning
// omissions, and recommends list_ci_cd_runs when runs exist. A probe failure
// is reported as status "unavailable" (and logged on the span) instead of
// failing a page whose deployment answer is already correct.
func (h *Handler) attachDeploymentCoverage(
	ctx context.Context,
	body map[string]any,
	filter DeploymentCoverageFilter,
) {
	span := trace.SpanFromContext(ctx)
	coverage, err := h.ReadModel.DeploymentCoverage(ctx, filter)
	if err != nil {
		span.RecordError(err)
		span.SetAttributes(attribute.String("eshu.cicd_deployments.coverage_status", deploymentCoverageStatusFailed))
		h.warnDeploymentCoverageFailed(ctx, filter.RepositoryID, err)
		body["deployment_coverage"] = deploymentCoverageSummary{
			Status:   deploymentCoverageStatusFailed,
			Source:   deploymentCoverageSource,
			Warnings: []DeploymentCoverageWarning{},
			Reason:   deploymentCoverageUnavailableText,
		}
		return
	}
	warnings := coverage.Warnings
	if warnings == nil {
		warnings = []DeploymentCoverageWarning{}
	}
	runsObserved := coverage.WorkflowRunsObserved
	span.SetAttributes(
		attribute.String("eshu.cicd_deployments.coverage_status", deploymentCoverageStatusChecked),
		attribute.Bool("eshu.cicd_deployments.workflow_runs_observed", runsObserved),
		attribute.Int("eshu.cicd_deployments.coverage_warnings", len(warnings)),
	)
	body["deployment_coverage"] = deploymentCoverageSummary{
		Status:               deploymentCoverageStatusChecked,
		Source:               deploymentCoverageSource,
		WorkflowRunsObserved: &runsObserved,
		Warnings:             warnings,
		Reason:               deploymentCoverageReason(runsObserved, len(warnings) > 0),
	}
	if !runsObserved {
		return
	}
	arguments := map[string]any{"limit": deploymentCoverageNextCallLimit}
	if filter.RepositoryID != "" {
		arguments["repository_id"] = filter.RepositoryID
	}
	if filter.ScopeID != "" {
		arguments["scope_id"] = filter.ScopeID
	}
	body["recommended_next_calls"] = []map[string]any{{
		"tool":      "list_ci_cd_runs",
		"reason":    "workflow runs exist for this anchor; a workflow that deploys through a CLI step without a provider environment appears only in the run timeline",
		"arguments": arguments,
	}}
}

func deploymentCoverageReason(runsObserved, hasWarnings bool) string {
	reason := "no provider Deployments API object matched;"
	if runsObserved {
		reason += " workflow runs exist for this anchor, so deploys driven by a CLI step without a provider environment are visible only through list_ci_cd_runs"
	} else {
		reason += " no workflow runs are projected for this anchor either"
	}
	if hasWarnings {
		reason += "; active collector warnings report omitted deployment evidence"
	}
	return reason
}

func (h *Handler) warnDeploymentCoverageFailed(ctx context.Context, repoID string, err error) {
	logger := slog.Default()
	if h != nil && h.Logger != nil {
		logger = h.Logger
	}
	logger.WarnContext(ctx, "CI/CD deployment coverage probe failed; empty deployments page reports coverage unavailable",
		telemetry.EventAttr("cicd_query.stage_completed"),
		log.Operation(deploymentCoverageOperation),
		slog.String("stage", "cicd_deployment_coverage"),
		slog.String("repo_id", repoID),
		slog.Bool("error", true),
		slog.String("error_type", fmt.Sprintf("%T", err)),
	)
}
