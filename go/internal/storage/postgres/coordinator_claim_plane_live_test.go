// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13558 disposable PostgreSQL 18 proof of the split-DB coordinator status read: the claim-plane snapshot maps onto the coordinator shape while core-owned generation dead letters merge into backpressure (overlapping and dead-letter-only keys), core acknowledgements cover the hot scope and leave the cold scope uncovered, and package_registry.warning skipped counts merge into registry metadata targets, executing every new statement against the bootstrapped schema; isolated schema per test
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"fmt"
	"testing"
	"time"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type liveFakeCoordinatorStatusClient struct {
	snap workflowv1.CoordinatorStatusSnapshot
}

func (f *liveFakeCoordinatorStatusClient) CoordinatorStatusSnapshot(
	_ context.Context, _ workflowv1.CoordinatorStatusSnapshotRequest,
) (workflowv1.CoordinatorStatusSnapshot, error) {
	return f.snap, nil
}

// TestCoordinatorSnapshotFromClaimPlaneLive proves the three new core
// statements (dead letters, acknowledgements, warning skipped counts) run
// against the real schema and merge with a plane snapshot as the unit
// fakes script them.
func TestCoordinatorSnapshotFromClaimPlaneLive(t *testing.T) {
	f := newTerminalFailureLiveFixture(t, "claim_plane_status")
	asOf := f.asOf

	f.ack("git", "git-1", "scope-hot", "auth", "wi-acked", 6*time.Minute)
	for i, row := range []struct{ kind, source, class string }{
		{"git", "git", "auth"}, {"git", "git", "auth"}, {"jira", "jira", "timeout"},
	} {
		f.exec(`INSERT INTO collector_generation_dead_letters
			(generation_id, scope_id, collector_kind, source_system, scope_kind,
			 partition_key, trigger_kind, failure_class, failure_message, status,
			 first_dead_lettered_at, last_dead_lettered_at, updated_at)
			VALUES ($1, $2, $3, $4, 'repository', $2, 'push', $5, 'seeded', 'dead_letter', $6, $6, $6)`,
			fmt.Sprintf("gen-dl-%d", i), fmt.Sprintf("scope-dl-%d", i), row.kind, row.source, row.class, asOf)
	}
	f.exec(`INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		 observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ('pkg-scope', 'synthetic', 'synthetic', 'pkg', 'synthetic', 'pkg-scope', $1, $1, 'active', 'pkg-gen', '{}'::jsonb)`, asOf)
	f.exec(`INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		VALUES ('pkg-gen', 'pkg-scope', 'synthetic', $1, $1, 'active', '{}'::jsonb)`, asOf)
	f.exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
		 schema_version, collector_kind, fencing_token, source_confidence,
		 source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('warn-1', 'pkg-scope', 'pkg-gen', 'package_registry.warning',
		 fact_domain_family('package_registry.warning'), 'stable:warn-1', '1.0.0', 'synthetic', 1,
		 'reported', 'synthetic', 'source:warn-1', $1, $1,
		 '{"ecosystem":"npm","warning_code":"registry_not_found"}'::jsonb)`, asOf)

	client := &liveFakeCoordinatorStatusClient{snap: workflowv1.CoordinatorStatusSnapshot{
		CollectorInstances: []workflowv1.CollectorInstance{{
			InstanceID: "git-1", CollectorKind: "git", Mode: "continuous", Enabled: true,
			Configuration: `{"scan_interval": "10m"}`,
			CreatedAt:     asOf.Add(-time.Hour), UpdatedAt: asOf,
		}},
		RunStatusCounts: []workflowv1.NamedCount{{Name: "running", Count: 1}},
		CollectorBackpressure: []workflowv1.CollectorBackpressureRow{{
			CollectorKind: "git", SourceSystem: "git", Pending: 2,
		}},
		UnresolvedTerminalFailures: []workflowv1.UnresolvedTerminalFailure{
			{
				CollectorKind: "git", InstanceID: "git-1", ScopeID: "scope-hot", WorkItemID: "wi-hot",
				FailureClass: "auth", ObservedAt: asOf.Add(-5 * time.Minute),
			},
			{
				CollectorKind: "git", InstanceID: "git-1", ScopeID: "scope-cold", WorkItemID: "wi-cold",
				FailureClass: "timeout", ObservedAt: asOf.Add(-8 * time.Minute),
			},
		},
		RegistryCollectors: []workflowv1.RegistryCollectorWorkCounts{{
			CollectorKind: "package_registry", ConfiguredInstances: 1,
		}},
		RegistryMetadataTargets: []workflowv1.RegistryMetadataEcosystemCounts{{
			Ecosystem: "npm", Planned: 1,
		}},
		AsOf: asOf,
	}}
	queryer := SQLDB{DB: f.database}
	got, err := readCoordinatorSnapshotFromClaimPlane(f.ctx, queryer, client, asOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		t.Fatalf("readCoordinatorSnapshotFromClaimPlane live: %v", err)
	}
	if len(got.CollectorBackpressure) != 2 || got.CollectorBackpressure[0].DeadLetter != 2 ||
		got.CollectorBackpressure[1].CollectorKind != "jira" || got.CollectorBackpressure[1].DeadLetter != 1 {
		t.Fatalf("backpressure = %+v, want git dead_letter 2 and jira dead-letter-only 1", got.CollectorBackpressure)
	}
	open, acked := split(t, got.CollectorTerminalFailures)
	if open == nil || open.WorkItemID != "wi-cold" || acked == nil || acked.WorkItemID != "wi-hot" {
		t.Fatalf("terminal failures = %+v, want cold open and hot acked", got.CollectorTerminalFailures)
	}
	registry, err := registryCollectorSnapshotsFromClaimPlane(f.ctx, queryer, client.snap, asOf)
	if err != nil {
		t.Fatalf("registryCollectorSnapshotsFromClaimPlane live: %v", err)
	}
	if len(registry) != 2 || len(registry[1].MetadataTargetCounts) != 1 ||
		registry[1].MetadataTargetCounts[0].Skipped != 1 {
		t.Fatalf("registry = %+v, want npm skipped 1 from core warnings", registry)
	}
}
