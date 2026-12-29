// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package alert

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	// targetScopeOrganization is the scope value of an org target, the token
	// the workflow validator and the collector accept.
	targetScopeOrganization = "org"

	// retiredTargetProvider is the fallback provider label used on retirement
	// work items whose target configuration has been removed or renamed (#9071).
	retiredTargetProvider = "retired"

	// MaxRetirementCandidates bounds how many unplanned scopes one scan of
	// one collector instance retires. A larger backlog (an operator shrinking
	// a very large allowlist at once) drains over later scans: a retired scope
	// drops out of the read once its retirement generation activates.
	MaxRetirementCandidates = 1024
)

// ShardScopeReader reads, for one collector instance and its configured org
// targets, the security-alert scopes that still hold a non-retired active
// generation and that the current plan does not contain (#9019, #9071). A
// scope belongs to the read when its stored payload names instanceID or when
// it is a configured org target's base scope_id or a shard scope whose parent
// is that base. Scopes whose active generation carries
// shard.RetirementFreshnessHint or whose org read state has
// repositories_total = 0 are skipped.
type ShardScopeReader interface {
	// RetirementCandidates returns at most limit such scope ids, ordered by
	// scope id. An error fails planning for the instance; it never means
	// "nothing to retire".
	RetirementCandidates(ctx context.Context, instanceID string, baseScopeIDs, plannedScopeIDs []string, limit int) ([]string, error)
}

// plannedScope is one work item the plan creates.
type plannedScope struct {
	scopeID  string
	provider string
	// retire marks a retirement of a scope the partition no longer plans.
	retire bool
}

func expandSecurityAlertTargets(
	targets []securityAlertTargetConfiguration,
) (scopes []plannedScope, providerByBase map[string]string, bases []string, shardTotal int) {
	scopes = make([]plannedScope, 0, len(targets))
	providerByBase = make(map[string]string, len(targets))
	for _, target := range targets {
		providerByBase[target.ScopeID] = target.Provider
		if target.Scope != targetScopeOrganization {
			scopes = append(scopes, plannedScope{scopeID: target.ScopeID, provider: target.Provider})
			continue
		}
		leaves := shard.Partition(target.ScopeID, target.Organization, target.AllowedRepositories)
		for _, leaf := range leaves {
			scopes = append(scopes, plannedScope{scopeID: leaf.ScopeID, provider: target.Provider})
		}
		if len(leaves) > 1 {
			shardTotal += len(leaves)
		}
		bases = append(bases, target.ScopeID)
	}
	return scopes, providerByBase, bases, shardTotal
}

// plannedScopes expands every target into the scopes it is planned as and
// appends one retirement per unplanned scope owned by this instance or one of
// its org targets, excluding the union of planned scopes across all enabled
// security-alert instances.
func (p WorkPlanner) plannedScopes(
	ctx context.Context,
	instance workflow.CollectorInstance,
	targets []securityAlertTargetConfiguration,
	allPlannedScopeIDs []string,
	skipRetirements bool,
) ([]plannedScope, error) {
	scopes, providerByBase, bases, shardTotal := expandSecurityAlertTargets(targets)
	if p.ShardScopes == nil {
		if len(bases) > 0 {
			return nil, fmt.Errorf("security alert planner requires a shard scope reader for org targets")
		}
		return scopes, nil
	}
	if skipRetirements {
		return scopes, nil
	}
	excludePlanned := mergedPlannedScopeIDs(scopes, allPlannedScopeIDs)
	slices.Sort(bases)
	candidates, err := p.ShardScopes.RetirementCandidates(
		ctx,
		strings.TrimSpace(instance.InstanceID),
		bases,
		excludePlanned,
		MaxRetirementCandidates,
	)
	if err != nil {
		return nil, fmt.Errorf("read security alert org target scopes for retirement: %w", err)
	}
	retire := retirementScopes(candidates, excludePlanned, providerByBase)
	if len(retire) >= MaxRetirementCandidates {
		retire = retire[:MaxRetirementCandidates]
		p.logRetirementBound(instance, len(bases))
	}
	p.logRetirements(instance, len(bases), shardTotal, len(retire))
	return append(scopes, retire...), nil
}

func mergedPlannedScopeIDs(scopes []plannedScope, extra []string) []string {
	merged := make([]string, 0, len(scopes)+len(extra))
	for _, s := range scopes {
		if id := strings.TrimSpace(s.scopeID); id != "" {
			merged = append(merged, id)
		}
	}
	for _, id := range extra {
		if id = strings.TrimSpace(id); id != "" {
			merged = append(merged, id)
		}
	}
	slices.Sort(merged)
	return slices.Compact(merged)
}

// retirementScopes keeps the non-planned candidates once each, ordered by
// scope id. A candidate whose base target is still configured keeps that
// target's provider; a candidate whose target configuration was removed or
// renamed falls back to retiredTargetProvider ("retired").
func retirementScopes(candidates, planned []string, providerByBase map[string]string) []plannedScope {
	seen := map[string]struct{}{}
	out := make([]plannedScope, 0, len(candidates))
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if _, dup := seen[candidate]; dup || candidate == "" {
			continue
		}
		if _, found := slices.BinarySearch(planned, candidate); found {
			continue
		}
		base := candidate
		if parsed, _, ok := shard.ParseScopeID(candidate); ok {
			base = parsed
		}
		provider := providerByBase[base]
		if provider == "" {
			provider = retiredTargetProvider
		}
		seen[candidate] = struct{}{}
		out = append(out, plannedScope{scopeID: candidate, provider: provider, retire: true})
	}
	slices.SortFunc(out, func(a, b plannedScope) int { return strings.Compare(a.scopeID, b.scopeID) })
	return out
}

// logRetirements records one summary per scan that retires anything. It names
// no scope id or repository: the counts and the instance are what an operator
// needs to see that merges and splits are being cleaned up.
func (p WorkPlanner) logRetirements(instance workflow.CollectorInstance, orgTargets, shardScopes, retired int) {
	if p.Logger == nil || retired == 0 {
		return
	}
	p.Logger.Info(
		"security alert planner retiring unplanned org target scopes",
		slog.String("collector_instance_id", strings.TrimSpace(instance.InstanceID)),
		slog.Int("org_target_count", orgTargets),
		slog.Int("planned_shard_scope_count", shardScopes),
		slog.Int("retired_scope_count", retired),
	)
}

// logRetirementBound warns that one scan reached MaxRetirementCandidates; the
// rest drain on later scans.
func (p WorkPlanner) logRetirementBound(instance workflow.CollectorInstance, orgTargets int) {
	if p.Logger == nil {
		return
	}
	p.Logger.Warn(
		"security alert planner reached the per-scan retirement bound",
		slog.String("collector_instance_id", strings.TrimSpace(instance.InstanceID)),
		slog.Int("org_target_count", orgTargets),
		slog.Int("retirement_bound", MaxRetirementCandidates),
	)
}
