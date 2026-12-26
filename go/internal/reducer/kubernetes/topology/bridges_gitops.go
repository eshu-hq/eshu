// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/packages/source"
)

// resolveGitOpsBridges links each GitOps application to the one repository
// whose canonical remote URL equals its source URL (DEPLOYS_FROM), then links
// each workload an Argo CD application syncs to the declared WorkloadInstance
// of that repository with the same name (BINDS_LIVE_WORKLOAD).
func resolveGitOpsBridges(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot, set *bridgeSet) error {
	appRepo, err := resolveDeploysFrom(ctx, lookup, snapshot, set)
	if err != nil {
		return err
	}
	return resolveBindsLiveWorkload(ctx, lookup, snapshot, appRepo, set)
}

func resolveDeploysFrom(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot, set *bridgeSet) (map[string]string, error) {
	type app struct {
		row map[string]any
		key string
	}
	var apps []app
	for _, row := range snapshot.Nodes[gitOpsApplicationLabel] {
		url := rowString(row, "repo_url")
		// An ApplicationSet template URL with a generator placeholder names
		// no single repository. Credential stripping re-encodes the braces.
		if url == "" || strings.Contains(url, "{{") || strings.Contains(strings.ToLower(url), "%7b%7b") {
			continue
		}
		if key := source.CanonicalURLKey(url); key != "" {
			apps = append(apps, app{row, key})
		}
	}
	appRepo := map[string]string{}
	if len(apps) == 0 {
		return appRepo, nil
	}
	envelopes, err := lookup.ListActiveRepositoryFacts(ctx)
	if err != nil {
		return nil, lookupError("repositories", err)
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
	for _, a := range apps {
		ids := slices.Sorted(maps.Keys(byKey[a.key]))
		switch len(ids) {
		case 0:
			set.skip(skipUnresolved)
		case 1:
			uid := rowString(a.row, "uid")
			set.add(relDeploysFrom, gitOpsApplicationLabel, uid, repositoryLabel, ids[0], resolutionGitOpsRepoURL, a.key,
				optionalString(rowString(a.row, "cluster_id")))
			appRepo[uid] = ids[0]
		default:
			set.skip(skipAmbiguous)
		}
	}
	return appRepo, nil
}

// resolveBindsLiveWorkload follows the #12231 arbiter ruling (Q2): candidates
// are the WorkloadInstances whose repo_id is the application's repository or
// whose DEPLOYMENT_SOURCE is that repository, deduped on instance id with the
// repo_id path taking precedence. Names match exactly. A bound namespace
// environment must match the instance environment, with no name-only
// fallback; an unbound namespace binds a unique name match under a method
// carrying the _env_unbound suffix.
func resolveBindsLiveWorkload(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot, appRepo map[string]string, set *bridgeSet) error {
	workloadRepo := map[string]string{}
	for _, edge := range snapshot.Edges {
		if rowString(edge, "relationship_type") != relSyncsResource {
			continue
		}
		if repo, ok := appRepo[rowString(edge, "source_uid")]; ok {
			workloadRepo[rowString(edge, "target_uid")] = repo
		}
	}
	if len(workloadRepo) == 0 {
		return nil
	}
	repoIDs := make([]string, 0, len(workloadRepo))
	for _, repo := range workloadRepo {
		repoIDs = append(repoIDs, repo)
	}
	candidates, err := lookup.LookupWorkloadInstances(ctx, sortedUnique(repoIDs))
	if err != nil {
		return lookupError("workload instances", err)
	}
	byRepoName := map[[2]string]map[string]WorkloadInstanceCandidate{}
	for _, c := range candidates {
		key := [2]string{c.RepoID, c.Name}
		if byRepoName[key] == nil {
			byRepoName[key] = map[string]WorkloadInstanceCandidate{}
		}
		if prior, ok := byRepoName[key][c.InstanceID]; ok && prior.Via == WorkloadInstanceViaRepoID {
			continue
		}
		byRepoName[key][c.InstanceID] = c
	}
	for _, w := range snapshot.Bridge.Workloads {
		repo, ok := workloadRepo[w.UID]
		if !ok || w.Name == "" {
			continue
		}
		pool := byRepoName[[2]string{repo, w.Name}]
		env, bound := snapshot.Bridge.NamespaceEnvironments[ClusterNamespace{w.ClusterID, w.Namespace}]
		var matches []WorkloadInstanceCandidate
		for _, id := range slices.Sorted(maps.Keys(pool)) {
			if !bound || pool[id].Environment == env {
				matches = append(matches, pool[id])
			}
		}
		switch len(matches) {
		case 0:
			set.skip(skipUnresolved)
		case 1:
			method := resolutionRepoWorkloadName
			if matches[0].Via == WorkloadInstanceViaDeploymentSource {
				method = resolutionDeployRepoWorkload
			}
			if !bound {
				method += resolutionEnvUnboundSuffix
			}
			set.add(relBindsLiveWorkload, workloadLabel, w.UID, workloadInstanceLabel, matches[0].InstanceID, method,
				repo+"/"+w.Name, optionalString(w.ClusterID))
		default:
			set.skip(skipAmbiguous)
		}
	}
	return nil
}
