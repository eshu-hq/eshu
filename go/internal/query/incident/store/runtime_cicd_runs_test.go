// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// argRecordingQueryer serves scripted rows like cov8ScriptQueryer and records
// each query's text and bound arguments.
type argRecordingQueryer struct {
	steps   []cov8Step
	queries []string
	args    [][]any
}

func (q *argRecordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if len(q.steps) == 0 {
		return &cov8Rows{}, nil
	}
	step := q.steps[0]
	q.steps = q.steps[1:]
	if step.err != nil {
		return nil, step.err
	}
	return &cov8Rows{rows: step.rows}, nil
}

func (q *argRecordingQueryer) QueryRowContext(context.Context, string, ...any) db.Row { return nil }

func repositoryRunRow(runID, commit string, started time.Time) []any {
	return []any{
		"scope-ci", "github_actions", runID, "1", "fact-" + runID,
		"repository:r_lambda", "deploy-prod", ".github/workflows/deploy-prod.yml", "push", "completed",
		"success", "main", commit, "prod", "https://github.com/org/repo/actions/runs/" + runID,
		started,
	}
}

func zipLambdaIncident() model.IncidentContextIncident {
	incident := model.IncidentContextIncident{
		CreatedAt: "2026-06-01T12:00:00Z",
		UpdatedAt: "2026-06-01T13:00:00Z",
	}
	incident.Service.URL = "https://pagerduty.example/services/P1"
	return incident
}

func TestIncidentRuntimeNonContainerRepoSurfacesDerivedCICDRun(t *testing.T) {
	t.Parallel()

	queryer := &argRecordingQueryer{steps: []cov8Step{
		{rows: [][]any{cov8FactRowValues("fact-link", map[string]any{
			"entity_ref": "component:acme-user-migration-lambda", "provider": "backstage", "url": "https://pagerduty.example/services/P1",
		})}},
		{rows: [][]any{repositoryRunRow("901", "abc123", time.Date(2026, 6, 1, 11, 30, 0, 0, time.UTC))}},
	}}
	store := NewStoreWithReadStore(queryer).
		WithCatalog(cov8CatalogStore{rows: []querycontract.ServiceCatalogCorrelationRow{{
			CorrelationID: "corr-1", Provider: "backstage", EntityRef: "component:acme-user-migration-lambda",
			RepositoryID: "repository:r_lambda", Outcome: "exact",
		}}}).
		WithImages(cov8ImageStore{})

	edges, err := store.readIncidentRuntimeEvidence(context.Background(), model.IncidentContextFilter{}, zipLambdaIncident())
	if err != nil {
		t.Fatalf("readIncidentRuntimeEvidence() error = %v", err)
	}
	build := edgeForSlot(edges, model.IncidentSlotBuildDeploy)
	if build == nil || build.TruthLabel != model.IncidentTruthDerived ||
		build.Value["run_id"] != "901" || build.Value["correlation_kind"] != "repository_cicd_run_window" ||
		build.Value["workflow_path"] != ".github/workflows/deploy-prod.yml" {
		t.Fatalf("build_deploy edge = %+v, want derived run 901", build)
	}
	if len(build.Evidence) != 1 || build.Evidence[0].Kind != "cicd_runs_current" || build.Evidence[0].FactID != "fact-901" {
		t.Fatalf("build_deploy evidence = %+v, want cicd_runs_current fact-901", build.Evidence)
	}
	commit := edgeForSlot(edges, model.IncidentSlotCommit)
	if commit == nil || commit.TruthLabel != model.IncidentTruthDerived || commit.Value["commit_sha"] != "abc123" {
		t.Fatalf("commit edge = %+v, want derived abc123", commit)
	}
	for _, edge := range edges {
		if edge.Slot != model.IncidentSlotDeployable && edge.TruthLabel == model.IncidentTruthExact {
			t.Fatalf("non-container edge %s claimed exact truth: %+v", edge.Slot, edge)
		}
	}

	if len(queryer.queries) != 2 || !strings.Contains(queryer.queries[1], "FROM cicd_runs_current") {
		t.Fatalf("queries = %v, want link read then cicd_runs_current read", queryer.queries)
	}
	args := queryer.args[1]
	if args[0] != "repository:r_lambda" {
		t.Fatalf("repository arg = %#v", args[0])
	}
	wantSince := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	wantUntil := time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC)
	if since, _ := args[1].(time.Time); !since.Equal(wantSince) {
		t.Fatalf("since arg = %#v, want created_at - 1h %s", args[1], wantSince)
	}
	if until, _ := args[2].(time.Time); !until.Equal(wantUntil) {
		t.Fatalf("until arg = %#v, want updated_at + 1h %s", args[2], wantUntil)
	}
	if args[3] != incidentRuntimeEvidenceLimit+1 {
		t.Fatalf("limit arg = %#v, want %d", args[3], incidentRuntimeEvidenceLimit+1)
	}
}

func TestIncidentRuntimeUnresolvedImageRowDoesNotSuppressRepositoryRuns(t *testing.T) {
	t.Parallel()

	queryer := &argRecordingQueryer{steps: []cov8Step{
		{rows: [][]any{cov8FactRowValues("fact-link", map[string]any{
			"entity_ref": "component:acme-user-migration-lambda", "provider": "backstage", "url": "https://pagerduty.example/services/P1",
		})}},
		{rows: [][]any{repositoryRunRow("901", "abc123", time.Date(2026, 6, 1, 11, 30, 0, 0, time.UTC))}},
	}}
	store := NewStoreWithReadStore(queryer).
		WithCatalog(cov8CatalogStore{rows: []querycontract.ServiceCatalogCorrelationRow{{
			CorrelationID: "corr-1", Provider: "backstage", EntityRef: "component:acme-user-migration-lambda",
			RepositoryID: "repository:r_lambda", Outcome: "exact",
		}}}).
		WithImages(cov8ImageStore{rows: []supplychain.ContainerImageIdentityRow{{
			IdentityID: "img-stale", ImageRef: "registry/stale:1", RepositoryID: "repository:r_lambda", Outcome: "unresolved",
		}}})

	edges, err := store.readIncidentRuntimeEvidence(context.Background(), model.IncidentContextFilter{}, zipLambdaIncident())
	if err != nil {
		t.Fatalf("readIncidentRuntimeEvidence() error = %v", err)
	}
	build := edgeForSlot(edges, model.IncidentSlotBuildDeploy)
	if build == nil || build.TruthLabel != model.IncidentTruthDerived || build.Value["run_id"] != "901" {
		t.Fatalf("build_deploy edge = %+v, want derived run 901 (unresolved image row must not suppress the run fallback)", build)
	}
}

func TestIncidentRuntimeContainerRepoNeverReadsRepositoryRuns(t *testing.T) {
	t.Parallel()

	queryer := &argRecordingQueryer{steps: []cov8Step{
		{rows: [][]any{cov8FactRowValues("fact-link", map[string]any{
			"entity_ref": "component:api", "provider": "backstage", "url": "https://pagerduty.example/services/P1",
		})}},
	}}
	store := NewStoreWithReadStore(queryer).
		WithCatalog(cov8CatalogStore{rows: []querycontract.ServiceCatalogCorrelationRow{{
			CorrelationID: "corr-1", Provider: "backstage", EntityRef: "component:api",
			RepositoryID: "repo-api", Outcome: "exact",
		}}}).
		WithImages(cov8ImageStore{rows: []supplychain.ContainerImageIdentityRow{{
			IdentityID: "img-1", Digest: "sha256:abc", ImageRef: "registry/api:1", RepositoryID: "repo-api", Outcome: "exact",
		}}}).
		WithCICD(cov8CICDStore{rows: []querycontract.CICDRunCorrelationRow{{
			CorrelationID: "corr-run", Provider: "github", RunID: "7", RepositoryID: "repo-api",
			CommitSHA: "def456", ArtifactDigest: "sha256:abc", Outcome: "exact",
		}}})

	edges, err := store.readIncidentRuntimeEvidence(context.Background(), model.IncidentContextFilter{}, zipLambdaIncident())
	if err != nil {
		t.Fatalf("readIncidentRuntimeEvidence() error = %v", err)
	}
	for _, query := range queryer.queries {
		if strings.Contains(query, "cicd_runs_current") {
			t.Fatalf("container path read cicd_runs_current: %s", query)
		}
	}
	build := edgeForSlot(edges, model.IncidentSlotBuildDeploy)
	if build == nil || build.TruthLabel != model.IncidentTruthExact || build.Value["run_id"] != "7" {
		t.Fatalf("build_deploy edge = %+v, want exact digest-corroborated run 7", build)
	}
}

func TestIncidentRepositoryRunsSkipOpenWindowAndEmptyGrant(t *testing.T) {
	t.Parallel()

	queryer := &argRecordingQueryer{}
	store := NewStoreWithReadStore(queryer)
	runs, err := store.readIncidentRepositoryCICDRuns(context.Background(), "repo", time.Time{}, time.Time{})
	if err != nil || len(runs.Runs) != 0 || len(queryer.queries) != 0 {
		t.Fatalf("open window: runs=%+v err=%v queries=%d, want no read", runs, err, len(queryer.queries))
	}
	since := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	runs, err = store.readIncidentRepositoryCICDRuns(scopedRuntimeContext(nil, nil), "repo", since, time.Time{})
	if err != nil || len(runs.Runs) != 0 || len(queryer.queries) != 0 {
		t.Fatalf("empty grant: runs=%+v err=%v queries=%d, want no read", runs, err, len(queryer.queries))
	}
}

func TestIncidentRepositoryRunsBindScopedGrantBeforeLimit(t *testing.T) {
	t.Parallel()

	queryer := &argRecordingQueryer{steps: []cov8Step{{rows: [][]any{
		repositoryRunRow("1", "abc", time.Date(2026, 6, 1, 11, 30, 0, 0, time.UTC)),
	}}}}
	since := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	runs, err := NewStoreWithReadStore(queryer).readIncidentRepositoryCICDRuns(
		scopedRuntimeContext([]string{"repository:r_lambda"}, []string{"scope-ci"}), "repository:r_lambda", since, time.Time{})
	if err != nil || len(runs.Runs) != 1 {
		t.Fatalf("runs=%+v err=%v, want one granted run", runs, err)
	}
	sqlText := queryer.queries[0]
	for _, want := range []string{"repository_id = ANY($5::text[])", "scope_id = ANY($6::text[])", "LIMIT $4", "started_at >= $2::timestamptz"} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("SQL missing %q:\n%s", want, sqlText)
		}
	}
	if queryer.args[0][2] != nil {
		t.Fatalf("open until bound = %#v, want NULL", queryer.args[0][2])
	}
}

func TestBuildIncidentRepositoryRunEdgesAmbiguity(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	sameCommit := incidentRepositoryCICDRuns{Since: since, Runs: []incidentRepositoryCICDRun{
		{RunID: "1", CommitSHA: "abc", FactID: "f1"},
		{RunID: "2", CommitSHA: "abc", FactID: "f2"},
	}}
	edges := buildIncidentRepositoryCICDRunEdges(sameCommit, "repo")
	if build := edgeForSlot(edges, model.IncidentSlotBuildDeploy); build == nil ||
		build.TruthLabel != model.IncidentTruthAmbiguous || len(build.Candidates) != 2 {
		t.Fatalf("build edge = %+v, want ambiguous with 2 candidates", build)
	}
	if commit := edgeForSlot(edges, model.IncidentSlotCommit); commit == nil ||
		commit.TruthLabel != model.IncidentTruthDerived || commit.Value["commit_sha"] != "abc" || len(commit.Evidence) != 2 {
		t.Fatalf("commit edge = %+v, want derived shared commit abc", commit)
	}

	differentCommits := incidentRepositoryCICDRuns{Since: since, Runs: []incidentRepositoryCICDRun{
		{RunID: "1", CommitSHA: "abc"},
		{RunID: "2", CommitSHA: "def"},
	}}
	edges = buildIncidentRepositoryCICDRunEdges(differentCommits, "repo")
	if commit := edgeForSlot(edges, model.IncidentSlotCommit); commit == nil ||
		commit.TruthLabel != model.IncidentTruthAmbiguous || len(commit.Candidates) != 2 {
		t.Fatalf("commit edge = %+v, want ambiguous across commits", commit)
	}

	if edges := buildIncidentRepositoryCICDRunEdges(incidentRepositoryCICDRuns{}, "repo"); edges != nil {
		t.Fatalf("edges = %+v, want none without runs", edges)
	}
}

func TestBuildIncidentRepositoryRunEdgesMixedBlankCommitStaysAmbiguous(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	mixed := incidentRepositoryCICDRuns{Since: since, Runs: []incidentRepositoryCICDRun{
		{RunID: "1", CommitSHA: "", FactID: "f1"},
		{RunID: "2", CommitSHA: "abc", FactID: "f2"},
		{RunID: "3", CommitSHA: "abc", FactID: "f3"},
	}}
	edges := buildIncidentRepositoryCICDRunEdges(mixed, "repo")
	commit := edgeForSlot(edges, model.IncidentSlotCommit)
	if commit == nil || commit.TruthLabel != model.IncidentTruthAmbiguous {
		t.Fatalf("commit edge = %+v, want ambiguous: a run with no commit_sha may have built anything", commit)
	}
	if commit.Value["commit_sha"] != "" {
		t.Fatalf("ambiguous commit edge projected a commit: %+v", commit)
	}
}

func TestBuildIncidentRepositoryRunEdgesSharedCommitOmitsRunID(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	shared := incidentRepositoryCICDRuns{Since: since, Runs: []incidentRepositoryCICDRun{
		{RunID: "2", CommitSHA: "abc", FactID: "f2", Provider: "github"},
		{RunID: "1", CommitSHA: "abc", FactID: "f1", Provider: "github"},
	}}
	edges := buildIncidentRepositoryCICDRunEdges(shared, "repo")
	commit := edgeForSlot(edges, model.IncidentSlotCommit)
	if commit == nil || commit.TruthLabel != model.IncidentTruthDerived || commit.Value["commit_sha"] != "abc" {
		t.Fatalf("commit edge = %+v, want derived shared commit abc", commit)
	}
	if _, ok := commit.Value["run_id"]; ok {
		t.Fatalf("shared commit edge named one run_id: %+v, want run_id omitted", commit.Value)
	}
}

func edgeForSlot(edges []model.IncidentContextEvidenceEdge, slot model.IncidentEvidenceSlot) *model.IncidentContextEvidenceEdge {
	for i := range edges {
		if edges[i].Slot == slot {
			return &edges[i]
		}
	}
	return nil
}
