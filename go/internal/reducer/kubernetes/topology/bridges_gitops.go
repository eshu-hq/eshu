// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/source"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// resolveGitOpsBridges links each tracked live workload to the Argo CD
// Application that syncs it (SYNCS_RESOURCE, unified across single-cluster and
// hub-and-spoke topologies), links each in-snapshot GitOps application to its
// canonical source repositories (DEPLOYS_FROM), and links each synced workload
// to the declared WorkloadInstance reachable from its syncing application's
// repositories (BINDS_LIVE_WORKLOAD).
func resolveGitOpsBridges(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot, set *bridgeSet) error {
	workloadApp, crossScopeApps, err := resolveArgoSyncs(ctx, lookup, snapshot, set)
	if err != nil {
		return err
	}
	appRepos, appAmbiguous, err := resolveDeploysFrom(ctx, lookup, snapshot, crossScopeApps, set)
	if err != nil {
		return err
	}
	return resolveBindsLiveWorkload(ctx, lookup, snapshot, workloadApp, appRepos, appAmbiguous, set)
}

func resolveArgoSyncs(
	ctx context.Context,
	lookup CrossScopeLookup,
	snapshot Snapshot,
	set *bridgeSet,
) (map[string]string, map[string]ArgoApplicationIdentity, error) {
	var wantedNames []string
	for _, w := range snapshot.Bridge.Workloads {
		if w.ArgoName != "" {
			wantedNames = append(wantedNames, w.ArgoName)
		}
	}
	wantedNames = sortedUnique(wantedNames)
	if len(wantedNames) == 0 {
		return nil, nil, nil
	}

	inSnapshotUIDs := map[string]struct{}{}
	for _, row := range snapshot.Nodes[gitOpsApplicationLabel] {
		if uid := rowString(row, "uid"); uid != "" {
			inSnapshotUIDs[uid] = struct{}{}
		}
	}
	candidates := map[string]ArgoApplicationIdentity{}
	for _, app := range snapshot.Bridge.ArgoApps {
		candidates[app.UID] = app
		inSnapshotUIDs[app.UID] = struct{}{}
	}

	envelopes, err := lookup.LookupGitOpsApplications(ctx, wantedNames)
	if err != nil {
		return nil, nil, lookupError("gitops applications", err)
	}
	type keyedCrossApp struct {
		orderKey string
		isArgo   bool
		app      ArgoApplicationIdentity
	}
	crossSeen := map[string]keyedCrossApp{}
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		decoded, decErr := schemadecode.DecodeKubernetesLiveGitOpsApplication(env)
		if decErr != nil {
			continue
		}
		uid := strings.TrimSpace(decoded.ObjectID)
		if uid == "" {
			continue
		}
		if _, local := inSnapshotUIDs[uid]; local {
			continue
		}
		key := orderKey(env)
		if prior, ok := crossSeen[uid]; ok && prior.orderKey >= key {
			continue
		}
		extras := objects.ExtractGitOpsExtras(decoded)
		crossSeen[uid] = keyedCrossApp{
			orderKey: key,
			isArgo:   isArgoApplicationGVR(deref(decoded.GroupVersionResource)),
			app: ArgoApplicationIdentity{
				UID:                  uid,
				ClusterID:            deref(decoded.ClusterID),
				Namespace:            deref(decoded.Namespace),
				Name:                 deref(decoded.Name),
				DestinationServer:    extras.DestinationServer,
				DestinationName:      extras.DestinationName,
				DestinationClusterID: extras.DestinationClusterID,
				SourceRepoURLs:       sortedUnique(extras.SourceRepoURLs),
			},
		}
	}
	for _, uid := range slices.Sorted(maps.Keys(crossSeen)) {
		if crossSeen[uid].isArgo {
			candidates[uid] = crossSeen[uid].app
		}
	}

	sortedUIDs := slices.Sorted(maps.Keys(candidates))
	workloadApp := map[string]string{}
	crossScopeApps := map[string]ArgoApplicationIdentity{}
	for _, w := range snapshot.Bridge.Workloads {
		if w.ArgoName == "" {
			continue
		}
		var explicit, external []ArgoApplicationIdentity
		for _, uid := range sortedUIDs {
			app := candidates[uid]
			if app.Name != w.ArgoName {
				continue
			}
			if w.ArgoNamespace != "" && app.Namespace != w.ArgoNamespace {
				continue
			}
			if app.DestinationClusterID != "" && app.DestinationClusterID != w.ClusterID {
				continue
			}
			isExplicit := (app.DestinationClusterID != "" && app.DestinationClusterID == w.ClusterID) ||
				(app.DestinationName != "" && app.DestinationName == w.ClusterID) ||
				(app.DestinationServer == "" && app.DestinationClusterID == "" && app.DestinationName == "" && app.ClusterID == w.ClusterID)
			if isExplicit {
				explicit = append(explicit, app)
				continue
			}
			if app.DestinationClusterID == "" && app.DestinationServer != "" && !objects.IsInClusterDestinationServer(app.DestinationServer) {
				external = append(external, app)
			}
		}

		var matched ArgoApplicationIdentity
		var method string
		switch {
		case len(explicit) == 1 && len(external) == 0:
			matched, method = explicit[0], w.ArgoMethod
		case len(explicit) > 1 || (len(explicit) == 1 && len(external) > 0):
			set.skip(skipAmbiguous)
			continue
		case len(explicit) == 0 && len(external) == 1:
			if w.ArgoMethod != resolutionArgoTracking {
				set.skip(skipUnresolved)
				continue
			}
			matched, method = external[0], resolutionArgoTrackingCrossCluster
		case len(explicit) == 0 && len(external) > 1:
			set.skip(skipAmbiguous)
			continue
		default:
			set.skip(skipUnresolved)
			continue
		}

		set.add(relSyncsResource, gitOpsApplicationLabel, matched.UID, workloadLabel, w.UID,
			method, matched.UID+"/"+w.UID, optionalString(w.ClusterID))
		workloadApp[w.UID] = matched.UID
		if _, local := inSnapshotUIDs[matched.UID]; !local {
			crossScopeApps[matched.UID] = matched
		}
	}
	return workloadApp, crossScopeApps, nil
}

func isTemplateRepoURL(raw string) bool {
	return raw == "" || strings.Contains(raw, "{{") || strings.Contains(strings.ToLower(raw), "%7b%7b")
}

func canonicalRepoKeys(urls []string) []string {
	var keys []string
	for _, raw := range urls {
		// An ApplicationSet or multi-source template URL with a generator
		// placeholder names no single repository. Credential stripping
		// re-encodes the braces.
		if isTemplateRepoURL(raw) {
			continue
		}
		if key := source.CanonicalURLKey(raw); key != "" {
			keys = append(keys, key)
		}
	}
	return sortedUnique(keys)
}

// resolveDeploysFrom returns each application's resolved repositories and,
// per application, whether any canonical source key matched two or more
// repositories (ambiguousKey). An unresolved key (an un-ingested external
// chart repository) is tolerated and never sets the flag. Local
// applications also emit their deploys_from ownership row here (#13488).
func resolveDeploysFrom(
	ctx context.Context,
	lookup CrossScopeLookup,
	snapshot Snapshot,
	crossScopeApps map[string]ArgoApplicationIdentity,
	set *bridgeSet,
) (map[string][]string, map[string]bool, error) {
	type localApp struct {
		uid       string
		clusterID string
		keys      []string
	}
	var locals []localApp
	for _, row := range snapshot.Nodes[gitOpsApplicationLabel] {
		urls := append([]string(nil), rowStrings(row, "source_repo_urls")...)
		if single := rowString(row, "repo_url"); single != "" {
			urls = append(urls, single)
		}
		keys := canonicalRepoKeys(urls)
		if len(keys) == 0 {
			continue
		}
		locals = append(locals, localApp{
			uid:       rowString(row, "uid"),
			clusterID: rowString(row, "cluster_id"),
			keys:      keys,
		})
	}

	type crossApp struct {
		uid  string
		keys []string
	}
	var crosses []crossApp
	for _, uid := range slices.Sorted(maps.Keys(crossScopeApps)) {
		keys := canonicalRepoKeys(crossScopeApps[uid].SourceRepoURLs)
		if len(keys) == 0 {
			continue
		}
		crosses = append(crosses, crossApp{uid: uid, keys: keys})
	}

	appRepos := map[string][]string{}
	appAmbiguous := map[string]bool{}
	if len(locals) == 0 && len(crosses) == 0 {
		return appRepos, appAmbiguous, nil
	}

	envelopes, err := lookup.ListActiveRepositoryFacts(ctx)
	if err != nil {
		return nil, nil, lookupError("repositories", err)
	}
	byKey := map[string]map[string]struct{}{}
	for _, repo := range source.ExtractRepositories(envelopes) {
		if repo.Tombstone || strings.TrimSpace(repo.RepositoryID) == "" {
			continue
		}
		key := source.CanonicalURLKey(repo.RemoteURL)
		if key == "" {
			continue
		}
		if byKey[key] == nil {
			byKey[key] = map[string]struct{}{}
		}
		byKey[key][strings.TrimSpace(repo.RepositoryID)] = struct{}{}
	}

	for _, a := range locals {
		var resolved []string
		ambiguousKey := false
		for _, key := range a.keys {
			ids := slices.Sorted(maps.Keys(byKey[key]))
			switch len(ids) {
			case 0:
				set.skip(skipUnresolved)
			case 1:
				set.add(relDeploysFrom, gitOpsApplicationLabel, a.uid, repositoryLabel, ids[0],
					resolutionGitOpsRepoURL, key, optionalString(a.clusterID))
				resolved = append(resolved, ids[0])
			default:
				ambiguousKey = true
				set.skip(skipAmbiguous)
			}
		}
		if ambiguousKey {
			appAmbiguous[a.uid] = true
		}
		repos := sortedUnique(resolved)
		if len(repos) > 0 {
			appRepos[a.uid] = repos
		}
		switch {
		case ambiguousKey:
			set.skipOwnership(ownershipSkipAmbiguous)
		case len(repos) > 1:
			set.skipOwnership(ownershipSkipMultiRepo)
		case len(repos) == 1:
			set.addOwnership(k8sstore.OwnershipRow{
				ClusterID: a.clusterID, ObjectID: a.uid, OwningRepoID: repos[0],
				OwnershipSource: OwnershipSourceDeploysFrom, GitOpsApplicationUID: a.uid,
			})
		}
	}

	// Cross-scope matched hub apps resolve their source repositories in memory
	// only to feed spoke BINDS_LIVE_WORKLOAD; the hub scope owns DEPLOYS_FROM.
	for _, a := range crosses {
		var resolved []string
		for _, key := range a.keys {
			ids := slices.Sorted(maps.Keys(byKey[key]))
			switch {
			case len(ids) == 1:
				resolved = append(resolved, ids[0])
			case len(ids) >= 2:
				appAmbiguous[a.uid] = true
			}
		}
		if repos := sortedUnique(resolved); len(repos) > 0 {
			appRepos[a.uid] = repos
		}
	}
	return appRepos, appAmbiguous, nil
}

func preferWorkloadCandidate(next, prior WorkloadInstanceCandidate) bool {
	if next.Via != prior.Via {
		return next.Via == WorkloadInstanceViaRepoID
	}
	return next.RepoID < prior.RepoID
}

// resolveBindsLiveWorkload follows the #12231 and #13458 arbiter rulings:
// strictly gated on a resolved SYNCS_RESOURCE edge, candidates are the
// WorkloadInstances reachable from any of the syncing application's resolved
// repositories by repo_id or DEPLOYMENT_SOURCE, combined and deduped on
// InstanceID with repo_id taking precedence (and smallest RepoID tie-breaking
// equal paths). Names match exactly. A bound namespace environment must match
// the instance environment, with no name-only fallback; an unbound namespace
// binds a unique name match under a method carrying the _env_unbound suffix.
// More than one distinct InstanceID fails closed as ambiguous.
func resolveBindsLiveWorkload(
	ctx context.Context,
	lookup CrossScopeLookup,
	snapshot Snapshot,
	workloadApp map[string]string,
	appRepos map[string][]string,
	appAmbiguous map[string]bool,
	set *bridgeSet,
) error {
	workloadRepos := map[string][]string{}
	var allRepoIDs []string
	for _, w := range snapshot.Bridge.Workloads {
		appUID, ok := workloadApp[w.UID]
		if !ok || w.Name == "" {
			continue
		}
		repos := appRepos[appUID]
		if len(repos) == 0 {
			continue
		}
		workloadRepos[w.UID] = repos
		allRepoIDs = append(allRepoIDs, repos...)
	}
	workloadBoundRepo := map[string]string{}
	if len(workloadRepos) == 0 {
		emitWorkloadOwnership(snapshot, workloadApp, appRepos, appAmbiguous, workloadBoundRepo, set)
		return nil
	}
	candidates, err := lookup.LookupWorkloadInstances(ctx, sortedUnique(allRepoIDs))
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
		pool := map[string]WorkloadInstanceCandidate{}
		for _, repoID := range repos {
			for _, c := range byRepoName[[2]string{repoID, w.Name}] {
				if bound && c.Environment != env {
					continue
				}
				if prior, exists := pool[c.InstanceID]; !exists || preferWorkloadCandidate(c, prior) {
					pool[c.InstanceID] = c
				}
			}
		}
		switch len(pool) {
		case 0:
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
			if !bound {
				method += resolutionEnvUnboundSuffix
			}
			set.add(relBindsLiveWorkload, workloadLabel, w.UID, workloadInstanceLabel, winner.InstanceID,
				method, winner.RepoID+"/"+w.Name, optionalString(w.ClusterID))
			workloadBoundRepo[w.UID] = winner.RepoID
		default:
			set.skip(skipAmbiguous)
		}
	}
	emitWorkloadOwnership(snapshot, workloadApp, appRepos, appAmbiguous, workloadBoundRepo, set)
	return nil
}

// emitWorkloadOwnership derives one ownership row per synced workload
// (#13488). A unique BINDS_LIVE_WORKLOAD winner wins first, disambiguating
// even a multi-source or ambiguous-key application; otherwise the syncing
// application must resolve to exactly one repository with no ambiguous
// key. Nothing propagates through OWNS_WORKLOAD: only workloads with a
// direct SYNCS_RESOURCE (workloadApp) are considered.
func emitWorkloadOwnership(
	snapshot Snapshot,
	workloadApp map[string]string,
	appRepos map[string][]string,
	appAmbiguous map[string]bool,
	workloadBoundRepo map[string]string,
	set *bridgeSet,
) {
	for _, w := range snapshot.Bridge.Workloads {
		appUID, ok := workloadApp[w.UID]
		if !ok {
			continue
		}
		if winnerRepo, bound := workloadBoundRepo[w.UID]; bound && winnerRepo != "" {
			// The winner came from the syncing app's repo pool by
			// construction; keep the graph-reproducibility invariant
			// explicit before stamping it as the owner.
			if slices.Contains(appRepos[appUID], winnerRepo) {
				set.addOwnership(k8sstore.OwnershipRow{
					ClusterID: w.ClusterID, ObjectID: w.UID, OwningRepoID: winnerRepo,
					OwnershipSource: OwnershipSourceBindsLiveWorkload, GitOpsApplicationUID: appUID,
				})
				continue
			}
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
