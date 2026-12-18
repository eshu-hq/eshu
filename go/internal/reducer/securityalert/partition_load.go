// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// Trigger-load paths reported on the pass completion log as trigger_load.
const (
	// triggerLoadPartitionIndexed is the indexed per-partition alert read.
	triggerLoadPartitionIndexed = "partition_indexed"
	// triggerLoadGenerationKinds is the kind-filtered whole-generation read.
	triggerLoadGenerationKinds = "generation_kinds"
)

// Manifest-dependency load paths reported on the pass completion log as
// manifest_load (#12989).
const (
	// manifestLoadRepositoryScoped is the repository-scope-indexed manifest read.
	manifestLoadRepositoryScoped = "repository_scoped"
	// manifestLoadPackageFleet is the fleet-wide (package_manager, entity_name) read.
	manifestLoadPackageFleet = "package_fleet"
	// manifestLoadNone indicates no manifest dependency query was needed.
	manifestLoadNone = "none"
)

// activeRepositoryManifestDependencyFactLoader is the optional scope-first
// manifest dependency read (#12989). Declared locally for the same reason as
// activeRepositoryFactLoader and activePackageManifestDependencyFactLoader.
type activeRepositoryManifestDependencyFactLoader interface {
	ListActivePackageManifestDependencyFactsByScopes(
		ctx context.Context,
		scopeIDs []string,
	) ([]facts.Envelope, error)
}

// partitionedSecurityAlertFactLoader is the optional indexed read for a
// partitioned pass that excludes unscoped alerts (#12962). It returns the
// security_alert.repository_alert facts, live and tombstoned, of one scope
// generation whose payload repository_id is in repositoryIDs, in the same
// observed_at, fact_id order as the kind-filtered generation read. It is
// declared locally for the same reason as activeRepositoryFactLoader.
type partitionedSecurityAlertFactLoader interface {
	ListSecurityAlertPartitionFacts(
		ctx context.Context,
		scopeID string,
		generationID string,
		repositoryIDs []string,
	) ([]facts.Envelope, error)
}

// sortedRepositoryIDs returns the partition's repository ids in ascending
// order, so the loader binds a deterministic array.
func (p securityAlertPartitionSpec) sortedRepositoryIDs() []string {
	ids := make([]string, 0, len(p.allowedRepositories))
	for id := range p.allowedRepositories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// loadTriggerEnvelopes loads the trigger facts of one pass, already restricted
// to the intent's partition, and names the read it used.
//
// A partitioned pass that excludes unscoped alerts admits only
// security_alert.repository_alert facts whose repository_id is in its set:
// filterEnvelopesForPartition drops every package registry fact and every
// alert of another repository. When the loader offers the indexed partition
// read, the pass reads only those alerts instead of the whole generation's
// trigger kinds, which every partition of the generation used to re-read
// (#12962). The partition filter still runs on the indexed result, so the
// read can only narrow what the pass admits, never widen it.
//
// Partition 0 (which also owns unscoped alerts and package registry facts),
// an unpartitioned intent, and a loader without the indexed read keep the
// kind-filtered generation read plus the in-memory partition filter.
func (h SecurityAlertReconciliationHandler) loadTriggerEnvelopes(
	ctx context.Context,
	intent reducercontract.Intent,
	partition securityAlertPartitionSpec,
) ([]facts.Envelope, string, error) {
	if partition.active && !partition.includeUnscopedAlerts {
		if loader, ok := h.FactLoader.(partitionedSecurityAlertFactLoader); ok {
			envelopes, err := loader.ListSecurityAlertPartitionFacts(
				ctx,
				intent.ScopeID,
				intent.GenerationID,
				partition.sortedRepositoryIDs(),
			)
			if err != nil {
				return nil, triggerLoadPartitionIndexed, factload.ClassifyFactLoadError(err)
			}
			return filterEnvelopesForPartition(envelopes, partition), triggerLoadPartitionIndexed, nil
		}
	}
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		securityAlertReconciliationTriggerKinds(),
	)
	if err != nil {
		return nil, triggerLoadGenerationKinds, err
	}
	return filterEnvelopesForPartition(envelopes, partition), triggerLoadGenerationKinds, nil
}

type securityAlertActiveRepo struct {
	RepositoryID   string
	RepositoryName string
	ScopeID        string
}

type securityAlertActiveRepoIndex struct {
	byID          map[string][]string
	byName        map[string][]string
	scopeIDsByID  map[string][]string
	scopeIDsByKey map[string][]string
}

func newSecurityAlertActiveRepoIndex(envelopes []facts.Envelope) securityAlertActiveRepoIndex {
	repos := extractActiveSecurityAlertRepoRecords(envelopes)
	if len(repos) == 0 {
		return securityAlertActiveRepoIndex{}
	}
	idx := securityAlertActiveRepoIndex{
		byID:          make(map[string][]string, len(repos)),
		byName:        make(map[string][]string, len(repos)),
		scopeIDsByID:  make(map[string][]string, len(repos)),
		scopeIDsByKey: make(map[string][]string, len(repos)),
	}
	for _, repo := range repos {
		scopeID := strings.TrimSpace(repo.ScopeID)
		if id := strings.TrimSpace(repo.RepositoryID); id != "" {
			idx.byID[id] = append(idx.byID[id], repo.RepositoryID)
			if scopeID != "" {
				idx.scopeIDsByID[id] = append(idx.scopeIDsByID[id], scopeID)
			}
		}
		if name := normalizeSecurityAlertRepositoryName(repo.RepositoryName); name != "" {
			idx.byName[name] = append(idx.byName[name], repo.RepositoryID)
			if scopeID != "" {
				idx.scopeIDsByKey[name] = append(idx.scopeIDsByKey[name], scopeID)
			}
		}
	}
	return idx
}

func (idx securityAlertActiveRepoIndex) matchingIDs(alertRepoID, alertRepoName string) []string {
	var out []string
	if id := strings.TrimSpace(alertRepoID); id != "" {
		out = append(out, idx.byID[id]...)
	}
	if name := normalizeSecurityAlertRepositoryName(alertRepoName); name != "" {
		out = append(out, idx.byName[name]...)
	}
	return out
}

func (idx securityAlertActiveRepoIndex) matchingScopeIDs(alertRepoID, alertRepoName string) []string {
	var out []string
	if id := strings.TrimSpace(alertRepoID); id != "" {
		out = append(out, idx.scopeIDsByID[id]...)
	}
	if name := normalizeSecurityAlertRepositoryName(alertRepoName); name != "" {
		out = append(out, idx.scopeIDsByKey[name]...)
	}
	return out
}

func extractActiveSecurityAlertRepositories(envelopes []facts.Envelope) []SecurityAlertConsumption {
	records := extractActiveSecurityAlertRepoRecords(envelopes)
	repos := make([]SecurityAlertConsumption, 0, len(records))
	for _, record := range records {
		repos = append(repos, SecurityAlertConsumption{
			RepositoryID:   record.RepositoryID,
			RepositoryName: record.RepositoryName,
		})
	}
	return repos
}

func extractActiveSecurityAlertRepoRecords(envelopes []facts.Envelope) []securityAlertActiveRepo {
	var repos []securityAlertActiveRepo
	for _, envelope := range envelopes {
		if envelope.FactKind != factload.FactKindRepository || envelope.IsTombstone {
			continue
		}
		repoID := payloadcore.FirstNonBlank(
			payloadcore.PayloadStr(envelope.Payload, "graph_id"),
			payloadcore.PayloadStr(envelope.Payload, "repo_id"),
			payloadcore.PayloadStr(envelope.Payload, "repository_id"),
			payloadcore.RepositoryIDFromReducerScope(envelope.ScopeID),
		)
		if repoID == "" {
			continue
		}
		scopeID := strings.TrimSpace(envelope.ScopeID)
		seenNames := make(map[string]struct{}, 4)
		for _, field := range []string{"name", "repo_slug", "repo_name", "full_name"} {
			candidate := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, field))
			if candidate == "" {
				continue
			}
			key := strings.ToLower(candidate)
			if _, ok := seenNames[key]; ok {
				continue
			}
			seenNames[key] = struct{}{}
			repos = append(repos, securityAlertActiveRepo{
				RepositoryID:   repoID,
				RepositoryName: candidate,
				ScopeID:        scopeID,
			})
		}
		if len(seenNames) == 0 {
			repos = append(repos, securityAlertActiveRepo{
				RepositoryID: repoID,
				ScopeID:      scopeID,
			})
		}
	}
	return repos
}

// securityAlertBatchScopedManifestTargets resolves the active repository scope
// IDs needed for a batch of provider alerts (#12989). It returns scoped=true
// only when the active repository catalog carries scopes and every alert in
// the batch resolves to at least one active repository scope. An unscoped
// alert, an empty catalog, or an alert whose repository is absent from the
// active catalog returns scoped=false so the handler falls back to the fleet
// read instead of risking a false provider_only verdict.
func securityAlertBatchScopedManifestTargets(
	envelopes []facts.Envelope,
	repoIndex securityAlertActiveRepoIndex,
) (scopeIDs []string, scoped bool) {
	alerts := ExtractProviderSecurityAlerts(envelopes)
	if len(alerts) == 0 {
		return nil, false
	}
	var matched []string
	for _, alert := range alerts {
		rawRepoID := strings.TrimSpace(alert.RepositoryID)
		rawRepoName := payloadcore.FirstNonBlank(
			alert.RepositoryName,
			securityAlertRepositoryNameFromID(rawRepoID),
		)
		alertScopes := repoIndex.matchingScopeIDs(rawRepoID, rawRepoName)
		if len(alertScopes) == 0 {
			return nil, false
		}
		matched = append(matched, alertScopes...)
	}
	return payloadcore.UniqueSortedStrings(matched), true
}

// loadActiveSecurityAlertManifestDependencyFacts loads manifest/lockfile
// dependency facts for one alert-triggered reconciliation batch, preferring
// the scope-first repository read whenever the loader supports it and every
// alert in the batch resolves to an active repository scope (#12989). cache,
// when non-nil, avoids re-reading the same repository scope across multiple
// batches of the same pass.
func (h SecurityAlertReconciliationHandler) loadActiveSecurityAlertManifestDependencyFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	repoIndex securityAlertActiveRepoIndex,
	cache map[string][]facts.Envelope,
) ([]facts.Envelope, string, error) {
	if repoLoader, ok := h.FactLoader.(activeRepositoryManifestDependencyFactLoader); ok {
		scopeIDs, scoped := securityAlertBatchScopedManifestTargets(envelopes, repoIndex)
		if scoped {
			var missing []string
			if cache == nil {
				missing = scopeIDs
			} else {
				for _, scopeID := range scopeIDs {
					if _, hit := cache[scopeID]; !hit {
						missing = append(missing, scopeID)
					}
				}
			}
			if len(missing) > 0 {
				fetched, err := repoLoader.ListActivePackageManifestDependencyFactsByScopes(ctx, missing)
				if err != nil {
					return nil, manifestLoadRepositoryScoped, factload.ClassifyFactLoadError(err)
				}
				if cache == nil {
					return fetched, manifestLoadRepositoryScoped, nil
				}
				for _, scopeID := range missing {
					cache[scopeID] = nil
				}
				for _, env := range fetched {
					cache[env.ScopeID] = append(cache[env.ScopeID], env)
				}
			}
			var out []facts.Envelope
			for _, scopeID := range scopeIDs {
				out = append(out, cache[scopeID]...)
			}
			return out, manifestLoadRepositoryScoped, nil
		}
	}
	return h.loadActiveSecurityAlertManifestDependencyFactsFleet(ctx, envelopes)
}

// loadActiveSecurityAlertManifestDependencyFactsFleet loads manifest/lockfile
// dependency facts through the fleet-wide (package_manager, entity_name) read.
// Used as the fallback for unscoped alerts or loaders without the scope-first
// read, and directly for package-registry triggers where the single-package
// filter is already selective (#12989).
func (h SecurityAlertReconciliationHandler) loadActiveSecurityAlertManifestDependencyFactsFleet(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, string, error) {
	loader, ok := h.FactLoader.(activePackageManifestDependencyFactLoader)
	if !ok {
		return nil, manifestLoadNone, nil
	}
	ecosystems, packageNames := securityAlertManifestDependencyFilter(envelopes)
	if len(ecosystems) == 0 || len(packageNames) == 0 {
		return nil, manifestLoadNone, nil
	}
	dependencies, err := loader.ListActivePackageManifestDependencyFacts(ctx, ecosystems, packageNames)
	if err != nil {
		return nil, manifestLoadPackageFleet, factload.ClassifyFactLoadError(err)
	}
	return dependencies, manifestLoadPackageFleet, nil
}
