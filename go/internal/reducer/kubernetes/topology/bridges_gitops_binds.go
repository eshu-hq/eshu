// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"strings"

	environment "github.com/eshu-hq/eshu/go/internal/env/model"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func viaRank(via WorkloadInstanceVia) int {
	switch via {
	case WorkloadInstanceViaRepoID:
		return 0
	case WorkloadInstanceViaDeploymentSource:
		return 1
	case WorkloadInstanceViaEnvironmentName:
		return 2
	default:
		return 3
	}
}

func preferWorkloadCandidate(next, prior WorkloadInstanceCandidate) bool {
	if next.Via != prior.Via {
		return viaRank(next.Via) < viaRank(prior.Via)
	}
	return next.RepoID < prior.RepoID
}

type workloadEnvMatchMode int

const (
	envMatchNamespace workloadEnvMatchMode = iota
	envMatchCluster
	envMatchUnbound
)

// filterWorkloadPoolByEnv narrows a candidate pool (already deduped on
// InstanceID) using the workload's environment signal:
//  1. A bound namespace environment matches exact canonical environment (or
//     exact cluster_id when cluster_id carries that same canonical env), with
//     no name-only fallback.
//  2. When the namespace has no environment label, workload.cluster_id
//     disambiguates by exact case-insensitive match on WorkloadInstance.environment,
//     then by canonical environment token extracted from cluster_id (rejecting
//     conflicting environments).
//  3. When cluster_id carries no environment match and no conflict, the
//     remaining pool falls back to unique name match (_env_unbound).
func filterWorkloadPoolByEnv(
	pool map[string]WorkloadInstanceCandidate,
	clusterID, nsEnv string,
	nsBound bool,
	allowUnbound bool,
) (map[string]WorkloadInstanceCandidate, workloadEnvMatchMode) {
	if len(pool) == 0 {
		return nil, envMatchUnbound
	}
	if nsBound {
		matched := map[string]WorkloadInstanceCandidate{}
		for id, c := range pool {
			if c.Environment == nsEnv || environment.Canonical(c.Environment) == nsEnv {
				matched[id] = c
			}
		}
		if len(matched) == 0 && clusterID != "" {
			if cEnv, ok := extractClusterEnvironment(clusterID); ok && cEnv == nsEnv {
				for id, c := range pool {
					if strings.EqualFold(strings.TrimSpace(c.Environment), clusterID) {
						matched[id] = c
					}
				}
			}
		}
		return matched, envMatchNamespace
	}

	trimmedCluster := strings.TrimSpace(clusterID)
	if trimmedCluster != "" {
		exactCluster := map[string]WorkloadInstanceCandidate{}
		for id, c := range pool {
			if strings.EqualFold(strings.TrimSpace(c.Environment), trimmedCluster) {
				exactCluster[id] = c
			}
		}
		if len(exactCluster) > 0 {
			return exactCluster, envMatchCluster
		}
		if clusterEnv, ok := extractClusterEnvironment(trimmedCluster); ok {
			byToken := map[string]WorkloadInstanceCandidate{}
			for id, c := range pool {
				if environment.Canonical(c.Environment) == clusterEnv {
					byToken[id] = c
				}
			}
			if len(byToken) > 0 {
				return byToken, envMatchCluster
			}
			if !allowUnbound {
				return nil, envMatchCluster
			}
			// Reject candidates whose declared environment conflicts with clusterEnv;
			// only environmentless instances remain eligible for unbound fallback.
			nonConflicting := map[string]WorkloadInstanceCandidate{}
			for id, c := range pool {
				if strings.TrimSpace(c.Environment) == "" {
					nonConflicting[id] = c
				}
			}
			return nonConflicting, envMatchUnbound
		}
	}
	if !allowUnbound {
		return nil, envMatchUnbound
	}
	return pool, envMatchUnbound
}

// probeEnvironmentsForWorkload returns the lowercased environment values to
// query on the workload_instance_environment index for exact-name fallback.
// When exactClusterOnly is true (used for unsynced instance-label workloads),
// unbound namespaces probe only the exact cluster_id and never a loose
// canonical environment tier.
func probeEnvironmentsForWorkload(clusterID, nsEnv string, nsBound, exactClusterOnly bool) []string {
	var out []string
	trimmedCluster := strings.TrimSpace(clusterID)
	if nsBound {
		out = append(out, strings.ToLower(nsEnv))
		if trimmedCluster != "" {
			if cEnv, ok := extractClusterEnvironment(trimmedCluster); ok && cEnv == nsEnv {
				out = append(out, strings.ToLower(trimmedCluster))
			}
		}
		return sortedUnique(out)
	}
	if trimmedCluster == "" {
		return nil
	}
	out = append(out, strings.ToLower(trimmedCluster))
	if !exactClusterOnly {
		if clusterEnv, ok := extractClusterEnvironment(trimmedCluster); ok {
			out = append(out, strings.ToLower(clusterEnv))
		}
	}
	return sortedUnique(out)
}

type fallbackBindTarget struct {
	workload         WorkloadIdentity
	countSkip        bool
	exactClusterOnly bool
}

// resolveBindsLiveWorkload follows the #12231, #13458, #13586, and #13679
// contracts:
//   - Synced workloads whose syncing application resolved repositories first
//     gather candidates from those repositories by repo_id or
//     DEPLOYMENT_SOURCE, combined and deduped on InstanceID with repo_id
//     taking precedence (and smallest RepoID tie-breaking equal paths).
//   - Names match exactly. Environment disambiguation checks the bound
//     namespace label first, then falls back to workload.cluster_id (exact
//     match, then canonical environment token).
//   - A bounded lookup on the workload_instance_environment index checks for a
//     unique exact-name WorkloadInstance in the matching environment across
//     active repositories when:
//     1. A synced workload's syncing-app repo pool has zero candidates for the
//     workload's exact name (len(rawPool) == 0, including synced apps with zero
//     ingested source repos such as external Helm charts), OR
//     2. A GitOps-tracked workload (ArgoName != "") had no ambiguous sync
//     conflict, carries an Argo application reference compatible with its
//     cluster, and has no live SYNCS_RESOURCE edge (for example when its
//     managing split-hub Argo CD collector is unavailable). Bare instance-label
//     workloads without a syncing application require an exact cluster_id or
//     bound namespace environment match and never match a loose tier token.
//   - Zero or more than one distinct InstanceID always fails closed; untracked
//     workloads (ArgoName == "") never bind.
func resolveBindsLiveWorkload(
	ctx context.Context,
	lookup CrossScopeLookup,
	snapshot Snapshot,
	syncs argoSyncResult,
	appRepos map[string][]string,
	appAmbiguous map[string]bool,
	set *bridgeSet,
) error {
	workloadApp := syncs.workloadApp
	workloadRepos := map[string][]string{}
	var allRepoIDs []string
	var fallbackWorkloads []fallbackBindTarget
	var fallbackEnvs, fallbackNames []string

	for _, w := range snapshot.Bridge.Workloads {
		if w.Name == "" {
			continue
		}
		appUID, synced := workloadApp[w.UID]
		if synced {
			if repos := appRepos[appUID]; len(repos) > 0 {
				workloadRepos[w.UID] = repos
				allRepoIDs = append(allRepoIDs, repos...)
				continue
			}
			// Synced app had zero ingested source repos (e.g. external chart):
			// eligible for environment-indexed exact-name fallback without
			// inflating skip counts when no WorkloadInstance exists.
			env, bound := snapshot.Bridge.NamespaceEnvironments[ClusterNamespace{w.ClusterID, w.Namespace}]
			if probes := probeEnvironmentsForWorkload(w.ClusterID, env, bound, false); len(probes) > 0 {
				fallbackWorkloads = append(fallbackWorkloads, fallbackBindTarget{workload: w, countSkip: false})
				fallbackEnvs = append(fallbackEnvs, probes...)
				fallbackNames = append(fallbackNames, w.Name)
			}
			continue
		}
		// Unsynced workload: only GitOps-tracked workloads whose Argo CD
		// reference was not ambiguous, not refused as an unpinned opaque
		// external cluster URL, and does not conflict with cluster_id may fall
		// back to exact-name + environment binding.
		if w.ArgoName == "" || syncs.syncAmbiguous[w.UID] || syncs.syncRefused[w.UID] {
			continue
		}
		if !argoNameCompatibleWithCluster(w.ArgoName, w.ClusterID, syncs.knownClusters) {
			continue
		}
		env, bound := snapshot.Bridge.NamespaceEnvironments[ClusterNamespace{w.ClusterID, w.Namespace}]
		exactClusterOnly := w.ArgoMethod == resolutionArgoInstance && !bound
		if probes := probeEnvironmentsForWorkload(w.ClusterID, env, bound, exactClusterOnly); len(probes) > 0 {
			fallbackWorkloads = append(fallbackWorkloads, fallbackBindTarget{
				workload:         w,
				countSkip:        false,
				exactClusterOnly: exactClusterOnly,
			})
			fallbackEnvs = append(fallbackEnvs, probes...)
			fallbackNames = append(fallbackNames, w.Name)
		}
	}

	workloadBoundRepo := map[string]string{}
	if len(workloadRepos) > 0 {
		candidates, err := lookup.LookupWorkloadInstances(ctx, sortedUnique(allRepoIDs), nil, nil)
		if err != nil {
			return lookupError("workload instances", err)
		}
		byRepoName := map[[2]string][]WorkloadInstanceCandidate{}
		for _, c := range candidates {
			key := [2]string{c.RepoID, c.Name}
			byRepoName[key] = append(byRepoName[key], c)
		}

		for _, w := range snapshot.Bridge.Workloads {
			repos, ok := workloadRepos[w.UID]
			if !ok {
				continue
			}
			env, bound := snapshot.Bridge.NamespaceEnvironments[ClusterNamespace{w.ClusterID, w.Namespace}]
			rawPool := map[string]WorkloadInstanceCandidate{}
			for _, repoID := range repos {
				for _, c := range byRepoName[[2]string{repoID, w.Name}] {
					if prior, exists := rawPool[c.InstanceID]; !exists || preferWorkloadCandidate(c, prior) {
						rawPool[c.InstanceID] = c
					}
				}
			}
			pool, mode := filterWorkloadPoolByEnv(rawPool, w.ClusterID, env, bound, true)
			switch len(pool) {
			case 0:
				// Only fall back to the environment index when the syncing app's
				// own repo pool has ZERO candidates for w.Name. If rawPool is
				// non-empty, the syncing repo already owns w.Name in other
				// environments and must not cross-bind an unrelated repo's instance.
				if len(rawPool) == 0 {
					probes := probeEnvironmentsForWorkload(w.ClusterID, env, bound, false)
					if len(probes) > 0 {
						fallbackWorkloads = append(fallbackWorkloads, fallbackBindTarget{workload: w, countSkip: true})
						fallbackEnvs = append(fallbackEnvs, probes...)
						fallbackNames = append(fallbackNames, w.Name)
						continue
					}
				}
				set.skip(skipUnresolved)
			case 1:
				var winner WorkloadInstanceCandidate
				for _, c := range pool {
					winner = c
				}
				method := resolutionRepoWorkloadName
				if winner.Via == WorkloadInstanceViaDeploymentSource {
					method = resolutionDeployRepoWorkload
				}
				switch mode {
				case envMatchNamespace:
					// Namespace label match uses the base resolution method without a suffix.
				case envMatchCluster:
					method += resolutionEnvClusterSuffix
				case envMatchUnbound:
					method += resolutionEnvUnboundSuffix
				}
				set.add(relBindsLiveWorkload, workloadLabel, w.UID, workloadInstanceLabel, winner.InstanceID,
					method, winner.RepoID+"/"+w.Name, optionalString(w.ClusterID))
				workloadBoundRepo[w.UID] = winner.RepoID
			default:
				set.skip(skipAmbiguous)
			}
		}
	}

	if err := resolveBindsLiveWorkloadFallback(ctx, lookup, snapshot, fallbackWorkloads, fallbackEnvs, fallbackNames, workloadBoundRepo, set); err != nil {
		return err
	}

	emitWorkloadOwnership(snapshot, workloadApp, appRepos, appAmbiguous, workloadBoundRepo, set)
	return nil
}

func resolveBindsLiveWorkloadFallback(
	ctx context.Context,
	lookup CrossScopeLookup,
	snapshot Snapshot,
	fallbackWorkloads []fallbackBindTarget,
	fallbackEnvs []string,
	fallbackNames []string,
	workloadBoundRepo map[string]string,
	set *bridgeSet,
) error {
	if len(fallbackWorkloads) == 0 {
		return nil
	}
	envCandidates, err := lookup.LookupWorkloadInstances(ctx, nil, sortedUnique(fallbackEnvs), sortedUnique(fallbackNames))
	if err != nil {
		return lookupError("workload instances by environment", err)
	}
	byName := map[string][]WorkloadInstanceCandidate{}
	for _, c := range envCandidates {
		byName[c.Name] = append(byName[c.Name], c)
	}
	for _, target := range fallbackWorkloads {
		w := target.workload
		env, bound := snapshot.Bridge.NamespaceEnvironments[ClusterNamespace{w.ClusterID, w.Namespace}]
		rawPool := map[string]WorkloadInstanceCandidate{}
		for _, c := range byName[w.Name] {
			if prior, exists := rawPool[c.InstanceID]; !exists || preferWorkloadCandidate(c, prior) {
				rawPool[c.InstanceID] = c
			}
		}
		var pool map[string]WorkloadInstanceCandidate
		if target.exactClusterOnly {
			pool = filterWorkloadPoolByExactCluster(rawPool, w.ClusterID)
		} else {
			pool, _ = filterWorkloadPoolByEnv(rawPool, w.ClusterID, env, bound, false)
		}
		switch len(pool) {
		case 0:
			if target.countSkip {
				set.skip(skipUnresolved)
			}
		case 1:
			var winner WorkloadInstanceCandidate
			for _, c := range pool {
				winner = c
			}
			matchKey := winner.Environment + "/" + w.Name
			if winner.RepoID != "" {
				matchKey = winner.RepoID + "/" + w.Name
			}
			set.add(relBindsLiveWorkload, workloadLabel, w.UID, workloadInstanceLabel, winner.InstanceID,
				resolutionWorkloadNameEnv, matchKey, optionalString(w.ClusterID))
			workloadBoundRepo[w.UID] = winner.RepoID
		default:
			if target.countSkip {
				set.skip(skipAmbiguous)
			}
		}
	}
	return nil
}

func filterWorkloadPoolByExactCluster(
	pool map[string]WorkloadInstanceCandidate,
	clusterID string,
) map[string]WorkloadInstanceCandidate {
	trimmedCluster := strings.TrimSpace(clusterID)
	if len(pool) == 0 || trimmedCluster == "" {
		return nil
	}
	exact := map[string]WorkloadInstanceCandidate{}
	for id, c := range pool {
		if strings.EqualFold(strings.TrimSpace(c.Environment), trimmedCluster) {
			exact[id] = c
		}
	}
	return exact
}

// emitWorkloadOwnership derives one ownership row per bound or synced workload
// (#13488, #13679). A unique BINDS_LIVE_WORKLOAD winner wins first — whether
// resolved from the syncing application's repository pool or via exact-name
// environment binding — disambiguating multi-source/ambiguous-key applications
// and covering split-hub spokes whose hub collector is unavailable. Otherwise
// the syncing application must resolve to exactly one repository with no
// ambiguous key. Nothing propagates through OWNS_WORKLOAD.
func emitWorkloadOwnership(
	snapshot Snapshot,
	workloadApp map[string]string,
	appRepos map[string][]string,
	appAmbiguous map[string]bool,
	workloadBoundRepo map[string]string,
	set *bridgeSet,
) {
	for _, w := range snapshot.Bridge.Workloads {
		appUID, synced := workloadApp[w.UID]
		if winnerRepo := workloadBoundRepo[w.UID]; winnerRepo != "" {
			set.addOwnership(k8sstore.OwnershipRow{
				ClusterID: w.ClusterID, ObjectID: w.UID, OwningRepoID: winnerRepo,
				OwnershipSource: OwnershipSourceBindsLiveWorkload, GitOpsApplicationUID: appUID,
			})
			continue
		}
		if !synced {
			continue
		}
		switch repos := appRepos[appUID]; {
		case appAmbiguous[appUID]:
			set.skipOwnership(ownershipSkipAmbiguous)
		case len(repos) > 1:
			set.skipOwnership(ownershipSkipMultiRepo)
		case len(repos) == 1:
			set.addOwnership(k8sstore.OwnershipRow{
				ClusterID: w.ClusterID, ObjectID: w.UID, OwningRepoID: repos[0],
				OwnershipSource: OwnershipSourceGitOpsDeploysFrom, GitOpsApplicationUID: appUID,
			})
		}
	}
}
