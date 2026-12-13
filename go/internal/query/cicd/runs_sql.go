// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const runColumns = `scope_id, provider, run_id, run_attempt, fact_id,
       run_number, repository_id, provider_repository_id, workflow_name, workflow_id,
       workflow_path, event, status, result, branch,
       commit_sha, environment, actor, triggering_actor, url,
       started_at, provider_updated_at, observed_at`

const deploymentColumns = `scope_id, provider, deployment_id, fact_id, repository_id,
       environment, original_environment, commit_sha, branch, task,
       status, status_id, production_environment, transient_environment, environment_url,
       log_url, provider_created_at, provider_updated_at, observed_at`

type readModelArgs struct{ values []any }

func (a *readModelArgs) add(v any) string {
	a.values = append(a.values, v)
	return fmt.Sprintf("$%d", len(a.values))
}

func readModelWhere(preds []string) string {
	if len(preds) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(preds, "\n  AND ")
}

func readModelGrantPredicate(g ReadModelGrant, args *readModelArgs) string {
	if g.AllScopes {
		return ""
	}
	arms := make([]string, 0, 2)
	if len(g.AllowedScopeIDs) > 0 {
		arms = append(arms, "scope_id = ANY("+args.add(array.Of(g.AllowedScopeIDs))+")")
	}
	if len(g.AllowedRepositoryIDs) > 0 {
		arms = append(arms, "repository_id = ANY("+args.add(array.Of(g.AllowedRepositoryIDs))+")")
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

// BuildListRunsQuery returns the exact SQL statement and bound arguments
// executed against cicd_runs_current. Order is
// (started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC).
func BuildListRunsQuery(f RunsFilter) (string, []any) {
	args := &readModelArgs{}
	var preds []string
	m := f.Match
	if m.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(m.ScopeID))
	}
	if m.Provider != "" {
		preds = append(preds, "provider = "+args.add(m.Provider))
	}
	if m.RepositoryID != "" {
		preds = append(preds, "repository_id = "+args.add(m.RepositoryID)+" AND repository_id <> ''")
	}
	if m.WorkflowName != "" {
		preds = append(preds, "workflow_name = "+args.add(m.WorkflowName)+" AND workflow_name <> ''")
	}
	if m.CommitSHA != "" {
		preds = append(preds, "commit_sha = "+args.add(m.CommitSHA)+" AND commit_sha <> ''")
	}
	if m.Branch != "" {
		preds = append(preds, "branch = "+args.add(m.Branch)+" AND branch <> ''")
	}
	if m.Environment != "" {
		preds = append(preds, "environment = "+args.add(m.Environment)+" AND environment <> ''")
	}
	if m.Status != "" {
		preds = append(preds, "status = "+args.add(m.Status))
	}
	if gp := readModelGrantPredicate(f.Grant, args); gp != "" {
		preds = append(preds, gp)
	}
	if f.After != nil {
		preds = append(preds, runCursorPredicate(f.After, args))
	}
	query := "SELECT " + runColumns +
		"\nFROM cicd_runs_current" +
		readModelWhere(preds) +
		"\nORDER BY started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC\nLIMIT " + args.add(f.Limit)
	return query, args.values
}

func runCursorPredicate(after *RunKeyset, args *readModelArgs) string {
	sP := args.add(after.ScopeID)
	pP := args.add(after.Provider)
	rP := args.add(after.RunID)
	aP := args.add(after.RunAttempt)
	tie := fmt.Sprintf("(scope_id, provider, run_id, run_attempt) > (%s, %s, %s, %s)", sP, pP, rP, aP)
	if after.StartedAt == nil {
		return "(started_at IS NOT NULL OR (started_at IS NULL AND " + tie + "))"
	}
	tsP := args.add(after.StartedAt.UTC())
	return fmt.Sprintf("(started_at <= %s AND (started_at < %s OR (started_at = %s AND %s)))", tsP, tsP, tsP, tie)
}

// BuildListDeploymentsQuery returns the exact SQL statement and bound arguments
// executed against cicd_deployments_current. Order is
// (provider_created_at DESC, scope_id ASC, provider ASC, deployment_id ASC).
func BuildListDeploymentsQuery(f DeploymentsFilter) (string, []any) {
	args := &readModelArgs{}
	var preds []string
	m := f.Match
	if m.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(m.ScopeID))
	}
	if m.Provider != "" {
		preds = append(preds, "provider = "+args.add(m.Provider))
	}
	if m.RepositoryID != "" {
		preds = append(preds, "repository_id = "+args.add(m.RepositoryID)+" AND repository_id <> ''")
	}
	if m.Environment != "" {
		preds = append(preds, "environment = "+args.add(m.Environment))
	}
	if m.CommitSHA != "" {
		preds = append(preds, "commit_sha = "+args.add(m.CommitSHA)+" AND commit_sha <> ''")
	}
	if m.Branch != "" {
		preds = append(preds, "branch = "+args.add(m.Branch)+" AND branch <> ''")
	}
	if m.Status != "" {
		preds = append(preds, "status = "+args.add(m.Status))
	}
	if gp := readModelGrantPredicate(f.Grant, args); gp != "" {
		preds = append(preds, gp)
	}
	if f.After != nil {
		preds = append(preds, deploymentCursorPredicate(f.After, args))
	}
	query := "SELECT " + deploymentColumns +
		"\nFROM cicd_deployments_current" +
		readModelWhere(preds) +
		"\nORDER BY provider_created_at DESC, scope_id ASC, provider ASC, deployment_id ASC\nLIMIT " + args.add(f.Limit)
	return query, args.values
}

func deploymentCursorPredicate(after *DeploymentKeyset, args *readModelArgs) string {
	sP := args.add(after.ScopeID)
	pP := args.add(after.Provider)
	dP := args.add(after.DeploymentID)
	tie := fmt.Sprintf("(scope_id, provider, deployment_id) > (%s, %s, %s)", sP, pP, dP)
	if after.ProviderCreatedAt == nil {
		return "(provider_created_at IS NOT NULL OR (provider_created_at IS NULL AND " + tie + "))"
	}
	tsP := args.add(after.ProviderCreatedAt.UTC())
	return fmt.Sprintf("(provider_created_at <= %s AND (provider_created_at < %s OR (provider_created_at = %s AND %s)))", tsP, tsP, tsP, tie)
}

// PostgresReadModelStore serves bounded queries over cicd_runs_current and
// cicd_deployments_current through db.ReadStore.
type PostgresReadModelStore struct {
	reader db.ReadStore
}

// NewPostgresReadModelStoreWithReadStore constructs a PostgresReadModelStore.
// Returns nil when reader is nil so handlers fail closed with 503.
func NewPostgresReadModelStoreWithReadStore(reader db.ReadStore) *PostgresReadModelStore {
	if reader == nil {
		return nil
	}
	return &PostgresReadModelStore{reader: reader}
}

// ListRuns executes BuildListRunsQuery and returns projected RunRow values.
func (s *PostgresReadModelStore) ListRuns(ctx context.Context, filter RunsFilter) ([]RunRow, error) {
	if s == nil || s.reader == nil {
		return nil, fmt.Errorf("cicd runs store is unavailable")
	}
	if filter.Grant.Empty() {
		return []RunRow{}, nil
	}
	query, args := BuildListRunsQuery(filter)
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cicd_runs_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RunRow, 0, max(filter.Limit, 0))
	for rows.Next() {
		var row RunRow
		var startedAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&row.ScopeID, &row.Provider, &row.RunID, &row.RunAttempt, &row.FactID,
			&row.RunNumber, &row.RepositoryID, &row.ProviderRepositoryID, &row.WorkflowName, &row.WorkflowID,
			&row.WorkflowPath, &row.Event, &row.Status, &row.Result, &row.Branch,
			&row.CommitSHA, &row.Environment, &row.Actor, &row.TriggeringActor, &row.URL,
			&startedAt, &updatedAt, &row.ObservedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cicd_runs_current row: %w", err)
		}
		row.StartedAt = nullTimeToPtr(startedAt)
		row.ProviderUpdatedAt = nullTimeToPtr(updatedAt)
		row.ObservedAt = row.ObservedAt.UTC()
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cicd_runs_current: %w", err)
	}
	return out, nil
}

// ListDeployments executes BuildListDeploymentsQuery and returns projected DeploymentRow values.
func (s *PostgresReadModelStore) ListDeployments(ctx context.Context, filter DeploymentsFilter) ([]DeploymentRow, error) {
	if s == nil || s.reader == nil {
		return nil, fmt.Errorf("cicd deployments store is unavailable")
	}
	if filter.Grant.Empty() {
		return []DeploymentRow{}, nil
	}
	query, args := BuildListDeploymentsQuery(filter)
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cicd_deployments_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]DeploymentRow, 0, max(filter.Limit, 0))
	for rows.Next() {
		var row DeploymentRow
		var prodEnv, transientEnv sql.NullBool
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&row.ScopeID, &row.Provider, &row.DeploymentID, &row.FactID, &row.RepositoryID,
			&row.Environment, &row.OriginalEnvironment, &row.CommitSHA, &row.Branch, &row.Task,
			&row.Status, &row.StatusID, &prodEnv, &transientEnv, &row.EnvironmentURL,
			&row.LogURL, &createdAt, &updatedAt, &row.ObservedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cicd_deployments_current row: %w", err)
		}
		row.ProductionEnvironment = nullBoolToPtr(prodEnv)
		row.TransientEnvironment = nullBoolToPtr(transientEnv)
		row.ProviderCreatedAt = nullTimeToPtr(createdAt)
		row.ProviderUpdatedAt = nullTimeToPtr(updatedAt)
		row.ObservedAt = row.ObservedAt.UTC()
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cicd_deployments_current: %w", err)
	}
	return out, nil
}

func nullBoolToPtr(v sql.NullBool) *bool {
	if !v.Valid {
		return nil
	}
	out := v.Bool
	return &out
}

func nullTimeToPtr(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	out := v.Time.UTC()
	return &out
}
