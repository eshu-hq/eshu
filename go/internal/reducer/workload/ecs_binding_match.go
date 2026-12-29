// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// appendECSBindingRows runs the declaration-binding section of the
// workload-cloud handler: extract declaration rows, merge their tally,
// resolve them through the shared handle ladder, and deduplicate against
// the sibling anchor rows on resolved workload ids (mechanism 1a keeps
// the anchor row; pre-ladder spellings like "workload:api" vs "api"
// would miss). It returns the merged rows, the merged quarantined facts,
// and the evidence-summary suffix ("" when the census is unwired).
func (h WorkloadCloudRelationshipMaterializationHandler) appendECSBindingRows(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	rows []map[string]any,
	tally *workloadCloudRelationshipTally,
	quarantined []factdecode.QuarantinedFact,
) ([]map[string]any, []factdecode.QuarantinedFact, string, error) {
	ecsRows, ecsTally, ecsQuarantined, err := h.extractECSBindingRows(ctx, envelopes)
	if err != nil {
		return nil, nil, "", err
	}
	for key, count := range ecsTally.skipped {
		tally.skipped[key] += count
	}
	quarantined = append(quarantined, ecsQuarantined...)
	ecsRows, err = h.resolveWorkloadHandles(ctx, intent, ecsRows, tally)
	if err != nil {
		return nil, nil, "", err
	}
	rows = ecsBindingDeduplicateRows(rows, ecsRows, tally)
	if h.ECSDeclarationCensus == nil && h.ECSTfstateLookup == nil {
		return rows, quarantined, "", nil
	}
	// An incomplete census blocks declaration binds with a named tally
	// (#11084): name that state in the summary so "0 ECS
	// declaration-bound edge(s)" stays distinguishable between
	// binds-blocked and no-declarations-exist for the operator.
	summary := fmt.Sprintf("; %d ECS declaration-bound edge(s)", ecsBindingCommittedRows(rows))
	if h.ECSDeclarationCensus != nil && ecsTally.skipped[ecsBindingSkipCensusIncomplete] > 0 {
		summary += " (declaration census incomplete: binds blocked)"
	}
	if h.ECSTfstateLookup != nil && ecsTally.skipped[ecsBindingSkipTfstateIncomplete] > 0 {
		summary += " (tfstate lookup incomplete: state binds blocked)"
	}
	return rows, quarantined, summary, nil
}

// ecsBindingBindService binds one live service or returns nil with the
// named skip tallied. Precedence: anchor path, applied state, resolved
// declarations; every ambiguity fails closed.
func ecsBindingBindService(
	service ecsBindingService,
	ctx ecsBindingResolutionContext,
	resolved []ecsBindingResolvedDeclaration,
	tasks ecsBindingTaskIndex,
	tfstate []cloudjoin.ECSTfstateClaim,
	instances map[string][]string,
	tally *workloadCloudRelationshipTally,
) map[string]any {
	if len(service.anchorIDs) > 0 {
		tally.skipped[ecsBindingSkipAnchorOwned]++
		return nil
	}
	matchingTfstate := matchingECSTfstateClaims(service, tfstate)
	switch len(matchingTfstate) {
	case 0:
		// fall through to static HCL/Terragrunt declaration binding
	case 1:
		claim := matchingTfstate[0]
		if claim.RepoAmbiguous {
			tally.skipped[ecsBindingSkipDuplicateTfstate]++
			return nil
		}
		if !tasks[ecsBindingTaskKey{cluster: service.clusterARN, group: "service:" + service.name}] {
			tally.skipped[ecsBindingSkipUncorroborated]++
			return nil
		}
		declRepo, declPath, declDir, ok := ecsBindingResolveTfstateDeclaration(claim, service, resolved, tally)
		if !ok {
			return nil
		}
		return ecsBindingEmitRow(service, ecsBindingBasisTfstate, ecsBindingReasonTfstateApplied,
			declRepo, declPath, declDir, ctx, instances, tally)
	default:
		tally.skipped[ecsBindingSkipDuplicateTfstate]++
		return nil
	}
	matched, repeat, nameUnresolved := ecsBindingDeclarationClaims(resolved, service)
	switch {
	case repeat:
		tally.skipped[ecsBindingSkipRepeatUnresolved]++
		return nil
	case len(matched) > 1:
		tally.skipped[ecsBindingSkipDuplicateDeclaration]++
		return nil
	case len(matched) == 0:
		if nameUnresolved {
			tally.skipped[ecsBindingSkipDeclarationUnresolved]++
		} else {
			tally.skipped[ecsBindingSkipDeclarationMissing]++
		}
		return nil
	}
	if ecsBindingNameClaimedElsewhere(resolved, service) {
		tally.skipped[ecsBindingSkipSharedServiceName]++
		return nil
	}
	if !tasks[ecsBindingTaskKey{cluster: service.clusterARN, group: "service:" + service.name}] {
		tally.skipped[ecsBindingSkipUncorroborated]++
		return nil
	}
	claim := matched[0]
	return ecsBindingEmitRow(service, ecsBindingBasisDeclaration, claim.reason,
		claim.repoID, claim.path, path.Dir(claim.path), ctx, instances, tally)
}

func ecsBindingNameClaimedElsewhere(
	resolved []ecsBindingResolvedDeclaration,
	service ecsBindingService,
) bool {
	for _, entry := range resolved {
		if entry.repeat || !entry.nameOK || entry.name != service.name {
			continue
		}
		if !entry.clusterOK {
			continue
		}
		if !ecsBindingClusterMatches(entry.cluster, service.clusterARN) {
			return true
		}
	}
	return false
}

func ecsBindingResolveTfstateDeclaration(
	claim cloudjoin.ECSTfstateClaim,
	service ecsBindingService,
	resolved []ecsBindingResolvedDeclaration,
	tally *workloadCloudRelationshipTally,
) (declRepo, declPath, declDir string, ok bool) {
	claimRepo := strings.TrimSpace(claim.RepoID)
	candidatePool := resolved
	if claimRepo != "" {
		candidatePool = make([]ecsBindingResolvedDeclaration, 0, len(resolved))
		for _, entry := range resolved {
			if entry.decl.RepoID == claimRepo {
				candidatePool = append(candidatePool, entry)
			}
		}
	}
	if len(candidatePool) > 0 {
		matched, repeat, _ := ecsBindingDeclarationClaims(candidatePool, service)
		switch {
		case len(matched) == 1 && !repeat:
			c := matched[0]
			return c.repoID, c.path, path.Dir(c.path), true
		case len(matched) > 1:
			tally.skipped[ecsBindingSkipDuplicateDeclaration]++
			return "", "", "", false
		}
		if addrMatches := matchingTfstateAddressDeclarations(candidatePool, claim, service); len(addrMatches) == 1 {
			d := addrMatches[0].decl
			return d.RepoID, d.Path, path.Dir(d.Path), true
		} else if len(addrMatches) > 1 {
			tally.skipped[ecsBindingSkipDuplicateDeclaration]++
			return "", "", "", false
		}
	}
	declPath = strings.TrimSpace(claim.Path)
	if declPath != "" && !strings.HasSuffix(strings.ToLower(declPath), ".tfstate") {
		declDir = path.Dir(declPath)
	}
	return claimRepo, declPath, declDir, true
}

func matchingTfstateAddressDeclarations(
	pool []ecsBindingResolvedDeclaration,
	claim cloudjoin.ECSTfstateClaim,
	service ecsBindingService,
) []ecsBindingResolvedDeclaration {
	bareAddr := ecsBindingBareResourceAddress(claim.Address)
	var out []ecsBindingResolvedDeclaration
	for _, entry := range pool {
		if entry.nameOK && entry.name != service.name {
			continue
		}
		if entry.clusterOK && !ecsBindingClusterMatches(entry.cluster, service.clusterARN) {
			continue
		}
		if (bareAddr != "" && entry.decl.EntityName == bareAddr) || (bareAddr == "" && entry.nameOK && entry.name == service.name) {
			out = append(out, entry)
		}
	}
	return out
}

func ecsBindingBareResourceAddress(address string) string {
	rest := strings.TrimSpace(address)
	const resourcePrefix = "aws_ecs_service."
	if !strings.HasPrefix(rest, resourcePrefix) {
		idx := strings.LastIndex(rest, "."+resourcePrefix)
		if idx < 0 {
			return ""
		}
		rest = rest[idx+1:]
	}
	if bracket := strings.IndexByte(rest, '['); bracket >= 0 {
		rest = rest[:bracket]
	}
	return strings.TrimSpace(rest)
}

func matchingECSTfstateClaims(service ecsBindingService, claims []cloudjoin.ECSTfstateClaim) []cloudjoin.ECSTfstateClaim {
	if len(claims) == 0 {
		return nil
	}
	var matched []cloudjoin.ECSTfstateClaim
	for _, claim := range claims {
		if strings.TrimSpace(claim.Name) != service.name {
			continue
		}
		if !ecsBindingClusterMatches(claim.Cluster, service.clusterARN) {
			continue
		}
		if claimARN := strings.TrimSpace(claim.ServiceARN); claimARN != "" && service.arn != "" && claimARN != service.arn {
			continue
		}
		matched = append(matched, claim)
	}
	return matched
}

// ecsBindingClusterMatches compares a declared cluster (full ARN or bare
// name) against a live cluster ARN. A malformed ARN-shaped declaration
// never matches: fail closed.
func ecsBindingClusterMatches(declCluster, factClusterARN string) bool {
	declCluster = strings.TrimSpace(declCluster)
	factClusterARN = strings.TrimSpace(factClusterARN)
	if declCluster == "" || factClusterARN == "" {
		return false
	}
	if declCluster == factClusterARN {
		return true
	}
	if strings.HasPrefix(declCluster, "arn:") && strings.HasPrefix(factClusterARN, "arn:") {
		return false
	}
	short, factShort := ecsBindingClusterShortName(declCluster), ecsBindingClusterShortName(factClusterARN)
	return short != "" && short == factShort
}

// ecsBindingClusterShortName takes the trailing segment of a cluster ARN.
// A colon-bearing value without a slash is malformed (fail closed);
// anything else is already a bare name.
func ecsBindingClusterShortName(cluster string) string {
	if i := strings.LastIndex(cluster, "/"); i >= 0 {
		return cluster[i+1:]
	}
	if strings.Contains(cluster, ":") {
		return ""
	}
	return cluster
}

// ecsBindingEmitRow determines one environment and builds the USES row.
// The workload stays a bare name for the shared handle ladder, which
// resolves it globally (AWS scopes carry no repository allow-list) and
// drops same-name workloads as ambiguous.
func ecsBindingEmitRow(
	service ecsBindingService,
	basis, reason, declRepo, declPath, declDir string,
	ctx ecsBindingResolutionContext,
	instances map[string][]string,
	tally *workloadCloudRelationshipTally,
) map[string]any {
	env, ok := ecsBindingDetermineEnvironment(service, ctx, declRepo, declDir, instances)
	if !ok {
		if len(ecsBindingEnvironmentCandidates(service, ctx, declRepo, declDir, instances)) > 1 {
			tally.skipped[ecsBindingSkipEnvironmentConflict]++
		} else {
			tally.skipped[ecsBindingSkipEnvironmentMissing]++
		}
		return nil
	}
	row := map[string]any{
		"workload_id":           service.name,
		"cloud_resource_uid":    service.cloudUID,
		"relationship_type":     string(edgetype.Uses),
		"resolution_mode":       ecsBindingResolutionMode,
		"environment":           env,
		"relationship_basis":    basis,
		"service_anchor_source": "ecs_declaration",
		"service_anchor_reason": reason,
		"source_fact_id":        service.factID,
		"stable_fact_key":       service.stableFactKey,
		"source_system":         service.sourceSystem,
		"source_record_id":      service.sourceRecordID,
		"collector_kind":        service.collectorKind,
		"declaration_repo_id":   declRepo,
		"declaration_path":      declPath,
	}
	return row
}

// ecsBindingDetermineEnvironment collects the fact-grounded environment
// candidates: the service fact's anchor tag, a literal terragrunt
// environment input bridging into the declaration directory, and the
// workload's sole instance environment. Exactly one wins; zero or
// disagreement fails closed.
func ecsBindingDetermineEnvironment(
	service ecsBindingService,
	ctx ecsBindingResolutionContext,
	declRepo, declDir string,
	instances map[string][]string,
) (string, bool) {
	candidates := ecsBindingEnvironmentCandidates(service, ctx, declRepo, declDir, instances)
	if len(candidates) != 1 {
		return "", false
	}
	for env := range candidates {
		return env, true
	}
	return "", false
}

func ecsBindingEnvironmentCandidates(
	service ecsBindingService,
	ctx ecsBindingResolutionContext,
	declRepo, declDir string,
	instances map[string][]string,
) map[string]struct{} {
	candidates := make(map[string]struct{})
	if service.environment != "" {
		candidates[service.environment] = struct{}{}
	}
	if declRepo != "" && declDir != "" {
		if env, ok := ecsBindingTerragruntEnv(ctx, declRepo, declDir); ok {
			candidates[env] = struct{}{}
		}
	}
	if envs := instances[service.name]; len(envs) == 1 && strings.TrimSpace(envs[0]) != "" {
		candidates[strings.TrimSpace(envs[0])] = struct{}{}
	}
	return candidates
}

// ecsBindingTerragruntEnv reads a literal environment/env input bridging
// into the declaration directory: the stack that names the service also
// names its environment.
func ecsBindingTerragruntEnv(ctx ecsBindingResolutionContext, repoID, dir string) (string, bool) {
	for _, key := range []string{"environment", "env"} {
		if value, ok := ecsBindingResolveInDir("var."+key, ctx, repoID, dir); ok {
			return value, true
		}
	}
	return "", false
}

// extractECSBindingRows runs the declaration-binding section of the
// workload-cloud handler. A nil census keeps the pre-#9661 behavior. The
// census (the expensive global read) loads only when this scope holds ECS
// service facts; a census or lookup failure returns before any commit.
func (h WorkloadCloudRelationshipMaterializationHandler) extractECSBindingRows(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]map[string]any, workloadCloudRelationshipTally, []factdecode.QuarantinedFact, error) {
	tally := newWorkloadCloudRelationshipTally()
	if h.ECSDeclarationCensus == nil && h.ECSTfstateLookup == nil {
		return nil, tally, nil, nil
	}
	serviceNames := make([]string, 0, len(envelopes))
	seen := make(map[string]struct{})
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		if anyToString(env.Payload["resource_type"]) != "aws_ecs_service" {
			continue
		}
		name := anyToString(env.Payload["name"])
		if name == "" {
			name = ecsBindingShortServiceName(anyToString(env.Payload["arn"]))
		}
		if name == "" {
			continue
		}
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			serviceNames = append(serviceNames, name)
		}
	}
	if len(serviceNames) == 0 {
		return nil, tally, nil, nil
	}
	census := ECSBindingCensusResult{Complete: true}
	var err error
	if h.ECSDeclarationCensus != nil {
		census, err = h.ECSDeclarationCensus.ListECSBindingDeclarations(ctx)
		if err != nil {
			return nil, tally, nil, fmt.Errorf("load ECS declaration census: %w", err)
		}
	}
	tfstate := cloudjoin.ECSTfstateResult{Complete: true}
	if h.ECSTfstateLookup != nil {
		tfstate, err = h.ECSTfstateLookup.ListECSTfstateClaims(ctx, serviceNames)
		if err != nil {
			return nil, tally, nil, fmt.Errorf("load active %s ECS tfstate claims: %w", cloud.TerraformStateResourceFactKind, err)
		}
	}
	var instances map[string][]string
	if h.ECSInstanceEnvironments != nil {
		instances, err = h.ECSInstanceEnvironments.ListECSBindingInstanceEnvironments(ctx, serviceNames)
		if err != nil {
			return nil, tally, nil, fmt.Errorf("load ECS binding instance environments: %w", err)
		}
	}
	rows, extractTally, quarantined, err := ExtractWorkloadECSBindingRowsWithTfstate(envelopes, census, tfstate, instances)
	if err != nil {
		return nil, tally, nil, err
	}
	return rows, extractTally, quarantined, nil
}

// ecsBindingDeduplicateRows drops declaration rows the anchor path already
// covers: the same (workload, environment, service) triple keeps the
// anchor row (precedence mechanism 1a) and tallies the declaration one
// as ecs_uses_edge_exists. Distinct workloads sharing one service keep
// both rows: the writer MERGEs per (instance, resource) pair, so only an
// identical triple would clobber the anchor basis.
func ecsBindingDeduplicateRows(
	siblingRows []map[string]any,
	ecsRows []map[string]any,
	tally *workloadCloudRelationshipTally,
) []map[string]any {
	if len(ecsRows) == 0 {
		return siblingRows
	}
	owned := make(map[string]struct{}, len(siblingRows))
	for _, row := range siblingRows {
		owned[anyToString(row["workload_id"])+"\x00"+anyToString(row["environment"])+"\x00"+anyToString(row["cloud_resource_uid"])] = struct{}{}
	}
	merged := make([]map[string]any, 0, len(siblingRows)+len(ecsRows))
	merged = append(merged, siblingRows...)
	for _, row := range ecsRows {
		key := anyToString(row["workload_id"]) + "\x00" + anyToString(row["environment"]) + "\x00" + anyToString(row["cloud_resource_uid"])
		if _, ok := owned[key]; ok {
			tally.skipped[ecsBindingSkipUsesEdgeExists]++
			continue
		}
		owned[key] = struct{}{}
		merged = append(merged, row)
	}
	return merged
}

// ecsBindingCommittedRows counts declaration-bound rows surviving the
// handle ladder for the evidence summary.
func ecsBindingCommittedRows(rows []map[string]any) int {
	count := 0
	for _, row := range rows {
		if anyToString(row["resolution_mode"]) == ecsBindingResolutionMode {
			count++
		}
	}
	return count
}

// ecsBindingNoteUnattributableRepeats records one extraction-level tally
// point when for_each/count or otherwise unresolvable declarations exist
// that cannot be attributed to any single service: a visible reminder
// that unresolvable multiplicity is present, never a per-service verdict.
func ecsBindingNoteUnattributableRepeats(resolved []ecsBindingResolvedDeclaration, tally *workloadCloudRelationshipTally) {
	for _, entry := range resolved {
		if !entry.repeat || entry.nameOK {
			continue
		}
		tally.skipped[ecsBindingSkipRepeatUnresolved]++
		return
	}
}
