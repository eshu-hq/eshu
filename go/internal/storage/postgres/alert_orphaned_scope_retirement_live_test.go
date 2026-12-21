// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9071 disposable PostgreSQL 18 end-to-end proofs of orphaned security-alert scope retirement: target removal, repository rename, org-to-shard split, cross-instance protection, host-side synthetic #retire fulfillment (zero satellite launch, zero token minting), fenced scanning-readmodel purge (security_scanning_alerts_current and security_scanning_alert_coverage_current), stale-retirement fence after re-activation, idempotent replay, and EXPLAIN (ANALYZE, BUFFERS) using ingestion_scopes_security_alert_active_idx; each subtest creates and drops its own database from the bootstrap schema; about 4 to 6 s per subtest on PostgreSQL 18 locally
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/coordinator/security/alert"
	queryreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/retirement"
	pgreadmodel "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestOrphanedSecurityAlertScopeRetirementLive(t *testing.T) {
	t.Run("RemovedRenamedAndSplitTargetsRetireEndToEnd", func(t *testing.T) {
		database, ctx := readStateIsolatedLiveDB(t)
		dbWrap := postgres.SQLDB{DB: database}
		store := postgres.NewIngestionStore(dbWrap)
		rmStore := pgreadmodel.NewStore(dbWrap)
		rmQuery := queryreadmodel.NewPostgresStoreWithReadStore(postgres.NewSQLReadStore(database))
		planner := alert.WorkPlanner{ShardScopes: retirement.NewReader(dbWrap)}

		const (
			instanceID  = "inst-9071"
			keepScope   = "security-alert:github:acme/keep"
			removeScope = "security-alert:github:acme/remove"
			oldName     = "security-alert:github:acme/old-name"
			newName     = "security-alert:github:acme/new-name"
			orgBase     = "security-alert:github-org:acme"
		)
		t0 := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
		seedScopeWithAlertsAndScanning(t, ctx, database, store, rmStore, instanceID, keepScope, "acme/keep", "gen-keep-1", "hint-keep-1", t0)
		seedScopeWithAlertsAndScanning(t, ctx, database, store, rmStore, instanceID, removeScope, "acme/remove", "gen-remove-1", "hint-remove-1", t0)
		seedScopeWithAlertsAndScanning(t, ctx, database, store, rmStore, instanceID, oldName, "acme/old-name", "gen-old-1", "hint-old-1", t0)
		seedScopeWithAlertsAndScanning(t, ctx, database, store, rmStore, instanceID, orgBase, "acme/svc-000", "gen-org-1", "hint-org-1", t0)

		if listed, counted, inv := shardLiveReads(t, ctx, database); len(listed) != 4 || counted != 4 || shardLiveInventoryTotal(inv) != 4 {
			t.Fatalf("seeded reads = list:%v count:%d inv:%v, want 4", listed, counted, inv)
		}

		allowed101 := make([]string, 101)
		for i := range 101 {
			allowed101[i] = fmt.Sprintf("acme/svc-%03d", i)
		}
		rawCfg, err := json.Marshal(map[string]any{
			"targets": []any{
				map[string]any{"provider": "github_dependabot", "scope": "repository", "scope_id": keepScope, "repository": "acme/keep", "token_env": "GITHUB_TOKEN", "allowed_repositories": []string{"acme/keep"}},
				map[string]any{"provider": "github_dependabot", "scope": "repository", "scope_id": newName, "repository": "acme/new-name", "token_env": "GITHUB_TOKEN", "allowed_repositories": []string{"acme/new-name"}},
				map[string]any{"provider": "github_dependabot", "scope": "org", "scope_id": orgBase, "organization": "acme", "token_env": "GITHUB_TOKEN", "allowed_repositories": allowed101},
			},
		})
		if err != nil {
			t.Fatalf("marshal config: %v", err)
		}
		observedAt := time.Now().UTC()
		planReq := alert.PlanRequest{
			Instance: workflow.CollectorInstance{
				InstanceID: instanceID, CollectorKind: scope.CollectorSecurityAlert,
				Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true,
				Configuration: string(rawCfg), LastObservedAt: observedAt, CreatedAt: observedAt, UpdatedAt: observedAt,
			},
			ObservedAt: observedAt, PlanKey: "schedule-20261221T040000Z",
		}
		_, items, err := planner.PlanSecurityAlertWork(ctx, planReq)
		if err != nil {
			t.Fatalf("PlanSecurityAlertWork: %v", err)
		}

		var retireItems []workflow.WorkItem
		var retireIDs []string
		for _, item := range items {
			if shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID) {
				retireItems = append(retireItems, item)
				retireIDs = append(retireIDs, item.ScopeID)
			}
		}
		slices.Sort(retireIDs)
		wantRetired := []string{orgBase, oldName, removeScope}
		slices.Sort(wantRetired)
		if !slices.Equal(retireIDs, wantRetired) {
			t.Fatalf("planned retirements = %v, want %v", retireIDs, wantRetired)
		}

		runner := &panicRunner{}
		tokenCalls := 0
		src := newRetireHostSource(t, instanceID, runner, &tokenCalls)
		claimSeq := 0
		for _, item := range retireItems {
			disp := runHostRetirementClaimAndReduce(t, ctx, database, store, rmStore, src, item, &claimSeq)
			if disp == collector.CommitDispositionUnchangedSkip {
				t.Fatalf("first retirement for %s unexpectedly skipped as unchanged", item.ScopeID)
			}
		}
		if runner.calls != 0 || tokenCalls != 0 {
			t.Fatalf("satellite calls=%d token mints=%d, want 0 each", runner.calls, tokenCalls)
		}

		listed, counted, inv := shardLiveReads(t, ctx, database)
		if !slices.Equal(listed, []string{"security-alert:github:acme/keep"}) || counted != 1 || shardLiveInventoryTotal(inv) != 1 {
			t.Fatalf("after retirement reads = list:%v count:%d inv:%v, want only acme/keep", listed, counted, inv)
		}
		for _, retiredScope := range wantRetired {
			code, sec, cov := scanningCountsForScope(t, ctx, rmQuery, retiredScope)
			if code != 0 || sec != 0 || cov != 0 {
				t.Fatalf("retired scope %s scanning readmodel = (code=%d secret=%d cov=%d), want 0/0/0", retiredScope, code, sec, cov)
			}
		}
		if code, sec, cov := scanningCountsForScope(t, ctx, rmQuery, keepScope); code != 1 || sec != 1 || cov != 1 {
			t.Fatalf("active scope %s scanning readmodel = (code=%d secret=%d cov=%d), want 1/1/1", keepScope, code, sec, cov)
		}

		_, secondItems, err := planner.PlanSecurityAlertWork(ctx, planReq)
		if err != nil {
			t.Fatalf("second PlanSecurityAlertWork: %v", err)
		}
		for _, item := range secondItems {
			if shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID) {
				t.Fatalf("already-retired scope %s was re-planned for retirement", item.ScopeID)
			}
		}
		replay := retireItems[0]
		replay.GenerationID = "security_alert:gen-replay-unchanged"
		replay.SourceRunID = replay.GenerationID
		if disp := runHostRetirementClaimAndReduce(t, ctx, database, store, rmStore, src, replay, &claimSeq); disp != collector.CommitDispositionUnchangedSkip {
			t.Fatalf("replayed retirement disposition = %q, want unchanged_skip", disp)
		}
		if n := readStateCount(t, ctx, database, `SELECT count(*) FROM scope_generations WHERE generation_id = 'security_alert:gen-replay-unchanged'`); n != 0 {
			t.Fatalf("replayed retirement stored %d generation rows, want 0", n)
		}
	})

	t.Run("NegativeControlsAndReactivationFence", func(t *testing.T) {
		database, ctx := readStateIsolatedLiveDB(t)
		dbWrap := postgres.SQLDB{DB: database}
		store := postgres.NewIngestionStore(dbWrap)
		rmStore := pgreadmodel.NewStore(dbWrap)
		rmQuery := queryreadmodel.NewPostgresStoreWithReadStore(postgres.NewSQLReadStore(database))
		planner := alert.WorkPlanner{ShardScopes: retirement.NewReader(dbWrap)}

		const (
			instA     = "inst-a"
			scopeRet  = "security-alert:github:acme/reactivate"
			scopeMove = "security-alert:github:acme/moved"
		)
		t0 := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
		seedScopeWithAlertsAndScanning(t, ctx, database, store, rmStore, instA, scopeRet, "acme/reactivate", "gen-r-1", "hint-r-1", t0)
		seedScopeWithAlertsAndScanning(t, ctx, database, store, rmStore, instA, scopeMove, "acme/moved", "gen-m-1", "hint-m-1", t0)

		if err := shardLiveCommit(t, ctx, database, store, shardLiveGeneration{
			scopeID: scopeRet, generationID: "gen-unattested-empty", hint: "hint-empty-no-td", trustedDeletion: false,
		}); err != nil {
			t.Fatalf("unattested empty commit error = %v, want silent guard refusal", err)
		}
		if n := readStateCount(t, ctx, database, `SELECT count(*) FROM scope_generations WHERE generation_id = 'gen-unattested-empty'`); n != 0 {
			t.Fatalf("unattested empty generation stored %d rows, want 0", n)
		}

		rawCfg := `{"targets":[{"provider":"github_dependabot","scope":"repository","scope_id":"security-alert:github:acme/other","repository":"acme/other","token_env":"GITHUB_TOKEN","allowed_repositories":["acme/other"]}]}`
		observedAt := time.Now().UTC()
		_, items, err := planner.PlanSecurityAlertWork(ctx, alert.PlanRequest{
			Instance: workflow.CollectorInstance{
				InstanceID: instA, CollectorKind: scope.CollectorSecurityAlert,
				Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true,
				Configuration: rawCfg, LastObservedAt: observedAt, CreatedAt: observedAt, UpdatedAt: observedAt,
			},
			ObservedAt: observedAt, PlanKey: "schedule-20261221T050000Z",
			AllPlannedScopeIDs: []string{scopeMove},
		})
		if err != nil {
			t.Fatalf("PlanSecurityAlertWork: %v", err)
		}
		var retireItem workflow.WorkItem
		var retireIDs []string
		for _, item := range items {
			if shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID) {
				retireIDs = append(retireIDs, item.ScopeID)
				retireItem = item
			}
		}
		if !slices.Equal(retireIDs, []string{scopeRet}) {
			t.Fatalf("retireIDs = %v, want only [%s]", retireIDs, scopeRet)
		}

		runner := &panicRunner{}
		tokenCalls := 0
		src := newRetireHostSource(t, instA, runner, &tokenCalls)
		claimSeq := 0
		runHostRetirementClaimAndReduce(t, ctx, database, store, rmStore, src, retireItem, &claimSeq)
		if code, sec, cov := scanningCountsForScope(t, ctx, rmQuery, scopeRet); code != 0 || sec != 0 || cov != 0 {
			t.Fatalf("after retirement scanning = %d/%d/%d, want 0/0/0", code, sec, cov)
		}

		seedScopeWithAlertsAndScanning(t, ctx, database, store, rmStore, instA, scopeRet, "acme/reactivate", "gen-r-2", "hint-r-2", t0.Add(time.Hour))
		if code, sec, cov := scanningCountsForScope(t, ctx, rmQuery, scopeRet); code != 1 || sec != 1 || cov != 1 {
			t.Fatalf("after reactivation scanning = %d/%d/%d, want 1/1/1", code, sec, cov)
		}

		staleRes, err := rmStore.PurgeRetiredScopeScanningAlerts(ctx, scopeRet, retireItem.GenerationID, shard.RetirementFreshnessHint)
		if err != nil || !staleRes.Superseded {
			t.Fatalf("stale retirement purge = (%+v, %v), want Superseded=true, nil", staleRes, err)
		}
		nonRetRes, err := rmStore.PurgeRetiredScopeScanningAlerts(ctx, scopeRet, "gen-r-2", shard.RetirementFreshnessHint)
		if err != nil || !nonRetRes.Superseded {
			t.Fatalf("non-retirement active purge = (%+v, %v), want Superseded=true, nil", nonRetRes, err)
		}
		if code, sec, cov := scanningCountsForScope(t, ctx, rmQuery, scopeRet); code != 1 || sec != 1 || cov != 1 {
			t.Fatalf("after fenced purges scanning = %d/%d/%d, want 1/1/1 preserved", code, sec, cov)
		}
	})

	t.Run("PlannerReadUsesSecurityAlertActiveIndex", func(t *testing.T) {
		database, ctx := readStateIsolatedLiveDB(t)
		for _, stmt := range []string{
			`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'repo-scope-' || g, 'repository', 'git', 'k' || g, NULL, 'git', 'p', now(), now(), 'active', NULL, '{}'::jsonb
FROM generate_series(1, 8000) AS g`,
			`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'security-alert:github:org' || inst || '/repo-' || r, 'security_alert', 'security_alert', 'k',
       NULL, 'security_alert', 'github_dependabot', now(), now(), 'active',
       NULL, jsonb_build_object('instance_id', 'inst-' || inst)
FROM generate_series(1, 100) AS inst, generate_series(1, 25) AS r`,
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at, ingested_at, status)
SELECT 'sa-gen-' || inst || '-' || r, 'security-alert:github:org' || inst || '/repo-' || r, 'snapshot',
       CASE WHEN r <= 5 THEN '` + shard.RetirementFreshnessHint + `' ELSE 'sha256:live-' || r END,
       now(), now(), 'active'
FROM generate_series(1, 100) AS inst, generate_series(1, 25) AS r`,
			`UPDATE ingestion_scopes AS s
SET active_generation_id = g.generation_id
FROM scope_generations AS g
WHERE g.scope_id = s.scope_id AND s.collector_kind = 'security_alert'`,
			`ANALYZE ingestion_scopes`,
			`ANALYZE scope_generations`,
			`ANALYZE security_alert_target_read_states`,
		} {
			if _, err := database.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("seed: %v\n%s", err, stmt)
			}
		}

		total := readStateCount(t, ctx, database, `SELECT count(*) FROM ingestion_scopes`)
		planned := array.Of([]string{"security-alert:github:org42/repo-6", "security-alert:github:org42/repo-7"})
		rows, err := database.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+retirement.CandidatesQuery,
			"inst-42", array.Of([]string{}), planned, shard.RetirementFreshnessHint, 1024)
		if err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		var plan []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			plan = append(plan, line)
		}
		_ = rows.Close()
		joined := strings.Join(plan, "\n")
		t.Logf("PLAN #9071 instance-owned retirement candidates (%d scopes):\n%s", total, joined)
		if !strings.Contains(joined, "ingestion_scopes_security_alert_active_idx") {
			t.Errorf("plan does not use ingestion_scopes_security_alert_active_idx:\n%s", joined)
		}
		for _, forbidden := range []string{"Seq Scan on ingestion_scopes", "ingestion_scopes_aws_account_region_idx", "ingestion_scopes_active_state_snapshot_idx"} {
			if strings.Contains(joined, forbidden) {
				t.Errorf("plan must not use %s:\n%s", forbidden, joined)
			}
		}

		got, err := retirement.NewReader(postgres.SQLDB{DB: database}).RetirementCandidates(ctx,
			"inst-42", nil, []string{"security-alert:github:org42/repo-6", "security-alert:github:org42/repo-7"}, 1024)
		if err != nil {
			t.Fatalf("RetirementCandidates: %v", err)
		}
		if len(got) != 18 {
			t.Fatalf("candidates = %d, want 18", len(got))
		}
	})
}
