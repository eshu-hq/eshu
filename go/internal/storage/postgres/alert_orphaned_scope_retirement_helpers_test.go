// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/facts"
	queryreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	reducersecurityalert "github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	reducerreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgreadmodel "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type panicRunner struct{ calls int }

func (r *panicRunner) RunCollector(context.Context, extensionhost.Request) (sdkcollector.Result, error) {
	r.calls++
	return sdkcollector.Result{}, errors.New("satellite must not launch on retirement")
}

func newRetireHostSource(t *testing.T, instanceID string, runner extensionhost.Runner, tokenCalls *int) *extensionhost.Source {
	t.Helper()
	src, err := extensionhost.NewSource(extensionhost.Config{
		Manifest: component.Manifest{
			APIVersion: "eshu.dev/v1alpha1",
			Kind:       "ComponentPackage",
			Metadata:   component.Metadata{ID: "dev.eshu.collectors.security-alerts", Name: "Alerts", Publisher: "eshu", Version: "0.1.0"},
			Spec: component.Spec{
				CompatibleCore: ">=0.1.0",
				ComponentType:  component.ComponentTypeCollector,
				CollectorKinds: []string{string(scope.CollectorSecurityAlert)},
				Runtime:        component.RuntimeContract{SDKProtocol: component.CollectorSDKProtocolV1Alpha1, Adapter: component.RuntimeAdapterProcess},
				Artifacts:      []component.Artifact{{Platform: "linux/amd64", Image: "ghcr.io/eshu-hq/alerts@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
				EmittedFacts:   []component.FactFamily{{Kind: "dev.eshu.test.alert", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"observed"}}},
				ConsumerContracts: component.ConsumerContracts{
					Reducer: component.ReducerContract{Phases: []string{"security_alert_reconciliation"}},
				},
				Telemetry: component.Telemetry{MetricsPrefix: "eshu_component_alerts"},
			},
		},
		CollectorInstanceID: instanceID,
		ScopeKind:           scope.KindSecurityAlert,
		ConfigHandle:        "cfg-alerts",
		Runner:              runner,
		TokenProvider: func(context.Context, workflow.WorkItem) (string, error) {
			*tokenCalls++
			return "ghs_must_not_mint", nil
		},
		Clock: func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	return src
}

func seedScopeWithAlertsAndScanning(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	store postgres.IngestionStore,
	rmStore *pgreadmodel.Store,
	instanceID, scopeID, repo, genID, hint string,
	observedAt time.Time,
) {
	t.Helper()
	g := shardLiveGeneration{
		scopeID: scopeID, generationID: genID, hint: hint,
		alerts:            []shardLiveAlert{{repository: repo, number: 1}},
		repositoriesTotal: 1,
	}
	if err := shardLiveCommit(t, ctx, database, store, g); err != nil {
		t.Fatalf("commit %s/%s: %v", scopeID, genID, err)
	}
	if _, err := database.ExecContext(ctx,
		`UPDATE ingestion_scopes SET payload = jsonb_build_object('instance_id', $1::text) WHERE scope_id = $2`,
		instanceID, scopeID,
	); err != nil {
		t.Fatalf("stamp instance_id on %s: %v", scopeID, err)
	}
	shardLiveProject(t, ctx, database)
	shardLiveReconcile(t, ctx, database, g)
	repoID := "repository:r_" + strings.ReplaceAll(repo, "/", "_")
	if _, err := rmStore.UpsertScanningAlerts(ctx, pgreadmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: genID,
		Alerts: []pgreadmodel.ScanningAlert{
			{
				Fence:     pgreadmodel.Fence{GenerationID: genID, Token: 1, ObservedAt: observedAt},
				AlertKind: pgreadmodel.AlertKindCodeScanning, Provider: "github_code_scanning",
				RepositoryID: repoID, AlertKey: "code-" + genID, FactID: "f-code-" + genID,
				State: "open", Severity: "high", RuleID: "js/xss",
			},
			{
				Fence:     pgreadmodel.Fence{GenerationID: genID, Token: 1, ObservedAt: observedAt},
				AlertKind: pgreadmodel.AlertKindSecretScanning, Provider: "github_secret_scanning",
				RepositoryID: repoID, AlertKey: "sec-" + genID, FactID: "f-sec-" + genID,
				State: "open", SecretType: "github_pat",
			},
		},
		Coverage: []pgreadmodel.ScanningAlertCoverage{
			{
				Fence:     pgreadmodel.Fence{GenerationID: genID, Token: 1, ObservedAt: observedAt},
				AlertKind: pgreadmodel.AlertKindCodeScanning, Provider: "github_code_scanning",
				State: pgreadmodel.CoverageStateIncomplete, Truncated: true, WholeGeneration: true,
			},
		},
	}); err != nil {
		t.Fatalf("UpsertScanningAlerts %s/%s: %v", scopeID, genID, err)
	}
}

func runHostRetirementClaimAndReduce(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	store postgres.IngestionStore,
	rmStore *pgreadmodel.Store,
	src *extensionhost.Source,
	item workflow.WorkItem,
	claimSeq *int,
) collector.CommitDispositionKind {
	t.Helper()
	*claimSeq++
	id := fmt.Sprintf("retire-wi-%d", *claimSeq)
	claimID := "claim-" + id
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_runs (run_id, trigger_kind, status, requested_scope_set, requested_collector, created_at, updated_at)
VALUES ('run-9071', 'schedule', 'collection_pending', '{}', 'security_alert', now(), now())
ON CONFLICT (run_id) DO NOTHING`); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_work_items (
    work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status, attempt_count,
    current_claim_id, current_owner_id, current_fencing_token, lease_expires_at, created_at, updated_at
) VALUES ($1, 'run-9071', 'security_alert', $2, 'security_alert', $3, $4, $5, $5,
          'claimed', 1, $6, 'owner-9071', 1, now() + interval '1 hour', now(), now())`,
		id, item.CollectorInstanceID, item.ScopeID, item.AcceptanceUnitID, item.GenerationID, claimID); err != nil {
		t.Fatalf("seed work item: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_claims (claim_id, work_item_id, fencing_token, owner_id, status, claimed_at, heartbeat_at,
    lease_expires_at, created_at, updated_at)
VALUES ($1, $2, 1, 'owner-9071', 'active', now(), now(), now() + interval '1 hour', now(), now())`, claimID, id); err != nil {
		t.Fatalf("seed claim: %v", err)
	}
	claimed := item
	claimed.WorkItemID = id
	claimed.Status = workflow.WorkItemStatusClaimed
	claimed.AttemptCount = 1
	claimed.CurrentClaimID = claimID
	claimed.CurrentOwnerID = "owner-9071"
	claimed.CurrentFencingToken = 1
	claimed.LeaseExpiresAt = now.Add(time.Hour)

	collected, ok, err := src.NextClaimed(ctx, claimed)
	if err != nil || !ok {
		t.Fatalf("NextClaimed(%s): ok=%t err=%v", item.ScopeID, ok, err)
	}
	mutation := workflow.ClaimMutation{
		WorkItemID: id, ClaimID: claimID, FencingToken: 1, OwnerID: "owner-9071",
		LeaseDuration: time.Hour, ObservedAt: now,
	}
	commitCtx, disposition := collector.WithCommitDisposition(ctx)
	if err := store.CommitClaimedScopeGenerationWithState(
		commitCtx, mutation, collected.Scope, collected.Generation, collected.Facts, collected.FactStreamErr, collected.StateWriter,
	); err != nil {
		t.Fatalf("CommitClaimedScopeGenerationWithState(%s): %v", item.ScopeID, err)
	}
	if disposition.Kind() == collector.CommitDispositionUnchangedSkip {
		return disposition.Kind()
	}
	shardLiveProject(t, ctx, database)

	rq := postgres.NewReducerQueue(postgres.SQLDB{DB: database}, "reducer-9071", time.Minute)
	intents, err := rq.ClaimBatch(ctx, 16)
	if err != nil {
		t.Fatalf("ClaimBatch: %v", err)
	}
	handler := reducersecurityalert.SecurityAlertReconciliationHandler{
		FactLoader: postgres.NewFactStore(postgres.SQLDB{DB: database}),
		Writer:     reducersecurityalert.PostgresSecurityAlertReconciliationWriter{DB: postgres.SQLDB{DB: database}},
		ExtractManifestConsumptions: func([]reducersecurityalert.ProviderSecurityAlert, []facts.Envelope) []reducersecurityalert.SecurityAlertConsumption {
			return nil
		},
		ScanningAlertProjector: reducerreadmodel.NewProjector(rmStore, nil),
	}
	handledRetirement := false
	for _, intent := range intents {
		if intent.Domain != reducercontract.DomainSecurityAlertReconciliation {
			if err := rq.Ack(ctx, intent, reducercontract.Result{
				IntentID: intent.IntentID, Domain: intent.Domain, Status: reducercontract.ResultStatusSucceeded,
			}); err != nil {
				t.Fatalf("Ack(%s/%s): %v", intent.Domain, intent.ScopeID, err)
			}
			continue
		}
		if intent.ScopeID == item.ScopeID && intent.GenerationID == item.GenerationID && reducercontract.IsScopeRetirement(intent.Payload) {
			handledRetirement = true
		}
		res, err := handler.Handle(ctx, intent)
		if err != nil {
			t.Fatalf("Handle(%s/%s): %v", intent.ScopeID, intent.GenerationID, err)
		}
		if err := rq.Ack(ctx, intent, res); err != nil {
			t.Fatalf("Ack(%s/%s): %v", intent.ScopeID, intent.GenerationID, err)
		}
	}
	if !handledRetirement {
		t.Fatalf("projector did not enqueue scope_retirement reducer intent for %s/%s (claimed %d intents)", item.ScopeID, item.GenerationID, len(intents))
	}
	return disposition.Kind()
}

func scanningCountsForScope(t *testing.T, ctx context.Context, rmQuery *queryreadmodel.PostgresStore, scopeID string) (code, secret, incompleteCov int) {
	t.Helper()
	all := queryreadmodel.Grant{AllScopes: true}
	codeRows, err := rmQuery.ListCodeScanningAlerts(ctx, queryreadmodel.ScanningAlertFilter{
		Match: queryreadmodel.ScanningAlertMatch{AlertKind: queryreadmodel.AlertKindCodeScanning, ScopeID: scopeID},
		Grant: all, Limit: 50,
	})
	if err != nil {
		t.Fatalf("ListCodeScanningAlerts: %v", err)
	}
	secretRows, err := rmQuery.ListSecretScanningAlerts(ctx, queryreadmodel.ScanningAlertFilter{
		Match: queryreadmodel.ScanningAlertMatch{AlertKind: queryreadmodel.AlertKindSecretScanning, ScopeID: scopeID},
		Grant: all, Limit: 50,
	})
	if err != nil {
		t.Fatalf("ListSecretScanningAlerts: %v", err)
	}
	covRows, err := rmQuery.ListIncompleteScanningAlertCoverage(ctx, queryreadmodel.ScanningAlertFilter{
		Match: queryreadmodel.ScanningAlertMatch{AlertKind: queryreadmodel.AlertKindCodeScanning, ScopeID: scopeID},
		Grant: all, Limit: 50,
	})
	if err != nil {
		t.Fatalf("ListIncompleteScanningAlertCoverage: %v", err)
	}
	return len(codeRows), len(secretRows), len(covRows)
}
