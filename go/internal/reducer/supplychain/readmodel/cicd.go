// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// CICDRequest is one scope generation's CI/CD facts to project.
type CICDRequest struct {
	ScopeID      string
	GenerationID string
	// Envelopes are the handler's loaded facts. Only ci.run,
	// ci.deployment_event, and ci.environment_observation facts of this
	// scope generation are projected.
	Envelopes []facts.Envelope
	// PatchSnapshot is the scope's rebuilt latest-live run snapshot when the
	// generation is a run-less delta (#5770, #12257): the retained runs and
	// their evidence plus this generation's live facts, with superseded and
	// tombstoned evidence already removed. Nil for a normal generation. When
	// the delta carries ci.environment_observation facts, ProjectCICD
	// re-projects every retained run with its environment recomputed from
	// the snapshot, so an environment-only delta updates
	// cicd_runs_current.environment. Each re-projected row keeps its run
	// fact's fence, so the write converges with the stored row under the
	// fencing guard and never outranks a newer run fact.
	PatchSnapshot []facts.Envelope
}

// CICDFactKinds are the kinds ProjectCICD reads.
func CICDFactKinds() []string {
	return []string{facts.CICDRunFactKind, facts.CICDDeploymentEventFactKind, facts.CICDEnvironmentObservationFactKind}
}

// defaultRunAttempt matches the ci_cd_run_correlation identity: an absent
// run_attempt is the first attempt.
func defaultRunAttempt(attempt *string) string {
	if v := deref(attempt); v != "" {
		return v
	}
	return "1"
}

func runIdentity(provider, runID, attempt string) string {
	return provider + "\x00" + runID + "\x00" + attempt
}

// ProjectCICD upserts the generation's runs and deployments, and deletes on
// tombstones, into cicd_runs_current and cicd_deployments_current. A run's
// environment is the lexically first environment its
// ci.environment_observation facts in this generation name; for a delta
// generation that observes environments, it is the lexically first the
// rebuilt PatchSnapshot names, and the snapshot's retained runs are
// re-projected with it.
func (p *Projector) ProjectCICD(ctx context.Context, req CICDRequest) (Result, error) {
	if err := p.requireWriter("cicd"); err != nil {
		return Result{}, err
	}
	start := p.now()
	var result Result
	write := pgsupply.CICDWrite{ScopeID: req.ScopeID, GenerationID: req.GenerationID}
	environments := map[string][]string{}
	envelopes := ownEnvelopes(req.Envelopes, req.ScopeID, req.GenerationID, CICDFactKinds()...)
	environmentSource := envelopes
	if retained := retainedPatchRuns(req, envelopes); retained != nil {
		environmentSource = scopeEnvelopes(req.PatchSnapshot, req.ScopeID, facts.CICDEnvironmentObservationFactKind)
		envelopes = append(envelopes, retained...)
	}
	for _, env := range environmentSource {
		if env.FactKind != facts.CICDEnvironmentObservationFactKind || env.IsTombstone {
			continue
		}
		obs, err := schemadecode.DecodeCICDEnvironmentObservation(env)
		if err != nil {
			if err := result.quarantine(pgsupply.TableCICDRuns, env, err); err != nil {
				return Result{}, err
			}
			continue
		}
		if name := deref(obs.Environment); name != "" {
			key := runIdentity(firstNonBlank(obs.Provider), firstNonBlank(obs.RunID), defaultRunAttempt(obs.RunAttempt))
			environments[key] = append(environments[key], name)
		}
	}
	for _, env := range envelopes {
		var err error
		switch env.FactKind {
		case facts.CICDRunFactKind:
			err = appendRun(&write, env, environments)
			if err != nil {
				err = result.quarantine(pgsupply.TableCICDRuns, env, err)
			}
		case facts.CICDDeploymentEventFactKind:
			err = appendDeployment(&write, env)
			if err != nil {
				err = result.quarantine(pgsupply.TableCICDDeployments, env, err)
			}
		}
		if err != nil {
			return Result{}, err
		}
	}
	result.Built = len(write.Runs) + len(write.RunDeletions) + len(write.Deployments) + len(write.DeploymentDeletions)
	if result.Built == 0 {
		p.record(ctx, "cicd", req.ScopeID, req.GenerationID, []string{pgsupply.TableCICDRuns, pgsupply.TableCICDDeployments}, result, p.now().Sub(start))
		return result, nil
	}
	written, err := p.Writer.UpsertCICD(ctx, write)
	if err != nil {
		return Result{}, err
	}
	result.WriteResult = written
	p.record(ctx, "cicd", req.ScopeID, req.GenerationID, []string{pgsupply.TableCICDRuns, pgsupply.TableCICDDeployments}, result, p.now().Sub(start))
	return result, nil
}

// retainedPatchRuns returns the snapshot's ci.run facts from other
// generations when req is a delta generation that carries
// ci.environment_observation facts, or nil. A deployment-only delta changes
// no run column, so it re-projects nothing.
func retainedPatchRuns(req CICDRequest, own []facts.Envelope) []facts.Envelope {
	if req.PatchSnapshot == nil {
		return nil
	}
	observesEnvironment := false
	for _, env := range own {
		if env.FactKind == facts.CICDEnvironmentObservationFactKind {
			observesEnvironment = true
			break
		}
	}
	if !observesEnvironment {
		return nil
	}
	retained := []facts.Envelope{}
	for _, env := range scopeEnvelopes(req.PatchSnapshot, req.ScopeID, facts.CICDRunFactKind) {
		if env.GenerationID != req.GenerationID && !env.IsTombstone {
			retained = append(retained, env)
		}
	}
	return retained
}

// scopeEnvelopes keeps the envelopes of kind that belong to scopeID, from
// any generation.
func scopeEnvelopes(envelopes []facts.Envelope, scopeID, kind string) []facts.Envelope {
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, env := range envelopes {
		if env.ScopeID == scopeID && env.FactKind == kind {
			out = append(out, env)
		}
	}
	return out
}

func appendRun(write *pgsupply.CICDWrite, env facts.Envelope, environments map[string][]string) error {
	run, err := schemadecode.DecodeCICDRun(env)
	if err != nil {
		return err
	}
	provider, runID := firstNonBlank(run.Provider), firstNonBlank(run.RunID)
	if provider == "" {
		return factdecode.BlankIdentityError(env.FactKind, "provider")
	}
	if runID == "" {
		return factdecode.BlankIdentityError(env.FactKind, "run_id")
	}
	attempt := defaultRunAttempt(run.RunAttempt)
	if env.IsTombstone {
		write.RunDeletions = append(write.RunDeletions, pgsupply.CICDRunDeletion{
			Fence: fenceOf(env), Provider: provider, RunID: runID, RunAttempt: attempt,
		})
		return nil
	}
	startedAt, err := parseOptionalTime(env.FactKind, "started_at", run.StartedAt)
	if err != nil {
		return err
	}
	updatedAt, err := parseOptionalTime(env.FactKind, "updated_at", run.UpdatedAt)
	if err != nil {
		return err
	}
	envs := environments[runIdentity(provider, runID, attempt)]
	sort.Strings(envs)
	environment := ""
	if len(envs) > 0 {
		environment = envs[0]
	}
	write.Runs = append(write.Runs, pgsupply.CICDRun{
		Fence: fenceOf(env), Provider: provider, RunID: runID, RunAttempt: attempt, FactID: env.FactID,
		RunNumber: deref(run.RunNumber), RepositoryID: deref(run.RepositoryID),
		ProviderRepositoryID: deref(run.ProviderRepositoryID), WorkflowName: deref(run.WorkflowName),
		WorkflowID: deref(run.WorkflowID), WorkflowPath: deref(run.WorkflowPath), Event: deref(run.Event),
		Status: deref(run.Status), Result: deref(run.Result), Branch: deref(run.Branch),
		CommitSHA: deref(run.CommitSHA), Environment: environment, Actor: deref(run.Actor),
		TriggeringActor: deref(run.TriggeringActor), URL: deref(run.URL),
		StartedAt: startedAt, ProviderUpdatedAt: updatedAt,
	})
	return nil
}

func appendDeployment(write *pgsupply.CICDWrite, env facts.Envelope) error {
	event, err := schemadecode.DecodeCICDDeploymentEvent(env)
	if err != nil {
		return err
	}
	provider, deploymentID := firstNonBlank(event.Provider), firstNonBlank(event.DeploymentID)
	if provider == "" {
		return factdecode.BlankIdentityError(env.FactKind, "provider")
	}
	if deploymentID == "" {
		return factdecode.BlankIdentityError(env.FactKind, "deployment_id")
	}
	if env.IsTombstone {
		write.DeploymentDeletions = append(write.DeploymentDeletions, pgsupply.CICDDeploymentDeletion{
			Fence: fenceOf(env), Provider: provider, DeploymentID: deploymentID,
		})
		return nil
	}
	createdAt, err := parseOptionalTime(env.FactKind, "created_at", event.CreatedAt)
	if err != nil {
		return err
	}
	updatedAt, err := parseOptionalTime(env.FactKind, "updated_at", event.UpdatedAt)
	if err != nil {
		return err
	}
	write.Deployments = append(write.Deployments, pgsupply.CICDDeployment{
		Fence: fenceOf(env), Provider: provider, DeploymentID: deploymentID, FactID: env.FactID,
		RepositoryID: deref(event.RepositoryID), Environment: firstNonBlank(event.Environment),
		OriginalEnvironment: deref(event.OriginalEnvironment), CommitSHA: firstNonBlank(event.SHA),
		Branch: deref(event.Ref), Task: deref(event.Task), Status: deref(event.State),
		StatusID: deref(event.StatusID), ProductionEnvironment: event.ProductionEnvironment,
		TransientEnvironment: event.TransientEnvironment, EnvironmentURL: deref(event.EnvironmentURL),
		LogURL: deref(event.LogURL), ProviderCreatedAt: createdAt, ProviderUpdatedAt: updatedAt,
	})
	return nil
}
