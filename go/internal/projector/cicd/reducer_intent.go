// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// triggerFactKinds are the kinds that enqueue the domain, in anchor order.
var triggerFactKinds = []string{
	facts.CICDRunFactKind,
	facts.CICDArtifactFactKind,
	facts.CICDDeploymentEventFactKind,
	facts.CICDEnvironmentObservationFactKind,
}

// BuildReducerIntent enqueues one ci_cd_run_correlation
// reducer intent per scope generation that observed a CI/CD run, artifact,
// deployment event, or environment observation.
//
// #5710: CICDRunCorrelationHandler has been registered and wired in
// cmd/reducer/main.go since the domain was added, but no builder here ever
// emitted Domain=ci_cd_run_correlation, so the handler was unreachable in
// production and list_ci_cd_run_correlations always returned zero outside
// unit tests and Ifá replay. This builder closes that gap.
//
// The trigger fires on ci.run, ci.artifact, ci.deployment_event, and
// ci.environment_observation, anchored on the first present in that order.
// A run anchors a normal authoritative snapshot. An artifact without a
// co-located run is a domain patch: the handler rebuilds the complete bounded
// latest-live run snapshot from retained source evidence, applies the current
// artifact control rows, and writes the result into the artifact generation.
// This keeps unaffected runs visible under the active-generation read fence
// even if queue supersession prevented the preceding reducer work item from
// publishing (#5770).
//
// #12257: a generation carrying only deployment events or environment
// observations also triggers the intent. The handler treats it as a run-less
// delta and rebuilds the prior run snapshot exactly as it does for an
// artifact-only generation, so prior correlations survive the delta's
// activation, and its read model projector writes cicd_deployments_current
// and the run environment column from it; before #12257 those facts were
// loaded only when a run or artifact co-arrived, so a deployment-only
// generation never reached the reducer. ci.workflow_image_evidence, ci.trigger_edge, and
// ci.step stay load-only: they feed no read model and cannot establish a
// patch contract.
//
// The correlation also reads reducer_container_image_identity rows across
// scopes (the CI scope's run/artifact evidence joins against the OCI/cloud
// scope's identity decision — see
// go/internal/reducer/engine/cross/scope/dependencies.go's
// crossscope.dependencyCatalog). That cross-scope read races the identity
// generation's activation exactly the way #5423 documented for
// container_image_identity's own OCI-manifest join.
// go/cmd/bootstrap-index/bootstrap_pipeline.go's maintenance-pass reopen
// lists ci_cd_run_correlation alongside container_image_identity as a
// best-effort, idempotent re-attempt — it does NOT guarantee the identity
// row commits before the correlation's reopened intent runs (reopening
// marks rows pending; there is no drain barrier between domains in the same
// reopen call), so the outcome ci_cd_run_correlation lands on after a
// reopen is not deterministic. minimum_results:1 on list_ci_cd_run_correlations
// does not depend on this: the domain writes a durable decision fact for
// every outcome (exact/derived/ambiguous/unresolved/rejected), so a row
// exists from the very first, non-reopened execution regardless.
func BuildReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	var (
		envelope facts.Envelope
		ok       bool
	)
	for _, kind := range triggerFactKinds {
		if envelope, ok = lookup.FirstOfKind(kind); ok {
			break
		}
	}
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainCICDRunCorrelation,
		EntityKey:    "ci_cd_run_correlation:" + scopeID,
		Reason:       "ci/cd run-scoped evidence observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}
