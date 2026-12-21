// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package alert

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// fakeShardScopes stands in for the Postgres read of the scopes an org target
// already has with a non-retired active generation.
type fakeShardScopes struct {
	scopes     []string
	err        error
	calls      int
	instanceID string
	bases      []string
	planned    []string
	limit      int
}

func (f *fakeShardScopes) RetirementCandidates(_ context.Context, instanceID string, baseScopeIDs, plannedScopeIDs []string, limit int) ([]string, error) {
	f.calls++
	f.instanceID = instanceID
	f.bases = slices.Clone(baseScopeIDs)
	f.planned = slices.Clone(plannedScopeIDs)
	f.limit = limit
	if f.err != nil {
		return nil, f.err
	}
	return slices.Clone(f.scopes), nil
}

func planWithScopes(t *testing.T, reader ShardScopeReader, allowed []string) []workflow.WorkItem {
	t.Helper()
	observedAt := time.Date(2026, time.October, 25, 6, 0, 0, 0, time.UTC)
	_, items, err := (WorkPlanner{ShardScopes: reader}).PlanSecurityAlertWork(t.Context(), shardTestRequest(t, allowed, observedAt))
	if err != nil {
		t.Fatalf("PlanSecurityAlertWork() error = %v", err)
	}
	return items
}

func shardTestRequest(t *testing.T, allowed []string, observedAt time.Time) PlanRequest {
	t.Helper()
	return PlanRequest{
		Instance: workflow.CollectorInstance{
			InstanceID: "security-alert-primary", CollectorKind: scope.CollectorSecurityAlert,
			Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true,
			Configuration: shardTestConfig(t, allowed), LastObservedAt: observedAt, CreatedAt: observedAt, UpdatedAt: observedAt,
		},
		ObservedAt: observedAt,
		PlanKey:    "schedule-20261025T060000Z",
	}
}

func splitItems(items []workflow.WorkItem) (collect, retire []string) {
	for _, item := range items {
		if shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID) {
			retire = append(retire, item.ScopeID)
			continue
		}
		collect = append(collect, item.ScopeID)
	}
	slices.Sort(collect)
	slices.Sort(retire)
	return collect, retire
}

func TestPlannerRetiresTheBaseScopeWhenATargetSplits(t *testing.T) {
	t.Parallel()

	reader := &fakeShardScopes{scopes: []string{shardTestBaseScopeID}}
	collect, retire := splitItems(planWithScopes(t, reader, shardTestRepositories(101)))
	if len(collect) != 2 || slices.Contains(collect, shardTestBaseScopeID) {
		t.Fatalf("collection scopes = %v, want two shard scopes", collect)
	}
	if !slices.Equal(retire, []string{shardTestBaseScopeID}) {
		t.Fatalf("retired scopes = %v, want the base scope", retire)
	}
	if !slices.Equal(reader.bases, []string{shardTestBaseScopeID}) || reader.limit != MaxRetirementCandidates ||
		!slices.Equal(reader.planned, collect) {
		t.Fatalf("reader called with bases %v planned %v limit %d", reader.bases, reader.planned, reader.limit)
	}
}

func TestPlannerRetiresBothShardsWhenATargetMergesBack(t *testing.T) {
	t.Parallel()

	split := planWithScopes(t, &fakeShardScopes{}, shardTestRepositories(101))
	shards, _ := splitItems(split)
	reader := &fakeShardScopes{scopes: shards}
	collect, retire := splitItems(planWithScopes(t, reader, shardTestRepositories(100)))
	if !slices.Equal(collect, []string{shardTestBaseScopeID}) {
		t.Fatalf("collection scopes = %v, want the base scope back", collect)
	}
	if !slices.Equal(retire, shards) {
		t.Fatalf("retired scopes = %v, want both shards %v", retire, shards)
	}
}

func TestPlannerRetiresNothingWhenEveryActiveScopeIsPlanned(t *testing.T) {
	t.Parallel()

	shards, _ := splitItems(planWithScopes(t, &fakeShardScopes{}, shardTestRepositories(250)))
	_, retire := splitItems(planWithScopes(t, &fakeShardScopes{scopes: shards}, shardTestRepositories(250)))
	if len(retire) != 0 {
		t.Fatalf("retired %v, want none", retire)
	}
}

func TestPlannerRetirementItemIsMarkedAndStable(t *testing.T) {
	t.Parallel()

	reader := &fakeShardScopes{scopes: []string{shardTestBaseScopeID}}
	first := planWithScopes(t, reader, shardTestRepositories(101))
	again := planWithScopes(t, reader, shardTestRepositories(101))
	if !slices.EqualFunc(first, again, func(a, b workflow.WorkItem) bool {
		return a.WorkItemID == b.WorkItemID && a.GenerationID == b.GenerationID && a.AcceptanceUnitID == b.AcceptanceUnitID
	}) {
		t.Fatal("replayed reconciliation planned different work items")
	}
	var retirement workflow.WorkItem
	for _, item := range first {
		if shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID) {
			retirement = item
		}
	}
	if retirement.ScopeID != shardTestBaseScopeID || retirement.AcceptanceUnitID != shardTestBaseScopeID+shard.RetirementMarker {
		t.Fatalf("retirement item = %+v", retirement)
	}
	if !strings.HasPrefix(retirement.GenerationID, "security_alert:") || retirement.SourceRunID != retirement.GenerationID {
		t.Fatalf("retirement generation identity = %q / %q", retirement.GenerationID, retirement.SourceRunID)
	}
	// A retirement and a collection of the same scope under the same plan key
	// must not share a generation id.
	merged := planWithScopes(t, &fakeShardScopes{}, shardTestRepositories(100))
	if merged[0].GenerationID == retirement.GenerationID {
		t.Fatalf("collection and retirement of %q share generation %q", shardTestBaseScopeID, retirement.GenerationID)
	}
}

func TestPlannerSkipsTheReaderForRepositoryOnlyConfigurations(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.October, 25, 6, 0, 0, 0, time.UTC)
	request := shardTestRequest(t, nil, observedAt)
	request.Instance.Configuration = `{"targets":[{"provider":"github_dependabot","scope_id":"security-alert:github:acme/a",
		"repository":"acme/a","token_env":"GITHUB_TOKEN","allowed_repositories":["acme/a"]}]}`
	if _, items, err := (WorkPlanner{}).PlanSecurityAlertWork(t.Context(), request); err != nil || len(items) != 1 {
		t.Fatalf("repository-only plan with no reader = %d items, %v; want 1, nil", len(items), err)
	}
}

func TestPlannerRequiresTheReaderForOrgTargets(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.October, 25, 6, 0, 0, 0, time.UTC)
	_, _, err := (WorkPlanner{}).PlanSecurityAlertWork(t.Context(), shardTestRequest(t, shardTestRepositories(3), observedAt))
	if err == nil || !strings.Contains(err.Error(), "shard scope reader") {
		t.Fatalf("error = %v, want the missing shard scope reader refusal", err)
	}
}

func TestPlannerFailsWhenTheScopeReadFails(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.October, 25, 6, 0, 0, 0, time.UTC)
	reader := &fakeShardScopes{err: errors.New("connection refused")}
	_, _, err := (WorkPlanner{ShardScopes: reader}).PlanSecurityAlertWork(t.Context(), shardTestRequest(t, shardTestRepositories(3), observedAt))
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %v, want the read failure", err)
	}
}

func TestPlannerBoundsRetirementsPerScan(t *testing.T) {
	t.Parallel()

	scopes := make([]string, 0, MaxRetirementCandidates+1)
	for i := range MaxRetirementCandidates + 1 {
		scopes = append(scopes, shard.ScopeID(shardTestBaseScopeID, fmt.Sprintf("%011b", i)))
	}
	_, retire := splitItems(planWithScopes(t, &fakeShardScopes{scopes: scopes}, shardTestRepositories(3)))
	if len(retire) != MaxRetirementCandidates {
		t.Fatalf("retired %d scopes, want the per-scan bound %d", len(retire), MaxRetirementCandidates)
	}
}

func TestPlannerRetiresOrphanedScopesWithFallbackProviderAndRespectsCrossInstancePlan(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.October, 25, 6, 0, 0, 0, time.UTC)
	const (
		orphanShard = "security-alert:github-org:other#shard-0"
		orphanRepo  = "security-alert:github:acme/deleted"
		otherInst   = "security-alert:github:acme/moved-to-sibling"
	)
	reader := &fakeShardScopes{scopes: []string{orphanShard, orphanRepo, otherInst}}
	req := shardTestRequest(t, shardTestRepositories(3), observedAt)
	req.AllPlannedScopeIDs = []string{otherInst}

	run, items, err := (WorkPlanner{ShardScopes: reader}).PlanSecurityAlertWork(t.Context(), req)
	if err != nil {
		t.Fatalf("PlanSecurityAlertWork() error = %v", err)
	}
	if reader.instanceID != "security-alert-primary" {
		t.Fatalf("reader instanceID = %q, want security-alert-primary", reader.instanceID)
	}
	if !slices.Contains(reader.planned, otherInst) {
		t.Fatalf("reader planned = %v, want cross-instance %q excluded", reader.planned, otherInst)
	}
	_, retire := splitItems(items)
	if want := []string{orphanShard, orphanRepo}; !slices.Equal(retire, want) {
		t.Fatalf("retired = %v, want %v (sibling-planned %q must not retire)", retire, want, otherInst)
	}
	for _, item := range items {
		if !shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID) {
			continue
		}
		wantFairness := "security_alert:security-alert-primary:retired"
		if item.FairnessKey != wantFairness {
			t.Fatalf("orphaned retirement %q FairnessKey = %q, want %q", item.ScopeID, item.FairnessKey, wantFairness)
		}
	}
	if !strings.Contains(run.RequestedScopeSet, `"provider":"retired"`) {
		t.Fatalf("RequestedScopeSet = %s, want fallback provider \"retired\"", run.RequestedScopeSet)
	}
}

func TestPlannerRetiresDeletedRepositoryTargetWhenReaderConfigured(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.October, 25, 6, 0, 0, 0, time.UTC)
	req := shardTestRequest(t, nil, observedAt)
	req.Instance.Configuration = `{"targets":[{"provider":"github_dependabot","scope_id":"security-alert:github:acme/keep",
		"repository":"acme/keep","token_env":"GITHUB_TOKEN","allowed_repositories":["acme/keep"]}]}`
	reader := &fakeShardScopes{scopes: []string{"security-alert:github:acme/deleted"}}
	_, items, err := (WorkPlanner{ShardScopes: reader}).PlanSecurityAlertWork(t.Context(), req)
	if err != nil {
		t.Fatalf("PlanSecurityAlertWork() error = %v", err)
	}
	collect, retire := splitItems(items)
	if !slices.Equal(collect, []string{"security-alert:github:acme/keep"}) {
		t.Fatalf("collect = %v, want acme/keep", collect)
	}
	if !slices.Equal(retire, []string{"security-alert:github:acme/deleted"}) {
		t.Fatalf("retire = %v, want acme/deleted", retire)
	}
}

func TestPlannerSkipRetirementsPreservesCollectionsAndSkipsReader(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.October, 25, 6, 0, 0, 0, time.UTC)
	req := shardTestRequest(t, nil, observedAt)
	req.Instance.Configuration = `{"targets":[{"provider":"github_dependabot","scope_id":"security-alert:github:acme/keep",
		"repository":"acme/keep","token_env":"GITHUB_TOKEN","allowed_repositories":["acme/keep"]}]}`
	req.SkipRetirements = true
	reader := &fakeShardScopes{
		scopes: []string{"security-alert:github:acme/deleted"},
		err:    errors.New("retirement reader must not be called when SkipRetirements is true"),
	}
	_, items, err := (WorkPlanner{ShardScopes: reader}).PlanSecurityAlertWork(t.Context(), req)
	if err != nil {
		t.Fatalf("PlanSecurityAlertWork() error = %v, want nil when SkipRetirements skips reader", err)
	}
	if reader.calls != 0 {
		t.Fatalf("reader calls = %d, want 0 when SkipRetirements is true", reader.calls)
	}
	collect, retire := splitItems(items)
	if !slices.Equal(collect, []string{"security-alert:github:acme/keep"}) {
		t.Fatalf("collect = %v, want acme/keep", collect)
	}
	if len(retire) != 0 {
		t.Fatalf("retire = %v, want empty when SkipRetirements is true", retire)
	}
}
