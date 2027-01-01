// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/unread"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// The #9019 shard-retirement live proofs drive the production paths a shard
// scope goes through: the claim-fenced ingestion commit (the #7926 successor
// guard included), the projector service with the real projector runtime and
// queue, the reducer-owned reconciliation fact writer, and direct SQL readbacks
// over the active reconciliation rows in Postgres. Only the provider and the
// reducer's decision step are replaced, by literal alerts and decisions.

const (
	shardLiveBaseScopeID            = "security-alert:github-org:acme"
	shardLiveProvider               = "github_dependabot"
	shardLiveReconciliationFactKind = "reducer_security_alert_reconciliation"
)

// shardLiveAlert is one provider alert of one repository.
type shardLiveAlert struct {
	repository string
	number     int
}

// shardLiveClaim seeds one claimed work item for generationID on scopeID and
// returns the mutation that holds it, so the claim-fenced commit passes its
// HeartbeatClaim check.
func shardLiveClaim(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) workflow.ClaimMutation {
	t.Helper()
	item, claim := "item-"+generationID, "claim-"+generationID
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_work_items (
    work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status, attempt_count,
    current_claim_id, current_owner_id, current_fencing_token, lease_expires_at, created_at, updated_at
) VALUES ($1, 'run-live', 'security_alert', 'inst-live', 'security_alert', $3, $3, $2, $2,
          'claimed', 1, $4, 'owner-live', 1, now() + interval '1 hour', now(), now())`,
		item, generationID, scopeID, claim,
	); err != nil {
		t.Fatalf("seed work item %s: %v", generationID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_claims (
    claim_id, work_item_id, fencing_token, owner_id, status, claimed_at, heartbeat_at,
    lease_expires_at, created_at, updated_at
) VALUES ($1, $2, 1, 'owner-live', 'active', now(), now(), now() + interval '1 hour', now(), now())`,
		claim, item,
	); err != nil {
		t.Fatalf("seed claim %s: %v", generationID, err)
	}
	return workflow.ClaimMutation{
		WorkItemID: item, ClaimID: claim, FencingToken: 1, OwnerID: "owner-live",
		LeaseDuration: time.Hour, ObservedAt: time.Now().UTC(),
	}
}

// shardLiveGeneration is one generation a shard-retirement proof commits.
type shardLiveGeneration struct {
	scopeID       string
	parentScopeID string
	generationID  string
	hint          string
	alerts        []shardLiveAlert
	// repositoriesTotal is the read state's repositories_total.
	repositoriesTotal int
	trustedDeletion   bool
}

// shardLiveCommit commits one generation through the production claim-fenced
// path with its read state, exactly as the claimed service does.
func shardLiveCommit(t *testing.T, ctx context.Context, database *sql.DB, store postgres.IngestionStore, g shardLiveGeneration) error {
	t.Helper()
	mutation := shardLiveClaim(t, ctx, database, g.scopeID, g.generationID)
	now := time.Now().UTC()
	scopeValue := scope.IngestionScope{
		ScopeID:       g.scopeID,
		ParentScopeID: g.parentScopeID,
		SourceSystem:  string(scope.CollectorSecurityAlert),
		ScopeKind:     scope.KindSecurityAlert,
		CollectorKind: scope.CollectorSecurityAlert,
		PartitionKey:  shardLiveProvider,
		Metadata:      map[string]string{"provider": shardLiveProvider},
	}
	generation := scope.ScopeGeneration{
		GenerationID: g.generationID, ScopeID: g.scopeID, ObservedAt: now, IngestedAt: now,
		Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
		FreshnessHint: g.hint, TrustedDeletion: g.trustedDeletion,
	}
	stream := make(chan facts.Envelope, len(g.alerts))
	for _, alert := range g.alerts {
		stream <- shardLiveAlertEnvelope(g.scopeID, g.generationID, alert, now)
	}
	close(stream)
	state := unread.TargetReadState{
		GenerationID: g.generationID, ScopeID: g.scopeID, RepositoriesTotal: g.repositoriesTotal, ObservedAt: now,
	}
	return store.CommitClaimedScopeGenerationWithState(ctx, mutation, scopeValue, generation, stream, nil, unread.Writer(state))
}

// shardLiveAlertEnvelope builds one repository_alert envelope in the retired
// in-tree emitter's wire shape (provider, stable key, and payload fields the
// projector canonicalizes). The emitter moved to the extracted satellite with
// #10620; this harness proves shard retirement, not emission, so it builds the
// envelope directly instead of importing the satellite.
func shardLiveAlertEnvelope(scopeID, generationID string, alert shardLiveAlert, now time.Time) facts.Envelope {
	repositoryID := "security-alert:github:" + alert.repository
	_, repositoryName, _ := strings.Cut(alert.repository, "/")
	stableFactKey := facts.StableID(facts.SecurityAlertRepositoryAlertFactKind, map[string]any{
		"provider":              shardLiveProvider,
		"provider_alert_number": alert.number,
		"repository_id":         repositoryID,
	})
	return facts.Envelope{
		// FactID keys the generation's own copy of the fact, exactly as the
		// retired emitter derived it, so re-collecting a repository in a new
		// generation never collides with its older copy.
		FactID: facts.StableID("SecurityAlertFact", map[string]any{
			"fact_kind":       facts.SecurityAlertRepositoryAlertFactKind,
			"generation_id":   generationID,
			"scope_id":        scopeID,
			"stable_fact_key": stableFactKey,
		}),
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         facts.SecurityAlertRepositoryAlertFactKind,
		StableFactKey:    stableFactKey,
		SchemaVersion:    facts.SecurityAlertSchemaVersionV1,
		CollectorKind:    string(scope.CollectorSecurityAlert),
		FencingToken:     1,
		SourceConfidence: facts.SourceConfidenceReported,
		ObservedAt:       now,
		Payload: map[string]any{
			"collector_instance_id": "inst-live",
			"provider":              shardLiveProvider,
			"provider_alert_id":     fmt.Sprintf("%s#%d", repositoryID, alert.number),
			"provider_alert_number": int64(alert.number),
			"provider_state":        "open",
			"repository_id":         repositoryID,
			"repository_name":       repositoryName,
			"ecosystem":             "npm",
			"package_name":          "left-pad",
			"package_id":            "npm://left-pad",
			"manifest_path":         "package.json",
			// Coverage of the untruncated single read the retired emitter
			// stamped on every fact.
			"source_freshness":          "active",
			"collection_coverage_state": "complete",
			"collection_truncated":      false,
			"collection_pages_fetched":  int64(1),
			"collection_state_filter":   "open",
		},
		SourceRef: facts.Ref{
			SourceSystem: string(scope.CollectorSecurityAlert),
			ScopeID:      scopeID,
			GenerationID: generationID,
			FactKey:      stableFactKey,
		},
	}
}

// shardLiveProject runs the projector service with the production runtime,
// queue, and fact store until no projector work is left, then returns.
func shardLiveProject(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	runCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "projector-live", time.Minute)
	service := projector.Service{
		WorkSource:         queue,
		FactStore:          factstore.NewFactStore(postgres.SQLDB{DB: database}),
		Runner:             runtime.Runtime{IntentWriter: reducerqueue.NewReducerQueue(postgres.SQLDB{DB: database}, "reducer-live", time.Minute)},
		WorkSink:           queue,
		DeltaBaselineFence: queue,
		WriteMarker:        queue,
		Workers:            1,
		Wait: func(context.Context, time.Duration) error {
			cancel()
			return context.Canceled
		},
	}
	if err := service.Run(runCtx); err != nil {
		t.Fatalf("projector run: %v", err)
	}
}

// shardLiveReconcile writes the reducer-owned reconciliation facts the reducer
// derives from a generation's alerts, keyed like the reducer keys them: scope
// and generation of the provider alert fact.
func shardLiveReconcile(t *testing.T, ctx context.Context, database *sql.DB, g shardLiveGeneration) {
	t.Helper()
	decisions := make([]securityalert.SecurityAlertReconciliationDecision, 0, len(g.alerts))
	for _, alert := range g.alerts {
		repositoryID := "security-alert:github:" + alert.repository
		decisions = append(decisions, securityalert.SecurityAlertReconciliationDecision{
			ProviderAlertFactID:       fmt.Sprintf("fact-%s-%d", alert.repository, alert.number),
			ProviderAlertScopeID:      g.scopeID,
			ProviderAlertGenerationID: g.generationID,
			Provider:                  shardLiveProvider,
			ProviderAlertID:           fmt.Sprintf("%s#%d", repositoryID, alert.number),
			ProviderAlertNumber:       int64(alert.number),
			ProviderState:             "open",
			RepositoryID:              repositoryID,
			ProviderRepositoryID:      repositoryID,
			PackageID:                 "npm://left-pad",
			Status:                    securityalert.SecurityAlertReconciliationUnmatched,
		})
	}
	writer := securityalert.PostgresSecurityAlertReconciliationWriter{DB: postgres.SQLDB{DB: database}}
	if _, err := writer.WriteSecurityAlertReconciliations(ctx, securityalert.SecurityAlertReconciliationWrite{
		IntentID: "intent-" + g.generationID, ScopeID: g.scopeID, GenerationID: g.generationID,
		SourceSystem: string(scope.CollectorSecurityAlert), Cause: "live-proof", Decisions: decisions,
	}); err != nil {
		t.Fatalf("write reconciliations: %v", err)
	}
}

const shardLiveCurrentReconciliationsCTE = `
WITH security_alert_current AS (
  SELECT
      fact.fact_id,
      fact.payload,
      ROW_NUMBER() OVER (
        PARTITION BY
          COALESCE(NULLIF(fact.payload->>'provider', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->>'provider_alert_id', ''), NULLIF(fact.payload->>'provider_alert_number', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->>'provider_repository_id', ''), NULLIF(fact.payload->>'scope_id', ''), NULLIF(fact.payload->>'repository_id', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->>'package_id', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->'cve_ids', 'null'::jsonb), '[]'::jsonb),
          COALESCE(NULLIF(fact.payload->'ghsa_ids', 'null'::jsonb), '[]'::jsonb)
        ORDER BY
          fact.observed_at DESC,
          fact.ingested_at DESC,
          CASE fact.payload->>'reconciliation_status'
            WHEN 'stale' THEN 50
            WHEN 'matched' THEN 40
            WHEN 'unmatched' THEN 30
            WHEN 'fixed' THEN 20
            WHEN 'dismissed' THEN 20
            WHEN 'provider_only' THEN 0
            ELSE 10
          END DESC,
          fact.fact_id DESC
      ) AS security_alert_current_rank
  FROM fact_records AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
  WHERE fact.fact_kind = $1
    AND fact.is_tombstone = FALSE
    AND fact.domain_family = 'reducer_derived'
    AND generation.status = 'active'
    AND fact.payload->>'provider' = $2
)`

// shardLiveReads returns the active reconciliation list, total count, and
// per-repository inventory directly from Postgres core tables.
func shardLiveReads(t *testing.T, ctx context.Context, database *sql.DB) (listed []string, counted int, inventory map[string]int) {
	t.Helper()
	listRows, err := database.QueryContext(ctx, shardLiveCurrentReconciliationsCTE+`
SELECT COALESCE(NULLIF(payload->>'provider_repository_id', ''), NULLIF(payload->>'repository_id', ''))
FROM security_alert_current
WHERE security_alert_current_rank = 1
ORDER BY fact_id ASC`, shardLiveReconciliationFactKind, shardLiveProvider)
	if err != nil {
		t.Fatalf("list active reconciliations: %v", err)
	}
	defer func() { _ = listRows.Close() }()
	for listRows.Next() {
		var repositoryID string
		if err := listRows.Scan(&repositoryID); err != nil {
			t.Fatalf("scan listed reconciliation: %v", err)
		}
		listed = append(listed, repositoryID)
	}
	if err := listRows.Err(); err != nil {
		t.Fatalf("iterate listed reconciliations: %v", err)
	}

	if err := database.QueryRowContext(ctx, shardLiveCurrentReconciliationsCTE+`
SELECT COUNT(*)
FROM security_alert_current
WHERE security_alert_current_rank = 1`, shardLiveReconciliationFactKind, shardLiveProvider).Scan(&counted); err != nil {
		t.Fatalf("count active reconciliations: %v", err)
	}

	invRows, err := database.QueryContext(ctx, shardLiveCurrentReconciliationsCTE+`
SELECT COALESCE(NULLIF(payload->>'provider_repository_id', ''), NULLIF(payload->>'repository_id', '')) AS repo_id,
       COUNT(*)
FROM security_alert_current
WHERE security_alert_current_rank = 1
GROUP BY repo_id
ORDER BY repo_id ASC`, shardLiveReconciliationFactKind, shardLiveProvider)
	if err != nil {
		t.Fatalf("inventory active reconciliations: %v", err)
	}
	defer func() { _ = invRows.Close() }()
	inventory = map[string]int{}
	for invRows.Next() {
		var repoID string
		var count int
		if err := invRows.Scan(&repoID, &count); err != nil {
			t.Fatalf("scan inventory row: %v", err)
		}
		inventory[repoID] = count
	}
	if err := invRows.Err(); err != nil {
		t.Fatalf("iterate inventory rows: %v", err)
	}
	return listed, counted, inventory
}

// shardLiveActive returns the scope's active generation id ("" for none).
func shardLiveActive(t *testing.T, ctx context.Context, database *sql.DB, scopeID string) string {
	t.Helper()
	var active sql.NullString
	if err := database.QueryRowContext(ctx, `SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`, scopeID).Scan(&active); err != nil {
		t.Fatalf("read active generation of %s: %v", scopeID, err)
	}
	return active.String
}
