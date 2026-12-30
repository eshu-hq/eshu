// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/retract"
)

// workloadMaterializationRepoReadinessKey forwards to
// [gpphase.WorkloadMaterializationRepoReadinessKey].
func workloadMaterializationRepoReadinessKey(scopeID, repoID, generationID string) readiness.PhaseKey {
	return readiness.WorkloadMaterializationRepoReadinessKey(scopeID, repoID, generationID)
}

// repoReadinessPhaseStates builds one workload-materialization phase-state row
// per distinct repo, keyed by the deterministic per-repo readiness key (#2891)
// so the symbol→runtime shared-projection domains (handles_route, runs_in) can
// find it across the code/workload source-run boundary. It is ADDITIVE: the
// handler still publishes its per-EntityKey workload phase rows for the other
// consumers that depend on them. Blank repo ids are skipped; a zero observedAt
// defers to the wall clock.
func repoReadinessPhaseStates(
	scopeID, generationID string,
	repoIDs []string,
	observedAt time.Time,
) []readiness.PhaseState {
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	observedAt = observedAt.UTC()

	states := make([]readiness.PhaseState, 0, len(repoIDs))
	for _, repoID := range repoIDs {
		key := workloadMaterializationRepoReadinessKey(scopeID, repoID, generationID)
		if err := key.Validate(); err != nil {
			continue
		}
		states = append(states, readiness.PhaseState{
			Key:         key,
			Phase:       readiness.PhaseWorkloadMaterialization,
			CommittedAt: observedAt,
			UpdatedAt:   observedAt,
		})
	}
	return states
}

// repoReadinessPresenceKeyspaces are the symbol→runtime presence keyspaces whose
// stale rows must be cleared before a repo's workload-materialization phase gate
// is opened: the (repo_id, path) endpoint presence the handles_route gate reads,
// and the repo→workload presence the runs_in gate reads.
var repoReadinessPresenceKeyspaces = []readiness.Keyspace{
	readiness.KeyspaceAPIEndpointRepoPath,
	readiness.KeyspaceRepoWorkloadPresence,
}

// publishRepoReadinessPhases publishes the repo-keyed workload-materialization
// phase rows for the given repos through the existing phase publisher (#2891).
// A nil publisher or empty repo set is a no-op. It builds the rows directly with
// the deterministic per-repo key rather than routing through
// gpphase.StateForIntentValue, which would overwrite the acceptance unit
// with the workload intent's basename-prefixed EntityKey and re-introduce the
// key mismatch this fix removes.
// Before opening the gate it RETRACTS each repo's stale (other-generation)
// presence in both symbol→runtime keyspaces (#2891 review). Publishing the
// readiness phase lets handles_route/runs_in pass the phase gate and reach the
// presence second-gate; if a prior generation's (repo_id, path) endpoint or
// repo→workload presence still lingered — e.g. a generation with no workload
// candidates, or a repo whose endpoints/workloads disappeared, where the per-row
// presence publish is a no-op and never runs its own retract — the presence gate
// would see that stale target as present and project a HANDLES_ROUTE / RUNS_IN
// edge to a node this generation did not materialize, instead of terminalizing
// the absent target. RetractStaleRepoGenerations deletes only OTHER generations'
// rows, so this never removes presence this generation just published. A nil
// presence writer (gate off) skips the retract.
func publishRepoReadinessPhases(
	ctx context.Context,
	publisher readiness.PhasePublisher,
	presenceWriter readiness.EndpointPresenceWriter,
	scopeID, generationID string,
	repoIDs []string,
	observedAt time.Time,
) error {
	return publishRepoReadinessPhasesWithRepair(ctx, publisher, nil, presenceWriter, scopeID, generationID, repoIDs, observedAt)
}

func publishRepoDependencyReadinessFenceWithRepair(
	ctx context.Context,
	publisher readiness.PhasePublisher,
	repairQueue readiness.PhaseRepairQueue,
	intent reducercontract.Intent,
	observedAt time.Time,
) error {
	if publisher == nil {
		return nil
	}
	fence, _ := intent.Payload[dependency.RepoDependencyReadinessFencePayloadKey].(string)
	repoID, _ := intent.Payload[dependency.RepoDependencyReadinessRepoIDPayloadKey].(string)
	fence = strings.TrimSpace(fence)
	repoID = strings.TrimSpace(repoID)
	if fence == "" || repoID == "" {
		return nil
	}
	key := workloadMaterializationRepoReadinessKey(intent.ScopeID, repoID, intent.GenerationID)
	key.SourceRunID = dependency.RepoDependencyReadinessFenceSourceRunID(fence)
	if err := key.Validate(); err != nil {
		return fmt.Errorf("build repo dependency workload readiness fence: %w", err)
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	state := readiness.PhaseState{
		Key:         key,
		Phase:       readiness.PhaseWorkloadMaterialization,
		CommittedAt: observedAt.UTC(),
		UpdatedAt:   observedAt.UTC(),
	}
	if err := readiness.PublishPhaseStatesWithRepair(ctx, publisher, repairQueue, []readiness.PhaseState{state}); err != nil {
		return fmt.Errorf("publish repo dependency workload readiness fence: %w", err)
	}
	return nil
}

func enqueueRepoReadinessPhaseRepairs(
	ctx context.Context,
	repairQueue readiness.PhaseRepairQueue,
	presenceWriter readiness.EndpointPresenceWriter,
	scopeID, generationID string,
	repoIDs []string,
	observedAt time.Time,
	cause error,
) error {
	if repairQueue == nil || len(repoIDs) == 0 {
		return nil
	}
	if err := retractStaleRepoReadinessPresence(ctx, presenceWriter, scopeID, generationID, repoIDs); err != nil {
		return err
	}
	states := repoReadinessPhaseStates(scopeID, generationID, repoIDs, observedAt)
	if len(states) == 0 {
		return nil
	}
	reason := ""
	if cause != nil {
		reason = cause.Error()
	}
	repairs := readiness.PhaseRepairsFromStates(states, reason, time.Now().UTC())
	if err := repairQueue.Enqueue(ctx, repairs); err != nil {
		return fmt.Errorf("enqueue repo workload-materialization readiness repairs: %w", err)
	}
	return nil
}

// projectionRepoReadinessRepoIDs returns the distinct repo ids whose endpoints
// or workloads this projection materialized — the same repos whose endpoints feed
// workload.PublishAPIEndpointRepoPathPresence and whose workloads feed
// workload.PublishRepoWorkloadPresence. The readiness phase must resolve for exactly these
// repos so handles_route/runs_in rows reach the presence second-gate.
func projectionRepoReadinessRepoIDs(projection *workload.ProjectionResult) []string {
	if projection == nil {
		return nil
	}
	seen := make(map[string]struct{})
	repoIDs := make([]string, 0)
	add := func(repoID string) {
		repoID = strings.TrimSpace(repoID)
		if repoID == "" {
			return
		}
		if _, ok := seen[repoID]; ok {
			return
		}
		seen[repoID] = struct{}{}
		repoIDs = append(repoIDs, repoID)
	}
	for _, row := range projection.EndpointRows {
		add(row.RepoID)
	}
	for _, row := range projection.WorkloadRows {
		add(row.RepoID)
	}
	return repoIDs
}

// loadScopeRepositoryFacts reads the scope generation's repository facts: the
// repo ids the zero-candidate path publishes readiness rows for (#2891), and
// the positive evidence of which repositories this generation fully covers
// for the stale repository-edge retract (#7285). The read is kind-filtered
// when the store implements FactKindLoader, as the Postgres FactStore does.
func loadScopeRepositoryFacts(ctx context.Context, loader load.FactLoader, scopeID, generationID string) ([]facts.Envelope, error) {
	if loader == nil {
		return nil, nil
	}
	envelopes, err := load.LoadFactsForKinds(ctx, loader, scopeID, generationID, []string{load.FactKindRepository})
	if err != nil {
		return nil, fmt.Errorf("load repository facts for workload materialization: %w", err)
	}
	return envelopes, nil
}

// repositoryEdgeKeepSource is what the #7285 stale-edge retract keeps: the
// scope generation's complete admitted candidate set. scopeTruth is false when
// the input loader could not supply that set; the retract then skips rather
// than keep an entity-filtered projection. repositoryFacts and repoFactsLoaded
// carry scope-local repository envelopes already loaded during
// loadProjectionInputs so Handle can skip a redundant loadScopeRepositoryFacts
// round-trip (#13039); repoFactsLoaded is an explicit boolean because an empty
// slice is a valid loaded answer.
type repositoryEdgeKeepSource struct {
	scopeTruth      bool
	candidates      []workload.WorkloadCandidate
	environments    map[string][]string
	repositoryFacts []facts.Envelope
	repoFactsLoaded bool
}

type repoFactCapture struct {
	scopeID      string
	generationID string
	envelopes    []facts.Envelope
	loaded       bool
}

func (c *repoFactCapture) record(scopeID, generationID string, envelopes []facts.Envelope) {
	if scopeID != c.scopeID || generationID != c.generationID {
		return
	}
	var repos []facts.Envelope
	for _, env := range envelopes {
		if env.FactKind == load.FactKindRepository {
			repos = append(repos, env)
		}
	}
	c.envelopes = repos
	c.loaded = true
}

type capturingFactLoader struct {
	base    load.FactLoader
	capture *repoFactCapture
}

func (l capturingFactLoader) ListFacts(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, error) {
	envelopes, err := l.base.ListFacts(ctx, scopeID, generationID)
	if err == nil {
		l.capture.record(scopeID, generationID, envelopes)
	}
	return envelopes, err
}

func (l capturingFactLoader) ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error) {
	var envelopes []facts.Envelope
	var err error
	if typed, ok := l.base.(load.FactKindLoader); ok {
		envelopes, err = typed.ListFactsByKind(ctx, scopeID, generationID, factKinds)
	} else {
		envelopes, err = l.base.ListFacts(ctx, scopeID, generationID)
	}
	if err == nil && slices.Contains(factKinds, load.FactKindRepository) {
		l.capture.record(scopeID, generationID, envelopes)
	}
	return envelopes, err
}

type capturingWorkloadCandidateLoader struct {
	loader  workload.ScopeWorkloadCandidateFactLoader
	capture *repoFactCapture
}

func (l capturingWorkloadCandidateLoader) ListScopeWorkloadCandidateFacts(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, error) {
	envelopes, err := l.loader.ListScopeWorkloadCandidateFacts(ctx, scopeID, generationID)
	if err == nil {
		l.capture.record(scopeID, generationID, envelopes)
	}
	return envelopes, err
}

// wrapRepoFactsCapture wraps base to capture scope-local repository facts
// while preserving exact optional-interface satisfaction for probing and
// SQL-projected fact reads.
func wrapRepoFactsCapture(base load.FactLoader, capture *repoFactCapture) load.FactLoader {
	prober, hasProbe := base.(load.WorkloadCandidateProbe)
	cand, hasCand := base.(workload.ScopeWorkloadCandidateFactLoader)
	overlay, hasOverlay := base.(workload.ScopeOverlayEnvironmentFileFactLoader)
	core := capturingFactLoader{base: base, capture: capture}
	c := capturingWorkloadCandidateLoader{loader: cand, capture: capture}
	switch {
	case hasProbe && hasCand && hasOverlay:
		return struct {
			capturingFactLoader
			load.WorkloadCandidateProbe
			capturingWorkloadCandidateLoader
			workload.ScopeOverlayEnvironmentFileFactLoader
		}{core, prober, c, overlay}
	case hasProbe && hasCand:
		return struct {
			capturingFactLoader
			load.WorkloadCandidateProbe
			capturingWorkloadCandidateLoader
		}{core, prober, c}
	case hasProbe && hasOverlay:
		return struct {
			capturingFactLoader
			load.WorkloadCandidateProbe
			workload.ScopeOverlayEnvironmentFileFactLoader
		}{core, prober, overlay}
	case hasCand && hasOverlay:
		return struct {
			capturingFactLoader
			capturingWorkloadCandidateLoader
			workload.ScopeOverlayEnvironmentFileFactLoader
		}{core, c, overlay}
	case hasProbe:
		return struct {
			capturingFactLoader
			load.WorkloadCandidateProbe
		}{core, prober}
	case hasCand:
		return struct {
			capturingFactLoader
			capturingWorkloadCandidateLoader
		}{core, c}
	case hasOverlay:
		return struct {
			capturingFactLoader
			workload.ScopeOverlayEnvironmentFileFactLoader
		}{core, overlay}
	default:
		return core
	}
}

// loadProjectionInputs loads this intent's inputs and the retract keep source.
// A nil InputLoader uses the correlated loader, which supplies scope truth.
func (h WorkloadMaterializationHandler) loadProjectionInputs(
	ctx context.Context,
	intent reducercontract.Intent,
) (workload.WorkloadProjectionInputs, repositoryEdgeKeepSource, error) {
	var inputLoader workload.WorkloadProjectionInputLoader = CorrelatedWorkloadProjectionInputLoader{
		FactLoader:     h.FactLoader,
		ResolvedLoader: h.ResolvedLoader,
		Instruments:    h.Instruments,
	}
	if h.InputLoader != nil {
		inputLoader = h.InputLoader
	}
	capture := &repoFactCapture{scopeID: intent.ScopeID, generationID: intent.GenerationID}
	switch typed := inputLoader.(type) {
	case CorrelatedWorkloadProjectionInputLoader:
		if typed.FactLoader != nil {
			typed.FactLoader = wrapRepoFactsCapture(typed.FactLoader, capture)
			inputLoader = typed
		}
	case *CorrelatedWorkloadProjectionInputLoader:
		if typed != nil && typed.FactLoader != nil {
			cloned := *typed
			cloned.FactLoader = wrapRepoFactsCapture(cloned.FactLoader, capture)
			inputLoader = cloned
		}
	}
	var inputs workload.WorkloadProjectionInputs
	var err error
	scopeLoader, scopeTruth := inputLoader.(workload.ScopeWorkloadProjectionInputLoader)
	if scopeTruth {
		inputs, err = scopeLoader.LoadWorkloadProjectionScopeInputs(ctx, intent)
	} else {
		inputs.Candidates, inputs.DeploymentEnvironments, err = inputLoader.LoadWorkloadProjectionInputs(ctx, intent)
	}
	if err != nil {
		return workload.WorkloadProjectionInputs{}, repositoryEdgeKeepSource{}, fmt.Errorf("load workload projection inputs: %w", err)
	}
	return inputs, repositoryEdgeKeepSource{
		scopeTruth:      scopeTruth,
		candidates:      inputs.ScopeCandidates,
		environments:    inputs.DeploymentEnvironments,
		repositoryFacts: capture.envelopes,
		repoFactsLoaded: capture.loaded,
	}, nil
}

// retractStaleRepositoryEdges removes this domain's DEFINES and
// repository-side EXPOSES_ENDPOINT edges that the current full generation no
// longer supports (#7285, ruling B1). The projector used to wipe them as a side
// effect of deleting the Repository node on every non-delta attempt; it no
// longer does, because that delete also destroyed every other writer's edges.
// Handle calls it only after this intent's writes committed.
//
// The keep-list is a fact of the scope generation, not of the intent: it holds
// every workload and endpoint the scope's admitted candidates project to,
// whatever this intent's entity keys select. Built from the entity-filtered
// projection instead, an intent keyed to another repository would delete the
// edges a sibling intent wrote, and the final graph would depend on which
// intent ran last. A keep source without scope truth skips the retract.
func (h WorkloadMaterializationHandler) retractStaleRepositoryEdges(
	ctx context.Context,
	intent reducercontract.Intent,
	repositoryFacts []facts.Envelope,
	keep repositoryEdgeKeepSource,
) (retract.Result, error) {
	repoIDs := retract.FullGenerationRepositoryIDs(repositoryFacts)
	if len(repoIDs) == 0 {
		return retract.Result{}, nil
	}
	run := retract.Run{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
		IntentID: intent.IntentID, EntityKeys: intent.EntityKeys,
	}
	if !keep.scopeTruth {
		skipped := retract.Result{Repositories: len(repoIDs), Mode: retract.ModeSkippedNoScopeTruth}
		retract.Observe(ctx, h.Instruments, run, nil, skipped, 0)
		return skipped, nil
	}
	started := time.Now()
	keepLists := scopeKeepLists(repoIDs, keep)
	result, err := h.Materializer.RetractRepositoryEdges(ctx, h.RepositoryEdgeReader, keepLists)
	if err != nil {
		return result, err
	}
	retract.Observe(ctx, h.Instruments, run, keepLists, result, time.Since(started))
	return result, nil
}

// repositoryGraphIDsFromEnvelopes extracts the distinct, sorted repository
// graph_id values from fact envelopes. Sorting makes the published row order
// deterministic for stable telemetry and test assertions.
func repositoryGraphIDsFromEnvelopes(envelopes []facts.Envelope) []string {
	seen := make(map[string]struct{})
	repoIDs := make([]string, 0)
	for _, env := range envelopes {
		if env.FactKind != load.FactKindRepository {
			continue
		}
		repoID := strings.TrimSpace(payload.PayloadStr(env.Payload, "graph_id"))
		if repoID == "" {
			continue
		}
		if _, ok := seen[repoID]; ok {
			continue
		}
		seen[repoID] = struct{}{}
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)
	return repoIDs
}
