// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestWorkflowControlStoreReconcileCollectorInstancesUpsertsAndDeactivates(t *testing.T) {
	t.Parallel()

	// The canonical read answers the jsonb text PostgreSQL would store; it
	// differs from the raw input in whitespace, so the test shows the write
	// carries the canonical text and its projection, not the raw document.
	const canonical = `{"provider": "github", "scan_interval": "15m"}`
	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{
		Data: [][]any{{int64(1), canonical, sql.NullString{String: `"15m"`, Valid: true}}},
	}}}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.April, 20, 19, 0, 0, 0, time.UTC)

	err := store.ReconcileCollectorInstances(context.Background(), now, []workflow.DesiredCollectorInstance{
		{
			InstanceID:    "collector-git-primary",
			CollectorKind: scope.CollectorGit,
			Mode:          workflow.CollectorModeContinuous,
			Enabled:       true,
			Bootstrap:     true,
			Configuration: `{"provider":"github","scan_interval":"15m"}`,
		},
	})
	if err != nil {
		t.Fatalf("ReconcileCollectorInstances() error = %v, want nil", err)
	}
	if got, want := len(db.Queries), 1; got != want {
		t.Fatalf("query count = %d, want %d (one canonical read)", got, want)
	}
	if db.Queries[0].Query != pgshared.CanonicalCollectorConfigurationsQuery {
		t.Fatalf("first read = %s, want the canonical configuration read", db.Queries[0].Query)
	}
	if got, ok := db.Queries[0].Args[0].([]string); !ok || len(got) != 1 || got[0] != `{"provider":"github","scan_interval":"15m"}` {
		t.Fatalf("canonical read args = %#v, want the materialized document", db.Queries[0].Args)
	}
	if got, want := len(db.Execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.Execs[0].Query, "INSERT INTO collector_instances") {
		t.Fatalf("first query missing collector_instances upsert: %s", db.Execs[0].Query)
	}
	args := db.Execs[0].Args
	if args[7] != canonical {
		t.Fatalf("configuration arg = %v, want the canonical text %q", args[7], canonical)
	}
	if args[9] != false {
		t.Fatalf("extension_hosted arg = %v, want false", args[9])
	}
	if got, want := args[10], (sql.NullInt64{Int64: int64(15 * time.Minute), Valid: true}); got != want {
		t.Fatalf("scan_interval_ns arg = %v, want %v", got, want)
	}
	if args[11] != pgshared.CollectorInstanceProjectionVersion {
		t.Fatalf("projection_version arg = %v, want %d", args[11], pgshared.CollectorInstanceProjectionVersion)
	}
	if got, ok := args[12].([]byte); !ok || string(got) != string(pgshared.CollectorInstanceConfigurationSHA256(canonical)) {
		t.Fatalf("projection_source_sha256 arg = %x, want the digest of the canonical text", args[12])
	}
	if !strings.Contains(db.Execs[1].Query, "UPDATE collector_instances") {
		t.Fatalf("second query missing collector_instances deactivate: %s", db.Execs[1].Query)
	}
}

func TestWorkflowControlStoreReconcileCollectorInstancesRefusesShortCanonicalRead(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{
		Data: [][]any{{int64(1), `{}`, sql.NullString{}}},
	}}}
	store := NewWorkflowControlStore(db)
	err := store.ReconcileCollectorInstances(context.Background(), time.Now(), []workflow.DesiredCollectorInstance{
		{InstanceID: "a", CollectorKind: scope.CollectorGit, Mode: workflow.CollectorModeContinuous, Enabled: true},
		{InstanceID: "b", CollectorKind: scope.CollectorGit, Mode: workflow.CollectorModeContinuous, Enabled: true},
	})
	if err == nil {
		t.Fatal("ReconcileCollectorInstances() error = nil, want a refusal when the canonical read returns fewer rows")
	}
	if len(db.Execs) != 0 {
		t.Fatalf("exec count = %d, want no write after a short canonical read", len(db.Execs))
	}
}

func TestWorkflowControlStoreListCollectorInstancesReturnsDurableState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 20, 19, 0, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{
			Data: [][]any{{
				"collector-git-primary",
				string(scope.CollectorGit),
				string(workflow.CollectorModeContinuous),
				true,
				true,
				false,
				"Primary Git",
				`{"provider":"github"}`,
				now,
				sql.NullTime{},
				now,
				now,
			}},
		}},
	}
	store := NewWorkflowControlStore(db)

	instances, err := store.ListCollectorInstances(context.Background())
	if err != nil {
		t.Fatalf("ListCollectorInstances() error = %v, want nil", err)
	}
	if got, want := len(instances), 1; got != want {
		t.Fatalf("len(instances) = %d, want %d", got, want)
	}
	if got, want := instances[0].InstanceID, "collector-git-primary"; got != want {
		t.Fatalf("InstanceID = %q, want %q", got, want)
	}
}

func TestWorkflowControlStoreUpsertCompletenessStatesExecutesUpsert(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.April, 20, 19, 15, 0, 0, time.UTC)

	err := store.UpsertCompletenessStates(context.Background(), []workflow.CompletenessState{{
		RunID:         "run-1",
		CollectorKind: scope.CollectorGit,
		Keyspace:      gpphase.KeyspaceCodeEntitiesUID,
		PhaseName:     "canonical_nodes_committed",
		Required:      true,
		Status:        "ready",
		ObservedAt:    now,
		UpdatedAt:     now,
	}})
	if err != nil {
		t.Fatalf("UpsertCompletenessStates() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.Execs[0].Query, "INSERT INTO workflow_run_completeness") {
		t.Fatalf("query missing workflow_run_completeness upsert: %s", db.Execs[0].Query)
	}
	if got, want := db.Execs[0].Args[2], string(gpphase.KeyspaceCodeEntitiesUID); got != want {
		t.Fatalf("keyspace arg = %v, want %q", got, want)
	}
}

func TestWorkflowCoordinatorStateSchemaIncludesExpectedTables(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS collector_instances",
		"CREATE TABLE IF NOT EXISTS workflow_run_completeness",
		"ADD COLUMN IF NOT EXISTS keyspace TEXT",
		"claims_enabled BOOLEAN NOT NULL DEFAULT FALSE",
	} {
		if !containsSQLForTest(workflowCoordinatorStateSchemaSQL, want) {
			t.Fatalf("workflowCoordinatorStateSchemaSQL missing %q", want)
		}
	}
}
