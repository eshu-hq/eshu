// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

type workloadMaterializationReplayRequest struct {
	scopeID      string
	generationID string
	entityKey    string
}

// RepoDependencyReadinessFencePayloadKey stores the repo-dependency input-set fence
// carried by a workload-materialization replay intent.
const RepoDependencyReadinessFencePayloadKey = "repo_dependency_readiness_fence"

// RepoDependencyReadinessRepoIDPayloadKey stores the repository acceptance
// unit whose token-scoped workload phase must be published.
const RepoDependencyReadinessRepoIDPayloadKey = "repo_dependency_readiness_repo_id"

const repoDependencyReadinessFenceSourceRunPrefix = "repo-dependency:"

type workloadMaterializationFenceRequest struct {
	workloadMaterializationReplayRequest
	repoID       string
	fence        string
	readinessKey gpphase.PhaseKey
}

// WorkloadMaterializationFenceReplayer schedules a workload replay carrying a
// deterministic repo-dependency input-set fence.
type WorkloadMaterializationFenceReplayer interface {
	ReplayWorkloadMaterializationForFence(
		ctx context.Context,
		scopeID string,
		generationID string,
		entityKey string,
		repoID string,
		fence string,
	) (bool, error)
}

// WorkloadMaterializationFenceOutcomeReplayer is the optional fenced replayer
// extension that distinguishes a superseded stable work item from other
// unscheduled outcomes. A replayer without it reports only a boolean.
type WorkloadMaterializationFenceOutcomeReplayer interface {
	ReplayWorkloadMaterializationForFenceOutcome(
		ctx context.Context,
		scopeID string,
		generationID string,
		entityKey string,
		repoID string,
		fence string,
	) (WorkloadMaterializationReplayOutcome, error)
}

// RepoDependencyReadinessFenceSourceRunID returns the exact source-run
// identity used by token-scoped workload readiness publications.
func RepoDependencyReadinessFenceSourceRunID(fence string) string {
	return repoDependencyReadinessFenceSourceRunPrefix + strings.TrimSpace(fence)
}

// repoDependencyFenceRequests groups rows by scope, generation, entity, and
// repository, and builds one deterministic input-set fence per group from the
// member intent IDs and acceptance epochs (created_at). A no-change cycle
// reproduces the stored fence and leaves the succeeded verdict alone; any
// member change (a new intent, a re-upserted created_at) moves the fence and
// reopens the row (#10972).
func repoDependencyFenceRequests(
	rows []sharedintent.Row,
) ([]workloadMaterializationFenceRequest, error) {
	type fenceGroup struct {
		request     workloadMaterializationReplayRequest
		repoID      string
		fenceInputs []string
	}
	groups := make(map[string]*fenceGroup, len(rows))
	for _, row := range rows {
		repoID := strings.TrimSpace(row.RepositoryID)
		if repoID == "" {
			repoID = strings.TrimSpace(repoDependencyPayloadString(row, "repo_id"))
		}
		request := workloadMaterializationReplayRequest{
			scopeID:      strings.TrimSpace(row.ScopeID),
			generationID: strings.TrimSpace(row.GenerationID),
			entityKey:    repoDependencyReplayEntityKey(row),
		}
		groupKey := request.scopeID + "\x00" + request.generationID + "\x00" + request.entityKey + "\x00" + repoID
		group := groups[groupKey]
		if group == nil {
			group = &fenceGroup{request: request, repoID: repoID}
			groups[groupKey] = group
		}
		intentID := strings.TrimSpace(row.IntentID)
		if intentID == "" || row.CreatedAt.IsZero() {
			return nil, fmt.Errorf("repo dependency workload replay fence requires intent id and created_at")
		}
		group.fenceInputs = append(
			group.fenceInputs,
			intentID+"\x00"+row.CreatedAt.UTC().Format(time.RFC3339Nano),
		)
	}

	groupKeys := make([]string, 0, len(groups))
	for key := range groups {
		groupKeys = append(groupKeys, key)
	}
	sort.Strings(groupKeys)
	requests := make([]workloadMaterializationFenceRequest, 0, len(groupKeys))
	for _, groupKey := range groupKeys {
		group := groups[groupKey]
		sort.Strings(group.fenceInputs)
		digest := sha256.Sum256([]byte(strings.Join(group.fenceInputs, "\x00")))
		fence := fmt.Sprintf("%x", digest[:])
		key := gpphase.WorkloadMaterializationRepoReadinessKey(
			group.request.scopeID,
			group.repoID,
			group.request.generationID,
		)
		key.SourceRunID = RepoDependencyReadinessFenceSourceRunID(fence)
		if err := key.Validate(); err != nil {
			return nil, fmt.Errorf("build repo dependency workload replay fence: %w", err)
		}
		requests = append(requests, workloadMaterializationFenceRequest{
			workloadMaterializationReplayRequest: group.request,
			repoID:                               group.repoID,
			fence:                                fence,
			readinessKey:                         key,
		})
	}
	return requests, nil
}

func repoDependencyAcceptanceUnitID(row sharedintent.Row) (string, bool) {
	if value := strings.TrimSpace(row.AcceptanceUnitID); value != "" {
		return value, true
	}
	if key, ok := row.AcceptanceKey(); ok && strings.TrimSpace(key.AcceptanceUnitID) != "" {
		return strings.TrimSpace(key.AcceptanceUnitID), true
	}
	if value := strings.TrimSpace(row.RepositoryID); value != "" {
		return value, true
	}
	return "", false
}

func repoDependencyReplayEntityKey(row sharedintent.Row) string {
	if strings.EqualFold(
		strings.TrimSpace(repoDependencyPayloadString(row, "relationship_type")),
		"PROVISIONS_DEPENDENCY_FOR",
	) {
		if targetRepoID := strings.TrimSpace(repoDependencyPayloadString(row, "target_repo_id")); targetRepoID != "" {
			return repoDependencyReplayRepoKey(targetRepoID)
		}
	}

	repoID := strings.TrimSpace(row.RepositoryID)
	if repoID == "" {
		repoID = strings.TrimSpace(repoDependencyPayloadString(row, "repo_id"))
	}
	if repoID == "" {
		repoID = strings.TrimSpace(row.AcceptanceUnitID)
	}
	if repoID == "" {
		return ""
	}
	return repoDependencyReplayRepoKey(repoID)
}

// repoDependencyReplayRepoKey normalizes repository identifiers to the
// workload-materialization entity-key form used by reducer intents.
func repoDependencyReplayRepoKey(repoID string) string {
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(repoID), "repo:") {
		return repoID
	}
	if alias := payloadcore.NormalizedEntityKey(repoID); alias != "" {
		return "repo:" + alias
	}
	return "repo:" + repoID
}

func buildRepoDependencyRetractRows(repositoryIDs []string) []sharedintent.Row {
	rows := make([]sharedintent.Row, 0, len(repositoryIDs))
	for _, repositoryID := range repositoryIDs {
		repositoryID = strings.TrimSpace(repositoryID)
		if repositoryID == "" {
			continue
		}
		rows = append(rows, sharedintent.Row{
			RepositoryID: repositoryID,
			Payload:      map[string]any{"repo_id": repositoryID},
		})
	}
	return rows
}

func groupRepoDependencyUpsertRows(rows []sharedintent.Row) map[string][]sharedintent.Row {
	groups := make(map[string][]sharedintent.Row)
	for _, row := range rows {
		if !isRepoDependencyUpsertRow(row) {
			continue
		}
		source := repoDependencyRowEvidenceSource(row)
		groups[source] = append(groups[source], row)
	}
	return groups
}

func isRepoDependencyUpsertRow(row sharedintent.Row) bool {
	if row.Payload == nil {
		return false
	}
	action := strings.TrimSpace(repoDependencyPayloadString(row, "action"))
	if action == "delete" || action == "retract" {
		return false
	}

	repoID := strings.TrimSpace(repoDependencyPayloadString(row, "repo_id"))
	if repoID == "" {
		repoID = strings.TrimSpace(row.RepositoryID)
	}
	if repoID == "" {
		return false
	}
	if relationshipType := strings.TrimSpace(repoDependencyPayloadString(row, "relationship_type")); relationshipType == string(edgetype.RunsOn) {
		return strings.TrimSpace(repoDependencyPayloadString(row, "platform_id")) != ""
	}
	return strings.TrimSpace(repoDependencyPayloadString(row, "target_repo_id")) != ""
}

func repoDependencyEvidenceSources(rows []sharedintent.Row) []string {
	seen := make(map[string]struct{}, len(rows))
	sources := make([]string, 0, len(rows))
	for _, row := range rows {
		source := repoDependencyRowEvidenceSource(row)
		if _, ok := seen[source]; ok {
			continue
		}
		seen[source] = struct{}{}
		sources = append(sources, source)
	}
	sort.Strings(sources)
	return sources
}

func repoDependencyRowEvidenceSource(row sharedintent.Row) string {
	if source := strings.TrimSpace(repoDependencyPayloadString(row, "evidence_source")); source != "" {
		return source
	}
	return worker.DefaultEvidenceSource
}

func repoDependencyPayloadString(row sharedintent.Row, key string) string {
	if row.Payload == nil {
		return ""
	}
	value, ok := row.Payload[key]
	if !ok {
		return ""
	}
	str, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(str)
}

func uniqueGenerationIDs(rows []sharedintent.Row) []string {
	seen := make(map[string]struct{}, len(rows))
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		generationID := strings.TrimSpace(row.GenerationID)
		if generationID == "" {
			continue
		}
		if _, ok := seen[generationID]; ok {
			continue
		}
		seen[generationID] = struct{}{}
		ids = append(ids, generationID)
	}
	sort.Strings(ids)
	return ids
}

// repoDependencyRunsOnRows returns the active RUNS_ON rows whose graph write
// requires a committed WorkloadInstance prerequisite. Only these rows gate
// the pre-write readiness wait; the post-write replay fences every active
// row, so a non-RUNS_ON-only change still re-materializes workload (#10972).
func repoDependencyRunsOnRows(rows []sharedintent.Row) []sharedintent.Row {
	runsOn := make([]sharedintent.Row, 0, len(rows))
	for _, row := range rows {
		if strings.EqualFold(
			strings.TrimSpace(repoDependencyPayloadString(row, "relationship_type")),
			"RUNS_ON",
		) {
			runsOn = append(runsOn, row)
		}
	}
	return runsOn
}

func (r *RepoDependencyProjectionRunner) ensureRunsOnWorkloadReadiness(
	ctx context.Context,
	rows []sharedintent.Row,
	freshness *repoDependencyGenerationFreshness,
) (bool, int, time.Duration, *workloadMaterializationReplayRequest, error) {
	runsOn := repoDependencyRunsOnRows(rows)
	if len(runsOn) == 0 {
		return true, 0, 0, nil, nil
	}
	if r.WorkloadReadinessPrefetch == nil {
		return false, 0, 0, nil, fmt.Errorf("repo dependency RUNS_ON workload readiness prefetch is required")
	}
	requests, err := repoDependencyFenceRequests(runsOn)
	if err != nil {
		return false, 0, 0, nil, err
	}
	// A retired generation never materializes workloads, so no fenced replay
	// can publish its readiness and waiting on it would hold the lane forever.
	// The request is skipped and not waited on (#7670); an active generation's
	// dead-lettered target defers only this unit (#11874), while any other
	// unscheduled active request still fails the cycle closed below.
	requests, err = r.dropRetiredFenceRequests(ctx, requests, freshness)
	if err != nil {
		return false, 0, 0, nil, err
	}
	if len(requests) == 0 {
		return true, 0, 0, nil, nil
	}
	keys := make([]gpphase.PhaseKey, 0, len(requests))
	for _, request := range requests {
		keys = append(keys, request.readinessKey)
	}
	lookup, err := r.WorkloadReadinessPrefetch(
		ctx,
		keys,
		gpphase.PhaseWorkloadMaterialization,
	)
	if err != nil {
		return false, 0, 0, nil, fmt.Errorf("prefetch repo dependency RUNS_ON workload readiness: %w", err)
	}
	if lookup == nil {
		return false, 0, 0, nil, fmt.Errorf("prefetch repo dependency RUNS_ON workload readiness returned nil lookup")
	}
	missing := make([]workloadMaterializationFenceRequest, 0, len(requests))
	for _, request := range requests {
		ready, found := lookup(request.readinessKey, gpphase.PhaseWorkloadMaterialization)
		if ready && found {
			continue
		}
		missing = append(missing, request)
	}
	if len(missing) == 0 {
		return true, 0, 0, nil, nil
	}
	if r.WorkloadMaterializationReplayer == nil {
		return false, 0, 0, nil, fmt.Errorf("repo dependency RUNS_ON workload readiness requires workload replayer")
	}
	replayStart := time.Now()
	replayed, deferredReq, err := r.replayWorkloadMaterializationForFence(ctx, missing, freshness)
	replayDuration := time.Since(replayStart)
	if err != nil {
		return false, replayed, replayDuration, nil, fmt.Errorf("replay workload materialization for RUNS_ON readiness: %w", err)
	}
	if deferredReq != nil {
		return false, replayed, replayDuration, deferredReq, nil
	}
	return false, replayed, replayDuration, nil, nil
}

func (r *RepoDependencyProjectionRunner) projectActiveAcceptanceRows(
	ctx context.Context,
	now time.Time,
	acceptanceUnitID string,
	rows []sharedintent.Row,
	active []sharedintent.Row,
	staleIDs []string,
	result worker.PartitionProcessResult,
	cycleStart time.Time,
	probeCache *repoDependencyCycleProbeCache,
) (worker.PartitionProcessResult, int, bool, error) {
	if probeCache == nil {
		probeCache = r.newCycleProbeCache()
	}
	if probeCache.freshness == nil {
		probeCache.freshness = r.newGenerationFreshness()
	}
	freshness := probeCache.freshness
	deferredReq, err := r.findDeadLetteredWorkloadRequest(ctx, active, probeCache)
	if err != nil {
		return result, 0, false, err
	}
	if deferredReq != nil {
		r.deferDeadLetteredAcceptanceUnit(ctx, acceptanceUnitID, *deferredReq, now, active)
		return result, 0, true, nil
	}
	ready, replayRequests, replayDuration, deferredReq, err := r.ensureRunsOnWorkloadReadiness(ctx, active, freshness)
	result.ReplayDurationSeconds = replayDuration.Seconds()
	result.ReplayRequests = replayRequests
	if err != nil {
		return result, 0, false, err
	}
	if deferredReq != nil {
		r.deferDeadLetteredAcceptanceUnit(ctx, acceptanceUnitID, *deferredReq, now, active)
		return result, 0, true, nil
	}
	if !ready {
		result.BlockedReadiness = 1
		r.recordRepoDependencyWorkloadReadinessBlocked(ctx, acceptanceUnitID, cycleStart)
		return result, 0, true, nil
	}
	if repoDependencyNeedsRetract(rows, staleIDs) {
		retractStart := time.Now()
		retractedRows, err := r.retractRepo(ctx, active)
		result.RetractDurationSeconds = time.Since(retractStart).Seconds()
		if err != nil {
			return result, 0, false, err
		}
		result.RetractedRows = retractedRows
	}
	r.recordInactiveAcceptedGenerationRows(ctx, active, freshness)
	writeStart := time.Now()
	writtenRows, writtenGroups, err := r.writeActiveRows(ctx, active)
	result.WriteDurationSeconds = time.Since(writeStart).Seconds()
	if err != nil {
		return result, writtenGroups, false, err
	}
	result.UpsertedRows = writtenRows
	if r.WorkloadMaterializationReplayer != nil {
		replayRequests, replayDuration, deferredReq, err := r.replayWorkloadMaterializationAfterWrite(ctx, active, freshness)
		result.ReplayDurationSeconds += replayDuration.Seconds()
		result.ReplayRequests += replayRequests
		if err != nil {
			return result, writtenGroups, false, err
		}
		if deferredReq != nil {
			r.deferDeadLetteredAcceptanceUnit(ctx, acceptanceUnitID, *deferredReq, now, active)
			return result, writtenGroups, true, nil
		}
	}
	return result, writtenGroups, false, nil
}
