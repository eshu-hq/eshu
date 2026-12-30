// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

const (
	deltaPatchScope      = "ci://github-actions/acme/api"
	deltaPatchPriorGen   = "generation-1"
	deltaPatchCurrentGen = "generation-2"
)

var deltaPatchObserved = time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC)

// recordingSupplyWriter captures the CI/CD read model writes the real
// supplyreadmodel.Projector hands its store.
type recordingSupplyWriter struct {
	cicd []pgsupply.CICDWrite
}

func (w *recordingSupplyWriter) ReplaceSBOMComponents(context.Context, pgsupply.SBOMComponentWrite) (pgsupply.WriteResult, error) {
	return pgsupply.WriteResult{}, nil
}

func (w *recordingSupplyWriter) UpsertScanningAlerts(context.Context, pgsupply.ScanningAlertWrite) (pgsupply.WriteResult, error) {
	return pgsupply.WriteResult{}, nil
}

func (w *recordingSupplyWriter) PurgeRetiredScopeScanningAlerts(context.Context, string, string, string) (pgsupply.WriteResult, error) {
	return pgsupply.WriteResult{}, nil
}

func (w *recordingSupplyWriter) UpsertCICD(_ context.Context, write pgsupply.CICDWrite) (pgsupply.WriteResult, error) {
	w.cicd = append(w.cicd, write)
	return pgsupply.WriteResult{}, nil
}

// inGeneration stamps a fixture with the identity and fence a stored fact
// carries, so the read model projector treats it as that generation's fact.
func inGeneration(env facts.Envelope, generationID, stableKey string, token int64) facts.Envelope {
	env.ScopeID = deltaPatchScope
	env.GenerationID = generationID
	env.StableFactKey = stableKey
	env.FencingToken = token
	env.ObservedAt = deltaPatchObserved.Add(time.Duration(token) * time.Minute)
	return env
}

func deltaPatchPriorSnapshot() []facts.Envelope {
	return []facts.Envelope{
		inGeneration(ciRunFact("run-a", "github_actions", "repo-api", "abc123"), deltaPatchPriorGen, "run:run-a", 1),
		inGeneration(ciRunFact("run-b", "github_actions", "repo-api", "def456"), deltaPatchPriorGen, "run:run-b", 1),
		inGeneration(ciEnvironmentFact("env-a-1", "run-a", "dev"), deltaPatchPriorGen, "env:run-a", 1),
	}
}

func deltaPatchIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-delta", ScopeID: deltaPatchScope, GenerationID: deltaPatchCurrentGen,
		SourceSystem: "ci_cd_run", Domain: reducercontract.DomainCICDRunCorrelation, Cause: "ci/cd run-scoped evidence observed",
	}
}

// deltaPatchHandler wires the real Postgres correlation writer over a fake
// transaction, so the completion verdict and changed keys are the ones the
// production write computes, and the real read model projector.
func deltaPatchHandler(current []facts.Envelope) (CICDRunCorrelationHandler, *crossGenerationCICDRunFactLoader, *recordingSupplyWriter) {
	loader := &crossGenerationCICDRunFactLoader{currentFacts: current, historicalRunFacts: deltaPatchPriorSnapshot()}
	store := &verdictDB{}
	supplyWriter := &recordingSupplyWriter{}
	return CICDRunCorrelationHandler{
		FactLoader:         loader,
		Writer:             PostgresCICDRunCorrelationWriter{DB: store, Beginner: store},
		ReadModelProjector: supplyreadmodel.NewProjector(supplyWriter, nil),
	}, loader, supplyWriter
}

func requireBoundedCompletion(t *testing.T, result reducercontract.Result) {
	t.Helper()
	if result.CrossScopeChangedKeys == nil {
		t.Fatal("CrossScopeChangedKeys = nil, want the bounded key diff of the rebuilt rows")
	}
	if result.CrossScopeChangedKeys.Unbounded {
		t.Fatal("CrossScopeChangedKeys.Unbounded = true, want a bounded fan-out: the delta rebuilt the prior runs")
	}
}

// TestCICDRunCorrelationHandlerDeploymentOnlyDeltaRebuildsPriorRuns proves a
// generation carrying only a ci.deployment_event rebuilds the prior
// generation's runs instead of writing an empty correlation set: an empty
// write fails the completion verdict open to an unbounded cross-scope fan-out
// and, once the delta generation is active, hides every prior correlation.
func TestCICDRunCorrelationHandlerDeploymentOnlyDeltaRebuildsPriorRuns(t *testing.T) {
	t.Parallel()

	deployment := inGeneration(facts.Envelope{
		FactID: "deploy-1", FactKind: facts.CICDDeploymentEventFactKind,
		Payload: map[string]any{
			"provider": "github_actions", "deployment_id": "deployment-1", "environment": "production",
			"sha": "abc123", "state": "success", "repository_id": "repo-api",
		},
	}, deltaPatchCurrentGen, "deploy:deployment-1", 2)
	handler, loader, supplyWriter := deltaPatchHandler([]facts.Envelope{deployment})

	result, err := handler.Handle(context.Background(), deltaPatchIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.historicalCalls != 1 {
		t.Fatalf("historical snapshot loads = %d, want 1 for a deployment-only delta", loader.historicalCalls)
	}
	requireBoundedCompletion(t, result)

	recorder := &recordingCICDRunCorrelationWriter{}
	recording := handler
	recording.Writer = recorder
	if _, err := recording.Handle(context.Background(), deltaPatchIntent()); err != nil {
		t.Fatalf("Handle() with recording writer error = %v, want nil", err)
	}
	decisions := decisionsByRun(recorder.write.Decisions)
	if len(decisions) != 2 {
		t.Fatalf("decisions = %+v, want both prior runs preserved", recorder.write.Decisions)
	}
	if got := decisions["run-a"]; got.Environment != "prod" || got.EnvironmentEvidence != "deploy_event" {
		t.Fatalf("run-a decision = %+v, want the delta's deployment event environment", got)
	}

	if len(supplyWriter.cicd) == 0 {
		t.Fatal("read model writes = 0, want the deployment projected")
	}
	write := supplyWriter.cicd[0]
	if len(write.Deployments) != 1 || write.Deployments[0].DeploymentID != "deployment-1" {
		t.Fatalf("deployments = %+v, want deployment-1 projected to cicd_deployments_current", write.Deployments)
	}
	if len(write.Runs) != 0 {
		t.Fatalf("runs = %+v, want no run rewrite for a deployment-only delta", write.Runs)
	}
}

// TestCICDRunCorrelationHandlerEnvironmentOnlyDeltaRebuildsPriorRuns proves a
// generation carrying only a ci.environment_observation rebuilds the prior
// runs and updates cicd_runs_current.environment for the observed run, with
// the delta's observation superseding the retained one of the same stable key.
func TestCICDRunCorrelationHandlerEnvironmentOnlyDeltaRebuildsPriorRuns(t *testing.T) {
	t.Parallel()

	observation := inGeneration(ciEnvironmentFact("env-a-2", "run-a", "qa"), deltaPatchCurrentGen, "env:run-a", 2)
	handler, loader, supplyWriter := deltaPatchHandler([]facts.Envelope{observation})

	result, err := handler.Handle(context.Background(), deltaPatchIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.historicalCalls != 1 {
		t.Fatalf("historical snapshot loads = %d, want 1 for an environment-only delta", loader.historicalCalls)
	}
	requireBoundedCompletion(t, result)

	recorder := &recordingCICDRunCorrelationWriter{}
	recording := handler
	recording.Writer = recorder
	if _, err := recording.Handle(context.Background(), deltaPatchIntent()); err != nil {
		t.Fatalf("Handle() with recording writer error = %v, want nil", err)
	}
	decisions := decisionsByRun(recorder.write.Decisions)
	if len(decisions) != 2 {
		t.Fatalf("decisions = %+v, want both prior runs preserved", recorder.write.Decisions)
	}
	if got := decisions["run-a"].Environment; got != "qa" {
		t.Fatalf("run-a environment = %q, want qa from the delta observation", got)
	}

	if len(supplyWriter.cicd) == 0 {
		t.Fatal("read model writes = 0, want cicd_runs_current.environment updated")
	}
	runs := map[string]pgsupply.CICDRun{}
	for _, run := range supplyWriter.cicd[0].Runs {
		runs[run.RunID] = run
	}
	runA, ok := runs["run-a"]
	if !ok {
		t.Fatalf("runs = %+v, want run-a re-projected", supplyWriter.cicd[0].Runs)
	}
	if runA.Environment != "qa" {
		t.Fatalf("run-a environment = %q, want qa (the delta supersedes the retained dev observation)", runA.Environment)
	}
	if runA.Token != 1 || runA.FactID != "ci.run:run-a" {
		t.Fatalf("run-a fence/fact = %d/%q, want the retained run fact's fence and id", runA.Token, runA.FactID)
	}
}

// TestCICDRunCorrelationHandlerNonPatchRunLessGenerationSkipsHistoricalLoad
// proves a run-less generation carrying only non-patch facts (such as ci.job)
// does not trigger the historical snapshot rebuild.
func TestCICDRunCorrelationHandlerNonPatchRunLessGenerationSkipsHistoricalLoad(t *testing.T) {
	t.Parallel()

	job := inGeneration(facts.Envelope{
		FactID: "job-1", FactKind: facts.CICDJobFactKind,
		Payload: map[string]any{"provider": "github_actions", "run_id": "run-a", "job_id": "job-1"},
	}, deltaPatchCurrentGen, "job:job-1", 2)
	if hasCICDPatchFactKind(nil) {
		t.Fatal("hasCICDPatchFactKind(nil) = true, want false")
	}
	if hasCICDPatchFactKind([]facts.Envelope{job}) {
		t.Fatal("hasCICDPatchFactKind([ci.job]) = true, want false")
	}

	handler, loader, _ := deltaPatchHandler([]facts.Envelope{job})
	loaded, isPatch, err := handler.loadCICDRunCorrelationPatchFacts(context.Background(), deltaPatchIntent(), []facts.Envelope{job})
	if err != nil {
		t.Fatalf("loadCICDRunCorrelationPatchFacts() error = %v, want nil", err)
	}
	if isPatch {
		t.Fatal("isPatch = true, want false for a ci.job-only generation")
	}
	if loader.historicalCalls != 0 {
		t.Fatalf("historical snapshot loads = %d, want 0 for a non-patch generation", loader.historicalCalls)
	}
	if len(loaded) != 1 || loaded[0].FactID != "job-1" {
		t.Fatalf("loaded = %+v, want only current job fact", loaded)
	}
}

// TestCICDRunCorrelationHandlerRunLessDeltaRetainsHistoricalLogURLDeployment
// is the #13512/#13543 delta-patch regression: a historical deployment
// event whose sha matches no selected run but whose log_url names one
// must survive the run-less delta rebuild. Before the log_url retention
// arm in ListCICDRunFactsForScopePatch, latest_deployment_facts kept only
// sha-matched rows, so the rebuilt correlation silently reverted the
// run's environment to unknown. The SQL arm itself is pinned in
// storage/postgres (TestListCICDRunFactsRetainsLogURLMatchedDeployments);
// this test pins that the retained row still correlates end to end.
func TestCICDRunCorrelationHandlerRunLessDeltaRetainsHistoricalLogURLDeployment(t *testing.T) {
	t.Parallel()

	historicalDeployment := inGeneration(facts.Envelope{
		FactID: "deploy-historical", FactKind: facts.CICDDeploymentEventFactKind,
		Payload: map[string]any{
			"provider": "github_actions", "deployment_id": "deployment-historical", "environment": "production",
			"sha": "zzz999", "state": "success", "repository_id": "repo-api",
			"log_url": "https://github.com/acme/api/actions/runs/777/job/42",
		},
	}, deltaPatchPriorGen, "deploy:deployment-historical", 1)
	prior := []facts.Envelope{
		inGeneration(ciRunFact("777", "github_actions", "repo-api", "abc123"), deltaPatchPriorGen, "run:777", 1),
		historicalDeployment,
	}
	observation := inGeneration(ciEnvironmentFact("env-777-2", "777", "dev"), deltaPatchCurrentGen, "env:777", 2)
	loader := &crossGenerationCICDRunFactLoader{currentFacts: []facts.Envelope{observation}, historicalRunFacts: prior}
	store := &verdictDB{}
	handler := CICDRunCorrelationHandler{
		FactLoader: loader,
		Writer:     PostgresCICDRunCorrelationWriter{DB: store, Beginner: store},
	}
	result, err := handler.Handle(context.Background(), deltaPatchIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.historicalCalls != 1 {
		t.Fatalf("historical snapshot loads = %d, want 1 for a run-less delta", loader.historicalCalls)
	}
	requireBoundedCompletion(t, result)

	recorder := &recordingCICDRunCorrelationWriter{}
	recording := handler
	recording.Writer = recorder
	if _, err := recording.Handle(context.Background(), deltaPatchIntent()); err != nil {
		t.Fatalf("Handle() with recording writer error = %v, want nil", err)
	}
	decisions := decisionsByRun(recorder.write.Decisions)
	got, ok := decisions["777"]
	if !ok {
		t.Fatalf("decisions = %+v, want run 777 preserved", recorder.write.Decisions)
	}
	if got.Environment != "prod" || got.EnvironmentEvidence != "deploy_event" {
		t.Fatalf("run 777 decision = %+v, want prod via the historical log_url-matched deployment event, not a revert to unknown/declared", got)
	}
}

func decisionsByRun(decisions []CICDRunCorrelationDecision) map[string]CICDRunCorrelationDecision {
	out := make(map[string]CICDRunCorrelationDecision, len(decisions))
	for _, decision := range decisions {
		out[decision.RunID] = decision
	}
	return out
}
