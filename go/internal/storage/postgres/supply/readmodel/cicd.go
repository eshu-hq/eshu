// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// cicdLockKey names the one advisory lock both CI/CD tables share, so a
// generation's runs and deployments commit together under one lock.
const cicdLockKey = "cicd_current"

var cicdRunsSpec = tableSpec{
	table: TableCICDRuns,
	keys:  []string{"scope_id", "provider", "run_id", "run_attempt"},
	columns: []column{
		{"scope_id", colText},
		{"provider", colText},
		{"run_id", colText},
		{"run_attempt", colText},
		{"generation_id", colText},
		{"fencing_token", colBigint},
		{"fact_id", colText},
		{"run_number", colText},
		{"repository_id", colText},
		{"provider_repository_id", colText},
		{"workflow_name", colText},
		{"workflow_id", colText},
		{"workflow_path", colText},
		{"event", colText},
		{"status", colText},
		{"result", colText},
		{"branch", colText},
		{"commit_sha", colText},
		{"environment", colText},
		{"actor", colText},
		{"triggering_actor", colText},
		{"url", colText},
		{"started_at", colNullTimestamp},
		{"provider_updated_at", colNullTimestamp},
		{"observed_at", colTimestamp},
	},
}

var cicdDeploymentsSpec = tableSpec{
	table: TableCICDDeployments,
	keys:  []string{"scope_id", "provider", "deployment_id"},
	columns: []column{
		{"scope_id", colText},
		{"provider", colText},
		{"deployment_id", colText},
		{"generation_id", colText},
		{"fencing_token", colBigint},
		{"fact_id", colText},
		{"repository_id", colText},
		{"environment", colText},
		{"original_environment", colText},
		{"commit_sha", colText},
		{"branch", colText},
		{"task", colText},
		{"status", colText},
		{"status_id", colText},
		{"production_environment", colNullBool},
		{"transient_environment", colNullBool},
		{"environment_url", colText},
		{"log_url", colText},
		{"provider_created_at", colNullTimestamp},
		{"provider_updated_at", colNullTimestamp},
		{"observed_at", colTimestamp},
	},
}

// UpsertCICD applies one scope generation's CI/CD runs and deployments in a
// single transaction under the scope's cicd_current lock. CI/CD generations
// can be partial (an artifact-only or deployment-only delta), so the write
// upserts under the fencing guard and deletes only on tombstone evidence; it
// never prunes rows a generation did not mention. A write whose generation is
// no longer the scope's active generation changes nothing and reports
// Superseded.
func (s *Store) UpsertCICD(ctx context.Context, write CICDWrite) (WriteResult, error) {
	if err := requireIdentity(TableCICDRuns, write.ScopeID, write.GenerationID); err != nil {
		return WriteResult{}, err
	}
	runs, err := normalizeCICDRuns(write.Runs, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	deployments, err := normalizeCICDDeployments(write.Deployments, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	runDeletes, deployDeletes, err := cicdDeletionRows(write)
	if err != nil {
		return WriteResult{}, err
	}
	var runTable, deployTable TableResult
	superseded, err := s.scopeTx(ctx, "supply_chain_read_models.upsert_cicd", cicdLockKey,
		write.ScopeID, write.GenerationID, func(ctx context.Context, tx db.ExecQueryer) error {
			runRows := make([][]string, len(runs))
			for i, r := range runs {
				runRows[i] = cicdRunRow(write, r)
			}
			upserted, err := execUpserts(ctx, tx, cicdRunsSpec, runRows)
			if err != nil {
				return err
			}
			runTable.Upserted, runTable.StaleSkipped = upserted, int64(len(runs))-upserted
			if runTable.Deleted, err = execDeletes(ctx, tx, cicdRunsSpec, write.ScopeID, runDeletes); err != nil {
				return err
			}
			deployRows := make([][]string, len(deployments))
			for i, d := range deployments {
				deployRows[i] = cicdDeploymentRow(write, d)
			}
			if upserted, err = execUpserts(ctx, tx, cicdDeploymentsSpec, deployRows); err != nil {
				return err
			}
			deployTable.Upserted, deployTable.StaleSkipped = upserted, int64(len(deployments))-upserted
			deployTable.Deleted, err = execDeletes(ctx, tx, cicdDeploymentsSpec, write.ScopeID, deployDeletes)
			return err
		})
	if err != nil {
		return WriteResult{}, err
	}
	if superseded {
		return WriteResult{Superseded: true, Tables: map[string]TableResult{
			TableCICDRuns:        {StaleSkipped: int64(len(runs))},
			TableCICDDeployments: {StaleSkipped: int64(len(deployments))},
		}}, nil
	}
	return WriteResult{Tables: map[string]TableResult{TableCICDRuns: runTable, TableCICDDeployments: deployTable}}, nil
}

func cicdRunRow(write CICDWrite, r CICDRun) []string {
	return []string{
		write.ScopeID, r.Provider, r.RunID,
		r.RunAttempt, r.OrGeneration(write.GenerationID).GenerationID, formatToken(r.Token),
		r.FactID, r.RunNumber, r.RepositoryID,
		r.ProviderRepositoryID, r.WorkflowName, r.WorkflowID,
		r.WorkflowPath, r.Event, r.Status,
		r.Result, r.Branch, r.CommitSHA,
		r.Environment, r.Actor, r.TriggeringActor,
		r.URL, formatOptionalTime(r.StartedAt), formatOptionalTime(r.ProviderUpdatedAt),
		formatTime(r.ObservedAt),
	}
}

func cicdDeploymentRow(write CICDWrite, d CICDDeployment) []string {
	return []string{
		write.ScopeID, d.Provider, d.DeploymentID,
		d.OrGeneration(write.GenerationID).GenerationID, formatToken(d.Token), d.FactID,
		d.RepositoryID, d.Environment, d.OriginalEnvironment,
		d.CommitSHA, d.Branch, d.Task,
		d.Status, d.StatusID, formatOptionalBool(d.ProductionEnvironment),
		formatOptionalBool(d.TransientEnvironment), d.EnvironmentURL, d.LogURL,
		formatOptionalTime(d.ProviderCreatedAt), formatOptionalTime(d.ProviderUpdatedAt),
		formatTime(d.ObservedAt),
	}
}

func runKey(provider, runID, attempt string) string {
	return provider + "\x00" + runID + "\x00" + attempt
}

// normalizeCICDRuns validates identity, deduplicates by run key keeping the
// fencing winner, and sorts by key.
func normalizeCICDRuns(in []CICDRun, generationID string) ([]CICDRun, error) {
	byKey := make(map[string]CICDRun, len(in))
	for _, r := range in {
		r.Provider, r.RunID, r.RunAttempt = strings.TrimSpace(r.Provider), strings.TrimSpace(r.RunID), strings.TrimSpace(r.RunAttempt)
		if r.Provider == "" || r.RunID == "" || r.RunAttempt == "" {
			return nil, fmt.Errorf("%s row requires provider, run_id, and run_attempt", TableCICDRuns)
		}
		key := runKey(r.Provider, r.RunID, r.RunAttempt)
		if err := requireFence(TableCICDRuns, key, r.Fence); err != nil {
			return nil, err
		}
		r.Fence = r.OrGeneration(generationID)
		if existing, ok := byKey[key]; ok && !fenceNewerOrEqual(r.Fence, existing.Fence) {
			continue
		}
		byKey[key] = r
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]CICDRun, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out, nil
}

// normalizeCICDDeployments validates identity, deduplicates by deployment
// key keeping the fencing winner, and sorts by key.
func normalizeCICDDeployments(in []CICDDeployment, generationID string) ([]CICDDeployment, error) {
	byKey := make(map[string]CICDDeployment, len(in))
	for _, d := range in {
		d.Provider, d.DeploymentID = strings.TrimSpace(d.Provider), strings.TrimSpace(d.DeploymentID)
		if d.Provider == "" || d.DeploymentID == "" {
			return nil, fmt.Errorf("%s row requires provider and deployment_id", TableCICDDeployments)
		}
		key := d.Provider + "\x00" + d.DeploymentID
		if err := requireFence(TableCICDDeployments, key, d.Fence); err != nil {
			return nil, err
		}
		d.Fence = d.OrGeneration(generationID)
		if existing, ok := byKey[key]; ok && !fenceNewerOrEqual(d.Fence, existing.Fence) {
			continue
		}
		byKey[key] = d
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]CICDDeployment, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out, nil
}

func cicdDeletionRows(write CICDWrite) (runs, deployments [][]string, err error) {
	for _, d := range write.RunDeletions {
		provider, runID, attempt := strings.TrimSpace(d.Provider), strings.TrimSpace(d.RunID), strings.TrimSpace(d.RunAttempt)
		if provider == "" || runID == "" || attempt == "" {
			return nil, nil, fmt.Errorf("%s deletion requires provider, run_id, and run_attempt", TableCICDRuns)
		}
		if err := requireFence(TableCICDRuns, runKey(provider, runID, attempt), d.Fence); err != nil {
			return nil, nil, err
		}
		runs = append(runs, append([]string{provider, runID, attempt}, fenceCells(d.Fence, write.GenerationID)...))
	}
	for _, d := range write.DeploymentDeletions {
		provider, id := strings.TrimSpace(d.Provider), strings.TrimSpace(d.DeploymentID)
		if provider == "" || id == "" {
			return nil, nil, fmt.Errorf("%s deletion requires provider and deployment_id", TableCICDDeployments)
		}
		if err := requireFence(TableCICDDeployments, provider+"\x00"+id, d.Fence); err != nil {
			return nil, nil, err
		}
		deployments = append(deployments, append([]string{provider, id}, fenceCells(d.Fence, write.GenerationID)...))
	}
	return runs, deployments, nil
}
