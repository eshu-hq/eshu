// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/retract"
)

// workloadMaterializationRepoReadinessKey forwards to
// [gpphase.WorkloadMaterializationRepoReadinessKey].
func workloadMaterializationRepoReadinessKey(scopeID, repoID, generationID string) gpphase.PhaseKey {
	return gpphase.WorkloadMaterializationRepoReadinessKey(scopeID, repoID, generationID)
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
) []gpphase.PhaseState {
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	observedAt = observedAt.UTC()

	states := make([]gpphase.PhaseState, 0, len(repoIDs))
	for _, repoID := range repoIDs {
		key := workloadMaterializationRepoReadinessKey(scopeID, repoID, generationID)
		if err := key.Validate(); err != nil {
			continue
		}
		states = append(states, gpphase.PhaseState{
			Key:         key,
			Phase:       gpphase.PhaseWorkloadMaterialization,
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
var repoReadinessPresenceKeyspaces = []gpphase.Keyspace{
	gpphase.KeyspaceAPIEndpointRepoPath,
	gpphase.KeyspaceRepoWorkloadPresence,
}

// publishRepoReadinessPhases publishes the repo-keyed workload-materialization
// phase rows for the given repos through the existing phase publisher (#2891).
// A nil publisher or empty repo set is a no-op. It builds the rows directly with
// the deterministic per-repo key rather than routing through
// graphProjectionPhaseStateForIntent, which would overwrite the acceptance unit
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
	publisher gpphase.PhasePublisher,
	presenceWriter gpphase.EndpointPresenceWriter,
	scopeID, generationID string,
	repoIDs []string,
	observedAt time.Time,
) error {
	return publishRepoReadinessPhasesWithRepair(ctx, publisher, nil, presenceWriter, scopeID, generationID, repoIDs, observedAt)
}

func publishRepoDependencyReadinessFenceWithRepair(
	ctx context.Context,
	publisher gpphase.PhasePublisher,
	repairQueue gpphase.PhaseRepairQueue,
	intent reducercontract.Intent,
	observedAt time.Time,
) error {
	if publisher == nil {
		return nil
	}
	fence, _ := intent.Payload[RepoDependencyReadinessFencePayloadKey].(string)
	repoID, _ := intent.Payload[RepoDependencyReadinessRepoIDPayloadKey].(string)
	fence = strings.TrimSpace(fence)
	repoID = strings.TrimSpace(repoID)
	if fence == "" || repoID == "" {
		return nil
	}
	key := workloadMaterializationRepoReadinessKey(intent.ScopeID, repoID, intent.GenerationID)
	key.SourceRunID = RepoDependencyReadinessFenceSourceRunID(fence)
	if err := key.Validate(); err != nil {
		return fmt.Errorf("build repo dependency workload readiness fence: %w", err)
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	state := gpphase.PhaseState{
		Key:         key,
		Phase:       gpphase.PhaseWorkloadMaterialization,
		CommittedAt: observedAt.UTC(),
		UpdatedAt:   observedAt.UTC(),
	}
	if err := publishGraphProjectionPhaseStatesWithRepair(ctx, publisher, repairQueue, []gpphase.PhaseState{state}); err != nil {
		return fmt.Errorf("publish repo dependency workload readiness fence: %w", err)
	}
	return nil
}

func enqueueRepoReadinessPhaseRepairs(
	ctx context.Context,
	repairQueue gpphase.PhaseRepairQueue,
	presenceWriter gpphase.EndpointPresenceWriter,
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
	repairs := gpphase.PhaseRepairsFromStates(states, reason, time.Now().UTC())
	if err := repairQueue.Enqueue(ctx, repairs); err != nil {
		return fmt.Errorf("enqueue repo workload-materialization readiness repairs: %w", err)
	}
	return nil
}

// projectionRepoReadinessRepoIDs returns the distinct repo ids whose endpoints
// or workloads this projection materialized — the same repos whose endpoints feed
// publishAPIEndpointRepoPathPresence and whose workloads feed
// publishRepoWorkloadPresence. The readiness phase must resolve for exactly these
// repos so handles_route/runs_in rows reach the presence second-gate.
func projectionRepoReadinessRepoIDs(projection *ProjectionResult) []string {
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
func loadScopeRepositoryFacts(ctx context.Context, loader factload.FactLoader, scopeID, generationID string) ([]facts.Envelope, error) {
	if loader == nil {
		return nil, nil
	}
	envelopes, err := factload.LoadFactsForKinds(ctx, loader, scopeID, generationID, []string{factload.FactKindRepository})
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
	candidates      []WorkloadCandidate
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
		if env.FactKind == factload.FactKindRepository {
			repos = append(repos, env)
		}
	}
	c.envelopes = repos
	c.loaded = true
}

type capturingFactLoader struct {
	base    factload.FactLoader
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
	if typed, ok := l.base.(factload.FactKindLoader); ok {
		envelopes, err = typed.ListFactsByKind(ctx, scopeID, generationID, factKinds)
	} else {
		envelopes, err = l.base.ListFacts(ctx, scopeID, generationID)
	}
	if err == nil && slices.Contains(factKinds, factload.FactKindRepository) {
		l.capture.record(scopeID, generationID, envelopes)
	}
	return envelopes, err
}

type capturingWorkloadCandidateLoader struct {
	loader  scopeWorkloadCandidateFactLoader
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
func wrapRepoFactsCapture(base factload.FactLoader, capture *repoFactCapture) factload.FactLoader {
	prober, hasProbe := base.(factload.WorkloadCandidateProbe)
	cand, hasCand := base.(scopeWorkloadCandidateFactLoader)
	overlay, hasOverlay := base.(scopeOverlayEnvironmentFileFactLoader)
	core := capturingFactLoader{base: base, capture: capture}
	c := capturingWorkloadCandidateLoader{loader: cand, capture: capture}
	switch {
	case hasProbe && hasCand && hasOverlay:
		return struct {
			capturingFactLoader
			factload.WorkloadCandidateProbe
			capturingWorkloadCandidateLoader
			scopeOverlayEnvironmentFileFactLoader
		}{core, prober, c, overlay}
	case hasProbe && hasCand:
		return struct {
			capturingFactLoader
			factload.WorkloadCandidateProbe
			capturingWorkloadCandidateLoader
		}{core, prober, c}
	case hasProbe && hasOverlay:
		return struct {
			capturingFactLoader
			factload.WorkloadCandidateProbe
			scopeOverlayEnvironmentFileFactLoader
		}{core, prober, overlay}
	case hasCand && hasOverlay:
		return struct {
			capturingFactLoader
			capturingWorkloadCandidateLoader
			scopeOverlayEnvironmentFileFactLoader
		}{core, c, overlay}
	case hasProbe:
		return struct {
			capturingFactLoader
			factload.WorkloadCandidateProbe
		}{core, prober}
	case hasCand:
		return struct {
			capturingFactLoader
			capturingWorkloadCandidateLoader
		}{core, c}
	case hasOverlay:
		return struct {
			capturingFactLoader
			scopeOverlayEnvironmentFileFactLoader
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
) (WorkloadProjectionInputs, repositoryEdgeKeepSource, error) {
	var inputLoader WorkloadProjectionInputLoader = CorrelatedWorkloadProjectionInputLoader{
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
	var inputs WorkloadProjectionInputs
	var err error
	scopeLoader, scopeTruth := inputLoader.(ScopeWorkloadProjectionInputLoader)
	if scopeTruth {
		inputs, err = scopeLoader.LoadWorkloadProjectionScopeInputs(ctx, intent)
	} else {
		inputs.Candidates, inputs.DeploymentEnvironments, err = inputLoader.LoadWorkloadProjectionInputs(ctx, intent)
	}
	if err != nil {
		return WorkloadProjectionInputs{}, repositoryEdgeKeepSource{}, fmt.Errorf("load workload projection inputs: %w", err)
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
	result, err := retract.RepositoryEdges(ctx, h.Materializer.executor, h.RepositoryEdgeReader,
		h.Materializer.batchSize(), keepLists, EvidenceSourceWorkloads)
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
		if env.FactKind != factload.FactKindRepository {
			continue
		}
		repoID := strings.TrimSpace(payloadStr(env.Payload, "graph_id"))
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

// IsWorkloadRunsOnReplayGroup recognizes the materializer's exact atomic
// legacy-cleanup, keyed-identity, and owned-tuple write sequence. A failed
// commit rolls back all three statements; replaying the same rows then removes
// the same legacy identities and preserves a concurrent cross-repo tuple.
// Any changed template or row chunk must be reviewed before it can be retried.
func IsWorkloadRunsOnReplayGroup(group []contractwrite.Statement) bool {
	if len(group) != 3 ||
		group[0].Cypher != batchRuntimePlatformRunsOnLegacyIdentityCleanupCypher ||
		group[1].Cypher != batchRuntimePlatformRunsOnEdgeUpsertCypher ||
		group[2].Cypher != batchRuntimePlatformRunsOnOwnedEdgePropertiesCypher {
		return false
	}
	if len(group[0].Parameters) != 1 ||
		len(group[1].Parameters) != 1 ||
		len(group[2].Parameters) != 1 {
		return false
	}
	rows, ok := group[0].Parameters["rows"].([]map[string]any)
	if !ok || len(rows) == 0 ||
		!reflect.DeepEqual(rows, group[1].Parameters["rows"]) ||
		!reflect.DeepEqual(rows, group[2].Parameters["rows"]) {
		return false
	}
	seenPairs := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		for _, key := range []string{"instance_id", "platform_id", "evidence_source"} {
			value, ok := row[key].(string)
			if !ok || strings.TrimSpace(value) == "" {
				return false
			}
		}
		pair := row["instance_id"].(string) + "\x00" + row["platform_id"].(string)
		if previous, exists := seenPairs[pair]; exists && !reflect.DeepEqual(previous, row) {
			return false
		}
		seenPairs[pair] = row
	}
	return true
}
