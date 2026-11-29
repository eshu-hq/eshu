// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestWorkflowControlStoreReconcileCollectorInstancesUpsertsAndDeactivates(t *testing.T) {
	t.Parallel()

	// The canonical read answers the jsonb text PostgreSQL would store; it
	// differs from the raw input in whitespace, so the test shows the write
	// carries the canonical text and its projection, not the raw document.
	const canonical = `{"provider": "github", "scan_interval": "15m"}`
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{
		rows: [][]any{{int64(1), canonical, sql.NullString{String: `"15m"`, Valid: true}}},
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
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d (one canonical read)", got, want)
	}
	if db.queries[0].query != canonicalCollectorConfigurationsQuery {
		t.Fatalf("first read = %s, want the canonical configuration read", db.queries[0].query)
	}
	if got, ok := db.queries[0].args[0].([]string); !ok || len(got) != 1 || got[0] != `{"provider":"github","scan_interval":"15m"}` {
		t.Fatalf("canonical read args = %#v, want the materialized document", db.queries[0].args)
	}
	if got, want := len(db.execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.execs[0].query, "INSERT INTO collector_instances") {
		t.Fatalf("first query missing collector_instances upsert: %s", db.execs[0].query)
	}
	args := db.execs[0].args
	if args[7] != canonical {
		t.Fatalf("configuration arg = %v, want the canonical text %q", args[7], canonical)
	}
	if args[9] != false {
		t.Fatalf("extension_hosted arg = %v, want false", args[9])
	}
	if got, want := args[10], (sql.NullInt64{Int64: int64(15 * time.Minute), Valid: true}); got != want {
		t.Fatalf("scan_interval_ns arg = %v, want %v", got, want)
	}
	if args[11] != CollectorInstanceProjectionVersion {
		t.Fatalf("projection_version arg = %v, want %d", args[11], CollectorInstanceProjectionVersion)
	}
	if got, ok := args[12].([]byte); !ok || string(got) != string(collectorInstanceConfigurationSHA256(canonical)) {
		t.Fatalf("projection_source_sha256 arg = %x, want the digest of the canonical text", args[12])
	}
	if !strings.Contains(db.execs[1].query, "UPDATE collector_instances") {
		t.Fatalf("second query missing collector_instances deactivate: %s", db.execs[1].query)
	}
}

func TestWorkflowControlStoreReconcileCollectorInstancesRefusesShortCanonicalRead(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{
		rows: [][]any{{int64(1), `{}`, sql.NullString{}}},
	}}}
	store := NewWorkflowControlStore(db)
	err := store.ReconcileCollectorInstances(context.Background(), time.Now(), []workflow.DesiredCollectorInstance{
		{InstanceID: "a", CollectorKind: scope.CollectorGit, Mode: workflow.CollectorModeContinuous, Enabled: true},
		{InstanceID: "b", CollectorKind: scope.CollectorGit, Mode: workflow.CollectorModeContinuous, Enabled: true},
	})
	if err == nil {
		t.Fatal("ReconcileCollectorInstances() error = nil, want a refusal when the canonical read returns fewer rows")
	}
	if len(db.execs) != 0 {
		t.Fatalf("exec count = %d, want no write after a short canonical read", len(db.execs))
	}
}

func TestWorkflowControlStoreListCollectorInstancesReturnsDurableState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 20, 19, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{{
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

	db := &fakeExecQueryer{}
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
	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.execs[0].query, "INSERT INTO workflow_run_completeness") {
		t.Fatalf("query missing workflow_run_completeness upsert: %s", db.execs[0].query)
	}
	if got, want := db.execs[0].args[2], string(gpphase.KeyspaceCodeEntitiesUID); got != want {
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
		if !strings.Contains(workflowCoordinatorStateSchemaSQL, want) {
			t.Fatalf("workflowCoordinatorStateSchemaSQL missing %q", want)
		}
	}
}

func TestWorkflowCoordinatorStateBootstrapDefinitionRegistered(t *testing.T) {
	t.Parallel()

	var found bool
	for _, def := range BootstrapDefinitions() {
		if def.Name == "workflow_coordinator_state" {
			found = true
			if !strings.Contains(def.SQL, "collector_instances") {
				t.Fatal("definition SQL missing collector_instances")
			}
			break
		}
	}
	if !found {
		t.Fatal("workflow_coordinator_state not found in BootstrapDefinitions()")
	}
}
