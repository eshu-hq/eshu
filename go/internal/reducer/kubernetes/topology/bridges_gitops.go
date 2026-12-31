// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/source"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// resolveGitOpsBridges links each tracked live workload to the Argo CD
// Application that syncs it (SYNCS_RESOURCE, unified across single-cluster and
// hub-and-spoke topologies), links each in-snapshot GitOps application to its
// canonical source repositories (DEPLOYS_FROM), and links each synced workload
// to the declared WorkloadInstance reachable from its syncing application's
// repositories or matching exact workload name and environment
// (BINDS_LIVE_WORKLOAD).
func resolveGitOpsBridges(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot, set *bridgeSet) error {
	syncs, err := resolveArgoSyncs(ctx, lookup, snapshot, set)
	if err != nil {
		return err
	}
	appRepos, appAmbiguous, err := resolveDeploysFrom(ctx, lookup, snapshot, syncs.crossScopeApps, set)
	if err != nil {
		return err
	}
	return resolveBindsLiveWorkload(ctx, lookup, snapshot, syncs, appRepos, appAmbiguous, set)
}

type argoSyncResult struct {
	workloadApp    map[string]string
	syncAmbiguous  map[string]bool
	syncRefused    map[string]bool
	crossScopeApps map[string]ArgoApplicationIdentity
	knownClusters  []string
}

type externalArgoCandidate struct {
	app    ArgoApplicationIdentity
	pinned bool
}

func resolveArgoSyncs(
	ctx context.Context,
	lookup CrossScopeLookup,
	snapshot Snapshot,
	set *bridgeSet,
) (argoSyncResult, error) {
	var wantedNames []string
	for _, w := range snapshot.Bridge.Workloads {
		if w.ArgoName != "" {
			wantedNames = append(wantedNames, w.ArgoName)
		}
	}
	wantedNames = sortedUnique(wantedNames)
	if len(wantedNames) == 0 {
		return argoSyncResult{}, nil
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
		return argoSyncResult{}, lookupError("gitops applications", err)
	}
	for uid, app := range decodeCrossScopeArgoApps(envelopes, inSnapshotUIDs) {
		candidates[uid] = app
	}

	sortedUIDs := slices.Sorted(maps.Keys(candidates))
	affinityApps := maps.Clone(candidates)
	if externalServers := unresolvedExternalServers(candidates, sortedUIDs); len(externalServers) > 0 {
		serverEnvelopes, srvErr := lookup.LookupGitOpsApplicationsByDestinationServers(ctx, externalServers)
		if srvErr != nil {
			return argoSyncResult{}, lookupError("gitops applications by destination server", srvErr)
		}
		for uid, app := range decodeCrossScopeArgoApps(serverEnvelopes, inSnapshotUIDs) {
			if _, exists := affinityApps[uid]; !exists {
				affinityApps[uid] = app
			}
		}
	}
	affinityUIDs := slices.Sorted(maps.Keys(affinityApps))
	serverClusterMap := inferExternalServerClusters(affinityApps, affinityUIDs)
	knownClusters := collectKnownClusterIDs(affinityApps, affinityUIDs, snapshot.Bridge.Workloads)

	workloadApp := map[string]string{}
	syncAmbiguous := map[string]bool{}
	syncRefused := map[string]bool{}
	crossScopeApps := map[string]ArgoApplicationIdentity{}
	for _, w := range snapshot.Bridge.Workloads {
		if w.ArgoName == "" {
			continue
		}
		var explicit []ArgoApplicationIdentity
		var external []externalArgoCandidate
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
			destNameCluster := clusterIDFromDestinationName(app.DestinationName)
			if w.ClusterID != "" && destNameCluster != "" && !destinationNameMatchesCluster(destNameCluster, w.ClusterID) {
				continue
			}
			isExplicit := (app.DestinationClusterID != "" && app.DestinationClusterID == w.ClusterID) ||
				(destNameCluster != "" && destinationNameMatchesCluster(destNameCluster, w.ClusterID)) ||
				(app.DestinationServer == "" && destNameCluster == "" && app.ClusterID == w.ClusterID)
			if isExplicit {
				explicit = append(explicit, app)
				continue
			}
			if app.DestinationClusterID == "" && app.DestinationServer != "" && !objects.IsInClusterDestinationServer(app.DestinationServer) {
				if externalAppCompatibleWithCluster(app, w.ClusterID, serverClusterMap, knownClusters) {
					external = append(external, externalArgoCandidate{
						app:    app,
						pinned: externalAppPinnedToCluster(app, w.ClusterID, serverClusterMap, knownClusters),
					})
				}
			}
		}

		matched, method, skipReason := selectMatchedArgoApp(explicit, external, w.ArgoMethod)
		if skipReason != "" {
			if skipReason == skipAmbiguous {
				syncAmbiguous[w.UID] = true
			} else if len(external) > 0 {
				syncRefused[w.UID] = true
			}
			set.skip(skipReason)
			continue
		}

		set.add(relSyncsResource, gitOpsApplicationLabel, matched.UID, workloadLabel, w.UID,
			method, matched.UID+"/"+w.UID, optionalString(w.ClusterID))
		workloadApp[w.UID] = matched.UID
		if _, local := inSnapshotUIDs[matched.UID]; !local {
			crossScopeApps[matched.UID] = matched
		}
	}
	return argoSyncResult{
		workloadApp:    workloadApp,
		syncAmbiguous:  syncAmbiguous,
		syncRefused:    syncRefused,
		crossScopeApps: crossScopeApps,
		knownClusters:  knownClusters,
	}, nil
}

func selectMatchedArgoApp(
	explicit []ArgoApplicationIdentity,
	external []externalArgoCandidate,
	argoMethod string,
) (ArgoApplicationIdentity, string, string) {
	switch {
	case len(explicit) == 1 && len(external) == 0:
		return explicit[0], argoMethod, ""
	case len(explicit) > 1 || (len(explicit) == 1 && len(external) > 0):
		return ArgoApplicationIdentity{}, "", skipAmbiguous
	case len(explicit) == 0 && len(external) == 1:
		if argoMethod == resolutionArgoTracking {
			return external[0].app, resolutionArgoTrackingCrossCluster, ""
		}
		if argoMethod == resolutionArgoInstance && external[0].pinned {
			return external[0].app, resolutionArgoInstanceCrossCluster, ""
		}
		return ArgoApplicationIdentity{}, "", skipUnresolved
	case len(explicit) == 0 && len(external) > 1:
		return ArgoApplicationIdentity{}, "", skipAmbiguous
	default:
		return ArgoApplicationIdentity{}, "", skipUnresolved
	}
}

func decodeCrossScopeArgoApps(envelopes []facts.Envelope, inSnapshotUIDs map[string]struct{}) map[string]ArgoApplicationIdentity {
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
		decoded, decErr := schema.DecodeKubernetesLiveGitOpsApplication(env)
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
		isConcreteArgo := !isExcludedGitOpsApplication(decoded) && isArgoApplicationGVR(deref(decoded.GroupVersionResource))
		extras := objects.ExtractGitOpsExtras(decoded)
		crossSeen[uid] = keyedCrossApp{
			orderKey: key,
			isArgo:   isConcreteArgo,
			app: ArgoApplicationIdentity{
				UID:                  uid,
				ClusterID:            deref(decoded.ClusterID),
				Namespace:            deref(decoded.Namespace),
				Name:                 deref(decoded.Name),
				DestinationServer:    extras.DestinationServer,
				DestinationName:      extras.DestinationName,
				DestinationClusterID: extras.DestinationClusterID,
				SourceRepoURLs:       sortedUnique(extras.SourceRepoURLs),
				Labels:               maps.Clone(decoded.Labels),
			},
		}
	}
	out := map[string]ArgoApplicationIdentity{}
	for _, uid := range slices.Sorted(maps.Keys(crossSeen)) {
		if crossSeen[uid].isArgo {
			out[uid] = crossSeen[uid].app
		}
	}
	return out
}

func unresolvedExternalServers(candidates map[string]ArgoApplicationIdentity, sortedUIDs []string) []string {
	var servers []string
	for _, uid := range sortedUIDs {
		app := candidates[uid]
		if app.DestinationClusterID != "" || clusterIDFromDestinationName(app.DestinationName) != "" {
			continue
		}
		if app.DestinationServer == "" || objects.IsInClusterDestinationServer(app.DestinationServer) {
			continue
		}
		if norm := normalizeServerURL(app.DestinationServer); norm != "" {
			servers = append(servers, norm)
		}
	}
	return sortedUnique(servers)
}

func isTemplateRepoURL(raw string) bool {
	return raw == "" || hasGoTemplate(raw)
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
