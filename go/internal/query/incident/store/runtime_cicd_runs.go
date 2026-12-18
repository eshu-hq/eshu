// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// incidentRepositoryCICDRunCorrelationKind names the time-window correlation
// a non-container incident build/deploy edge carries. It is never an
// artifact-proven correlation, so the edge truth is always derived (or
// ambiguous), never exact.
const incidentRepositoryCICDRunCorrelationKind = "repository_cicd_run_window"

// incidentRepositoryCICDRun is one cicd_runs_current row for the incident's
// linked repository inside the incident change window.
type incidentRepositoryCICDRun struct {
	ScopeID      string
	Provider     string
	RunID        string
	RunAttempt   string
	FactID       string
	RepositoryID string
	WorkflowName string
	WorkflowPath string
	Event        string
	Status       string
	Result       string
	Branch       string
	CommitSHA    string
	Environment  string
	URL          string
	StartedAt    string
}

// incidentRepositoryCICDRuns is the bounded run read plus whether more rows
// existed past the bound.
type incidentRepositoryCICDRuns struct {
	Runs      []incidentRepositoryCICDRun
	Truncated bool
	Since     time.Time
	Until     time.Time
}

// readIncidentRepositoryCICDRuns reads the linked repository's CI/CD runs that
// started inside the incident change window. It reads nothing when the window
// is fully open (no incident timestamps and no caller bounds): without a
// window every run of the repository would look like a candidate.
func (s PostgresIncidentContextStore) readIncidentRepositoryCICDRuns(
	ctx context.Context,
	repositoryID string,
	since time.Time,
	until time.Time,
) (incidentRepositoryCICDRuns, error) {
	out := incidentRepositoryCICDRuns{Since: since, Until: until}
	repositoryID = strings.TrimSpace(repositoryID)
	if repositoryID == "" || (since.IsZero() && until.IsZero()) {
		return out, nil
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return out, nil
	}
	rows, err := s.queryer().QueryContext(
		ctx,
		incidentsql.ListCICDRunsForRepositoryWindowQuery,
		repositoryID,
		incidentContextSQLTime(since),
		incidentContextSQLTime(until),
		incidentRuntimeEvidenceLimit+1,
		array.Of(access.AllowedRepositoryIDs),
		array.Of(access.AllowedScopeIDs),
	)
	if err != nil {
		return out, fmt.Errorf("list incident repository ci/cd runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			run       incidentRepositoryCICDRun
			startedAt sql.NullTime
		)
		if err := rows.Scan(
			&run.ScopeID, &run.Provider, &run.RunID, &run.RunAttempt, &run.FactID,
			&run.RepositoryID, &run.WorkflowName, &run.WorkflowPath, &run.Event, &run.Status,
			&run.Result, &run.Branch, &run.CommitSHA, &run.Environment, &run.URL,
			&startedAt,
		); err != nil {
			return out, fmt.Errorf("scan incident repository ci/cd run: %w", err)
		}
		if startedAt.Valid {
			run.StartedAt = startedAt.Time.UTC().Format(time.RFC3339)
		}
		// Defense in depth beside the SQL grant predicate, using the same
		// canonical-repository-or-direct-scope grant as access.go.
		if access.Scoped() && !access.AllowsCanonicalRepositoryID(run.RepositoryID) && !access.AllowsDirectScopeID(run.ScopeID) {
			continue
		}
		if len(out.Runs) >= incidentRuntimeEvidenceLimit {
			out.Truncated = true
			continue
		}
		out.Runs = append(out.Runs, run)
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("iterate incident repository ci/cd runs: %w", err)
	}
	return out, nil
}

// buildIncidentRepositoryCICDRunEdges turns window-matched repository runs
// into build_deploy and commit edges. One run is a derived candidate; several
// runs are ambiguous (the window alone cannot pick one), except that a single
// shared commit across all runs still yields a derived commit edge when no
// run in the window lacks a commit_sha. Nothing
// here is ever exact: exact stays reserved for corroborated container-digest
// correlations.
func buildIncidentRepositoryCICDRunEdges(
	runs incidentRepositoryCICDRuns,
	repositoryID string,
) []model.IncidentContextEvidenceEdge {
	if len(runs.Runs) == 0 {
		return nil
	}
	window := incidentWindowText(runs.Since, runs.Until)
	if len(runs.Runs) == 1 && !runs.Truncated {
		run := runs.Runs[0]
		evidence := []model.IncidentContextEvidenceRef{incidentRepositoryCICDRunEvidenceRef(run)}
		edges := []model.IncidentContextEvidenceEdge{{
			Slot:       model.IncidentSlotBuildDeploy,
			TruthLabel: model.IncidentTruthDerived,
			Explanation: "linked repository has no container image identity; one CI/CD run for the repository started inside the incident change window " +
				window + " (time-window correlation, not artifact-proven)",
			Value:    incidentRepositoryCICDRunValue(run),
			Evidence: evidence,
		}}
		if run.CommitSHA != "" {
			edges = append(edges, incidentRepositoryCommitEdge(run.CommitSHA, repositoryID, run, evidence,
				"commit came from the only CI/CD run for the linked repository inside the incident change window "+window))
		}
		return edges
	}

	explanation := fmt.Sprintf(
		"linked repository has no container image identity; %d CI/CD runs for the repository started inside the incident change window %s, so no single build or deploy was selected",
		len(runs.Runs), window,
	)
	if runs.Truncated {
		explanation += fmt.Sprintf(" (more runs exist past the %d-run bound)", incidentRuntimeEvidenceLimit)
	}
	edges := []model.IncidentContextEvidenceEdge{{
		Slot:        model.IncidentSlotBuildDeploy,
		TruthLabel:  model.IncidentTruthAmbiguous,
		Explanation: explanation,
		Candidates:  incidentRepositoryCICDRunCandidates(runs.Runs),
	}}
	commits, hasBlank := distinctRunCommits(runs.Runs)
	switch {
	case len(commits) == 1 && !hasBlank && !runs.Truncated:
		evidence := make([]model.IncidentContextEvidenceRef, 0, len(runs.Runs))
		var carrier incidentRepositoryCICDRun
		for _, run := range runs.Runs {
			evidence = append(evidence, incidentRepositoryCICDRunEvidenceRef(run))
			if strings.TrimSpace(run.CommitSHA) == commits[0] && carrier.RunID == "" {
				carrier = run
			}
		}
		edge := incidentRepositoryCommitEdge(commits[0], repositoryID, carrier, evidence,
			"every CI/CD run for the linked repository inside the incident change window "+window+" built the same commit")
		// The commit is shared across runs, so no single run_id is the
		// selected build; the evidence refs name every run instead.
		delete(edge.Value, "run_id")
		edges = append(edges, edge)
	case len(commits) > 0 && (len(commits) > 1 || hasBlank || runs.Truncated):
		candidates := make([]model.IncidentContextEvidenceCandidate, 0, len(commits))
		for _, sha := range commits {
			candidates = append(candidates, model.IncidentContextEvidenceCandidate{
				ID:     sha,
				Label:  sha,
				Reason: "commit built by a CI/CD run inside the incident change window",
			})
		}
		edges = append(edges, model.IncidentContextEvidenceEdge{
			Slot:        model.IncidentSlotCommit,
			TruthLabel:  model.IncidentTruthAmbiguous,
			Explanation: "CI/CD runs inside the incident change window " + window + " name different possible commits",
			Candidates:  candidates,
		})
	}
	return edges
}

func incidentRepositoryCommitEdge(
	commitSHA string,
	repositoryID string,
	run incidentRepositoryCICDRun,
	evidence []model.IncidentContextEvidenceRef,
	explanation string,
) model.IncidentContextEvidenceEdge {
	return model.IncidentContextEvidenceEdge{
		Slot:        model.IncidentSlotCommit,
		TruthLabel:  model.IncidentTruthDerived,
		Explanation: explanation,
		Value: map[string]string{
			"commit_sha":    commitSHA,
			"repository_id": querycontract.FirstNonEmpty(run.RepositoryID, repositoryID),
			"provider":      run.Provider,
			"run_id":        run.RunID,
		},
		Evidence: evidence,
	}
}

func incidentRepositoryCICDRunValue(run incidentRepositoryCICDRun) map[string]string {
	return map[string]string{
		"provider":         run.Provider,
		"run_id":           run.RunID,
		"run_attempt":      run.RunAttempt,
		"repository_id":    run.RepositoryID,
		"workflow_name":    run.WorkflowName,
		"workflow_path":    run.WorkflowPath,
		"event":            run.Event,
		"status":           run.Status,
		"result":           run.Result,
		"branch":           run.Branch,
		"commit_sha":       run.CommitSHA,
		"environment":      run.Environment,
		"started_at":       run.StartedAt,
		"correlation_kind": incidentRepositoryCICDRunCorrelationKind,
		"provenance_only":  "false",
	}
}

func incidentRepositoryCICDRunEvidenceRef(run incidentRepositoryCICDRun) model.IncidentContextEvidenceRef {
	return incidentEvidenceRef("cicd_runs_current", run.FactID, run.URL, run.Provider)
}

func incidentRepositoryCICDRunCandidates(runs []incidentRepositoryCICDRun) []model.IncidentContextEvidenceCandidate {
	candidates := make([]model.IncidentContextEvidenceCandidate, 0, len(runs))
	for _, run := range runs {
		label := querycontract.FirstNonEmpty(run.WorkflowName, run.WorkflowPath, run.RunID)
		if run.StartedAt != "" {
			label += " @ " + run.StartedAt
		}
		candidates = append(candidates, model.IncidentContextEvidenceCandidate{
			ID:     querycontract.FirstNonEmpty(run.RunID, run.FactID),
			Label:  label,
			URL:    run.URL,
			Reason: "CI/CD run for the linked repository inside the incident change window",
		})
	}
	return candidates
}

// distinctRunCommits returns the sorted distinct non-blank commit SHAs
// across runs and whether any run carries no commit at all. A blank run may
// have built anything, so a shared commit is only promotable when hasBlank
// is false.
func distinctRunCommits(runs []incidentRepositoryCICDRun) (commits []string, hasBlank bool) {
	seen := map[string]struct{}{}
	for _, run := range runs {
		sha := strings.TrimSpace(run.CommitSHA)
		if sha == "" {
			hasBlank = true
			continue
		}
		if _, ok := seen[sha]; ok {
			continue
		}
		seen[sha] = struct{}{}
		commits = append(commits, sha)
	}
	sort.Strings(commits)
	return commits, hasBlank
}

func incidentWindowText(since, until time.Time) string {
	format := func(t time.Time) string {
		if t.IsZero() {
			return "open"
		}
		return t.UTC().Format(time.RFC3339)
	}
	return "[" + format(since) + ", " + format(until) + "]"
}
