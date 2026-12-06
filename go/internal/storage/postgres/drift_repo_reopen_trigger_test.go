// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type repoDriftFakeFile struct {
	factID        string
	scopeID       string
	generationID  string
	stableFactKey string
	repoID        string
	relativePath  string
	contextJSON   string
	observedAt    time.Time
}

type repoDriftFakeWorkItem struct {
	workItemID               string
	scopeID                  string
	generationID             string
	status                   string
	crossScopeReplayRequired bool
	lastRequeueReason        string
	reopenedAtSet            bool
}

type repoDriftFakeFingerprint struct {
	generationID string
	fingerprint  string
}

type repoDriftFakeDB struct {
	mu           sync.Mutex
	activeGen    map[string]string
	scopeKinds   map[string]string
	repoLocal    map[string]string
	files        []repoDriftFakeFile
	fingerprints map[string]repoDriftFakeFingerprint
	workItems    map[string]*repoDriftFakeWorkItem
	execs        []string
	queries      []string
}

func newRepoDriftFakeDB() *repoDriftFakeDB {
	return &repoDriftFakeDB{
		activeGen:    map[string]string{},
		scopeKinds:   map[string]string{},
		repoLocal:    map[string]string{},
		fingerprints: map[string]repoDriftFakeFingerprint{},
		workItems:    map[string]*repoDriftFakeWorkItem{},
	}
}

func (f *repoDriftFakeDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &repoDriftFakeTx{db: f}, nil
}

func (f *repoDriftFakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, query)

	switch {
	case strings.Contains(query, "FROM ingestion_scopes") && strings.Contains(query, "UPDATE scope_generations"):
		return rowsAffectedResult{rowsAffected: 1}, nil
	case strings.Contains(query, "pg_notify"):
		return rowsAffectedResult{rowsAffected: 0}, nil
	case strings.Contains(query, "DELETE FROM config_state_drift_repo_reopen_fingerprints"):
		scopeID, _ := args[0].(string)
		genID, _ := args[1].(string)
		if f.activeGen[scopeID] != genID {
			return rowsAffectedResult{rowsAffected: 0}, nil
		}
		if _, ok := f.fingerprints[scopeID]; ok {
			delete(f.fingerprints, scopeID)
			return rowsAffectedResult{rowsAffected: 1}, nil
		}
		return rowsAffectedResult{rowsAffected: 0}, nil
	case strings.Contains(query, "INSERT INTO config_state_drift_repo_reopen_fingerprints"):
		scopeID, _ := args[0].(string)
		genID, _ := args[1].(string)
		fp, _ := args[2].(string)
		if f.activeGen[scopeID] != genID {
			return rowsAffectedResult{rowsAffected: 0}, nil
		}
		f.fingerprints[scopeID] = repoDriftFakeFingerprint{generationID: genID, fingerprint: fp}
		return rowsAffectedResult{rowsAffected: 1}, nil
	case strings.Contains(query, "UPDATE fact_work_items") && strings.Contains(query, "status = 'pending'"):
		ids := extractStringSliceArg(args[1])
		var affected int64
		for _, id := range ids {
			item, ok := f.workItems[id]
			if !ok || item.status != "succeeded" {
				continue
			}
			item.status = "pending"
			item.reopenedAtSet = true
			item.lastRequeueReason = "cross_scope_replay"
			affected++
		}
		return rowsAffectedResult{rowsAffected: affected}, nil
	case strings.Contains(query, "UPDATE fact_work_items") && strings.Contains(query, "cross_scope_replay_required = TRUE"):
		ids := extractStringSliceArg(args[1])
		var affected int64
		for _, id := range ids {
			item, ok := f.workItems[id]
			if !ok || (item.status != "claimed" && item.status != "running") || item.crossScopeReplayRequired {
				continue
			}
			item.crossScopeReplayRequired = true
			item.lastRequeueReason = "cross_scope_replay"
			affected++
		}
		return rowsAffectedResult{rowsAffected: affected}, nil
	case strings.Contains(query, "INSERT INTO fact_work_items"):
		ids := extractStringSliceArg(args[0])
		scopes := extractStringSliceArg(args[2])
		gens := extractStringSliceArg(args[3])
		var affected int64
		for i, id := range ids {
			if _, exists := f.workItems[id]; exists {
				continue
			}
			f.workItems[id] = &repoDriftFakeWorkItem{
				workItemID:   id,
				scopeID:      scopes[i],
				generationID: gens[i],
				status:       "pending",
			}
			affected++
		}
		return rowsAffectedResult{rowsAffected: affected}, nil
	default:
		return rowsAffectedResult{rowsAffected: 1}, nil
	}
}

func (f *repoDriftFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, query)

	switch {
	case strings.Contains(query, "FROM ingestion_scopes AS scope") && strings.Contains(query, "active.is_delta = true"):
		return &queueFakeRows{}, nil
	case strings.Contains(query, "FROM ingestion_scopes AS scope") && strings.Contains(query, "SELECT scope.active_generation_id"):
		scopeID, _ := args[0].(string)
		gen, ok := f.activeGen[scopeID]
		if !ok || gen == "" {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{sql.NullString{String: gen, Valid: true}}}}, nil
	case strings.Contains(query, "FROM config_state_drift_repo_reopen_fingerprints"):
		scopeID, _ := args[0].(string)
		fp, ok := f.fingerprints[scopeID]
		if !ok {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{fp.fingerprint}}}, nil
	case strings.Contains(query, "FROM ingestion_scopes AS scope") && strings.Contains(query, "LIMIT 1"):
		scopeID, _ := args[0].(string)
		localPath, ok := f.repoLocal[scopeID]
		if !ok {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{localPath}}}, nil
	case strings.Contains(query, "AS terraform_config_context"):
		scopeID, _ := args[0].(string)
		active := f.activeGen[scopeID]
		var rows [][]any
		for _, file := range f.files {
			if file.scopeID != scopeID || file.generationID != active {
				continue
			}
			rows = append(rows, []any{
				file.factID,
				file.scopeID,
				file.generationID,
				file.stableFactKey,
				false,
				file.repoID,
				file.relativePath,
				[]byte(file.contextJSON),
				file.observedAt,
			})
		}
		return &queueFakeRows{rows: rows}, nil
	case strings.Contains(query, "AS terraform_backend_context") && strings.Contains(query, "FROM backend_with_path"):
		var rows [][]any
		for _, file := range f.files {
			if f.activeGen[file.scopeID] != file.generationID {
				continue
			}
			rows = append(rows, []any{
				file.repoID,
				file.scopeID,
				file.generationID,
				file.observedAt,
				f.repoLocal[file.scopeID],
				[]byte(file.contextJSON),
				file.factID,
				file.stableFactKey,
				false,
				file.relativePath,
			})
		}
		return &queueFakeRows{rows: rows}, nil
	case strings.Contains(query, "scope.scope_kind = 'state_snapshot'") && strings.Contains(query, "scope.scope_id = ANY"):
		wantIDs := extractStringSliceArg(args[0])
		wantSet := make(map[string]bool, len(wantIDs))
		for _, id := range wantIDs {
			wantSet[id] = true
		}
		var rows [][]any
		for _, id := range wantIDs {
			if f.scopeKinds[id] != string(scope.KindStateSnapshot) {
				continue
			}
			gen := f.activeGen[id]
			if gen == "" {
				continue
			}
			rows = append(rows, []any{id, gen})
		}
		return &queueFakeRows{rows: rows}, nil
	case strings.Contains(query, "FROM fact_work_items") && strings.Contains(query, "domain = 'config_state_drift'"):
		wantIDs := extractStringSliceArg(args[0])
		var rows [][]any
		for _, id := range wantIDs {
			item, ok := f.workItems[id]
			if !ok {
				continue
			}
			rows = append(rows, []any{item.workItemID, item.status, item.crossScopeReplayRequired})
		}
		return &queueFakeRows{rows: rows}, nil
	default:
		return &queueFakeRows{}, fmt.Errorf("unexpected query in fake: %s", query)
	}
}

type repoDriftFakeTx struct {
	db *repoDriftFakeDB
}

func (t *repoDriftFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.db.QueryContext(ctx, query, args...)
}

func (t *repoDriftFakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.db.ExecContext(ctx, query, args...)
}

func (t *repoDriftFakeTx) Commit() error   { return nil }
func (t *repoDriftFakeTx) Rollback() error { return nil }

func extractStringSliceArg(arg any) []string {
	switch v := arg.(type) {
	case []string:
		return v
	case array.StringArray:
		return []string(v)
	case interface{ StringSlice() []string }:
		return v.StringSlice()
	case string:
		trimmed := strings.TrimSpace(v)
		trimmed = strings.TrimPrefix(trimmed, "{")
		trimmed = strings.TrimSuffix(trimmed, "}")
		if trimmed == "" {
			return nil
		}
		parts := strings.Split(trimmed, ",")
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			part = strings.Trim(strings.TrimSpace(part), `"`)
			out = append(out, part)
		}
		return out
	default:
		return nil
	}
}

func TestConfigStateDriftRepositoryTriggerFingerprintGateAndOwnership(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 6, 15, 30, 0, 0, time.UTC)
	db := newRepoDriftFakeDB()

	uniqueScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://tf-prod/app.tfstate", nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(unique) error = %v", err)
	}
	sharedScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://tf-shared/shared.tfstate", nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(shared) error = %v", err)
	}
	inflightScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://tf-prod/inflight.tfstate", nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(inflight) error = %v", err)
	}

	uniqueGen := "state-gen-unique-1"
	sharedGen := "state-gen-shared-1"
	inflightGen := "state-gen-inflight-1"

	db.scopeKinds[uniqueScope.ScopeID] = string(scope.KindStateSnapshot)
	db.activeGen[uniqueScope.ScopeID] = uniqueGen
	db.scopeKinds[sharedScope.ScopeID] = string(scope.KindStateSnapshot)
	db.activeGen[sharedScope.ScopeID] = sharedGen
	db.scopeKinds[inflightScope.ScopeID] = string(scope.KindStateSnapshot)
	db.activeGen[inflightScope.ScopeID] = inflightGen

	uniqueWI := reducerWorkItemID(runtime.ReducerIntent{ScopeID: uniqueScope.ScopeID, GenerationID: uniqueGen, Domain: reducer.DomainConfigStateDrift})
	sharedWI := reducerWorkItemID(runtime.ReducerIntent{ScopeID: sharedScope.ScopeID, GenerationID: sharedGen, Domain: reducer.DomainConfigStateDrift})
	inflightWI := reducerWorkItemID(runtime.ReducerIntent{ScopeID: inflightScope.ScopeID, GenerationID: inflightGen, Domain: reducer.DomainConfigStateDrift})

	db.workItems[uniqueWI] = &repoDriftFakeWorkItem{workItemID: uniqueWI, scopeID: uniqueScope.ScopeID, generationID: uniqueGen, status: "succeeded"}
	db.workItems[sharedWI] = &repoDriftFakeWorkItem{workItemID: sharedWI, scopeID: sharedScope.ScopeID, generationID: sharedGen, status: "succeeded"}
	db.workItems[inflightWI] = &repoDriftFakeWorkItem{workItemID: inflightWI, scopeID: inflightScope.ScopeID, generationID: inflightGen, status: "running"}

	// Repo A declares unique, shared, and inflight backends; Repo B also declares shared (making shared ambiguous).
	repoAScope := "repo:github.com/example/infra-a"
	repoBScope := "repo:github.com/example/infra-b"
	db.scopeKinds[repoAScope] = string(scope.KindRepository)
	db.activeGen[repoAScope] = "repo-a-gen-1"
	db.scopeKinds[repoBScope] = string(scope.KindRepository)
	db.activeGen[repoBScope] = "repo-b-gen-1"

	db.files = []repoDriftFakeFile{
		{
			factID:        "f-a-1",
			scopeID:       repoAScope,
			generationID:  "repo-a-gen-1",
			stableFactKey: "file:main.tf",
			repoID:        "repo-a",
			relativePath:  "main.tf",
			observedAt:    now,
			contextJSON: `{
				"terraform_backends": [
					{"backend_kind": "s3", "bucket": "tf-prod", "bucket_is_literal": true, "key": "app.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true},
					{"backend_kind": "s3", "bucket": "tf-shared", "bucket_is_literal": true, "key": "shared.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true},
					{"backend_kind": "s3", "bucket": "tf-prod", "bucket_is_literal": true, "key": "inflight.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true}
				],
				"terraform_resources": [
					{"address": "aws_s3_bucket.app", "resource_type": "aws_s3_bucket", "resource_name": "app"}
				],
				"terraform_variables": [],
				"terraform_locals": []
			}`,
		},
		{
			factID:        "f-b-1",
			scopeID:       repoBScope,
			generationID:  "repo-b-gen-1",
			stableFactKey: "file:shared.tf",
			repoID:        "repo-b",
			relativePath:  "shared.tf",
			observedAt:    now,
			contextJSON: `{
				"terraform_backends": [
					{"backend_kind": "s3", "bucket": "tf-shared", "bucket_is_literal": true, "key": "shared.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true}
				],
				"terraform_resources": [],
				"terraform_variables": [],
				"terraform_locals": []
			}`,
		},
	}

	inst, reader := newEnqueueInstruments(t)
	trigger := ConfigStateDriftRuntimeTrigger{
		Queue:       ReducerQueue{database: db},
		DB:          db,
		Instruments: inst,
	}

	// 1. Initial repo activation: unique succeeded reopened, inflight flagged, shared ambiguous untouched.
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoAScope, "repo-a-gen-1"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository(gen-1) error = %v", err)
	}
	if got := db.workItems[uniqueWI].status; got != "pending" {
		t.Fatalf("unique item status = %q, want pending", got)
	}
	if !db.workItems[uniqueWI].reopenedAtSet {
		t.Fatal("unique item reopened_at was not stamped")
	}
	if got := db.workItems[uniqueWI].lastRequeueReason; got != "cross_scope_replay" {
		t.Fatalf("unique item last_requeue_reason = %q, want cross_scope_replay", got)
	}
	if !db.workItems[inflightWI].crossScopeReplayRequired {
		t.Fatal("inflight item cross_scope_replay_required = false, want true")
	}
	if got := db.workItems[sharedWI].status; got != "succeeded" {
		t.Fatalf("ambiguous shared item status = %q, want succeeded (must NOT reopen ambiguous backend)", got)
	}
	fp1, hasFP := db.fingerprints[repoAScope]
	if !hasFP || fp1.fingerprint == "" {
		t.Fatal("fingerprint row not persisted for repo-a")
	}

	// 2. Unchanged TerraformBackend & TerraformResource facts on new generation must hit fingerprint gate and skip reopen.
	db.workItems[uniqueWI].status = "succeeded"
	db.workItems[uniqueWI].reopenedAtSet = false
	db.activeGen[repoAScope] = "repo-a-gen-2"
	db.files[0].generationID = "repo-a-gen-2"
	db.files[0].factID = "f-a-2"
	execCountBefore := len(db.execs)
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoAScope, "repo-a-gen-2"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository(gen-2 unchanged) error = %v", err)
	}
	if got := db.workItems[uniqueWI].status; got != "succeeded" {
		t.Fatalf("unchanged repo snapshot reopened unique item (status=%q), want succeeded", got)
	}
	if len(db.execs) != execCountBefore {
		t.Fatalf("unchanged repo snapshot executed %d writes, want 0", len(db.execs)-execCountBefore)
	}

	// 3. Changing TerraformResource must miss the fingerprint gate and reopen unique succeeded item again.
	db.activeGen[repoAScope] = "repo-a-gen-3"
	db.files[0].generationID = "repo-a-gen-3"
	db.files[0].factID = "f-a-3"
	db.files[0].contextJSON = `{
		"terraform_backends": [
			{"backend_kind": "s3", "bucket": "tf-prod", "bucket_is_literal": true, "key": "app.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true},
			{"backend_kind": "s3", "bucket": "tf-shared", "bucket_is_literal": true, "key": "shared.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true},
			{"backend_kind": "s3", "bucket": "tf-prod", "bucket_is_literal": true, "key": "inflight.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true}
		],
		"terraform_resources": [
			{"address": "aws_s3_bucket.app", "resource_type": "aws_s3_bucket", "resource_name": "app"},
			{"address": "aws_s3_bucket.logs", "resource_type": "aws_s3_bucket", "resource_name": "logs"}
		],
		"terraform_variables": [],
		"terraform_locals": []
	}`
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoAScope, "repo-a-gen-3"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository(gen-3 resource change) error = %v", err)
	}
	if got := db.workItems[uniqueWI].status; got != "pending" {
		t.Fatalf("resource-changed item status = %q, want pending", got)
	}
	if db.fingerprints[repoAScope].fingerprint == fp1.fingerprint {
		t.Fatal("fingerprint did not advance after TerraformResource change")
	}

	// 4. Changing TerraformBackend to a newly active state scope with no prior work item enqueues it,
	// and a superseded generation is skipped without touching fingerprints or work items.
	addedScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://tf-prod/added.tfstate", nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(added) error = %v", err)
	}
	addedGen := "state-gen-added-1"
	db.scopeKinds[addedScope.ScopeID] = string(scope.KindStateSnapshot)
	db.activeGen[addedScope.ScopeID] = addedGen
	db.activeGen[repoAScope] = "repo-a-gen-4"
	db.files[0].generationID = "repo-a-gen-4"
	db.files[0].factID = "f-a-4"
	db.files[0].contextJSON = `{
		"terraform_backends": [
			{"backend_kind": "s3", "bucket": "tf-prod", "bucket_is_literal": true, "key": "added.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true}
		],
		"terraform_resources": [],
		"terraform_variables": [],
		"terraform_locals": []
	}`
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoAScope, "repo-a-gen-4"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository(gen-4 backend change) error = %v", err)
	}
	addedWI := reducerWorkItemID(runtime.ReducerIntent{ScopeID: addedScope.ScopeID, GenerationID: addedGen, Domain: reducer.DomainConfigStateDrift})
	if got, ok := db.workItems[addedWI]; !ok || got.status != "pending" {
		t.Fatalf("missing config_state_drift item for new backend scope was not enqueued: %+v", db.workItems[addedWI])
	}

	// Superseded generation check: firing with gen-3 when activeGen is gen-4 must be a no-op.
	execCountBefore = len(db.execs)
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoAScope, "repo-a-gen-3"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository(superseded gen-3) error = %v", err)
	}
	if len(db.execs) != execCountBefore {
		t.Fatalf("superseded generation executed %d writes, want 0", len(db.execs)-execCountBefore)
	}
	if db.fingerprints[repoAScope].generationID != "repo-a-gen-4" {
		t.Fatalf("superseded generation overwrote fingerprint generation_id = %q, want repo-a-gen-4", db.fingerprints[repoAScope].generationID)
	}

	// 5. Non-Terraform repo with no prior fingerprint takes fast no-op path.
	nonTFRepo := "repo:github.com/example/docs-only"
	db.scopeKinds[nonTFRepo] = string(scope.KindRepository)
	db.activeGen[nonTFRepo] = "docs-gen-1"
	execCountBefore = len(db.execs)
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), nonTFRepo, "docs-gen-1"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository(non-tf) error = %v", err)
	}
	if len(db.execs) != execCountBefore {
		t.Fatalf("non-tf repo executed %d writes, want 0", len(db.execs)-execCountBefore)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterTotal(rm, "eshu_dp_reducer_requeue_total"); got < 3 {
		t.Fatalf("eshu_dp_reducer_requeue_total = %d, want >= 3 (2 reopens + 1 inflight flag)", got)
	}
	if got := counterTotal(rm, "eshu_dp_correlation_drift_intents_enqueued_total"); got != 1 {
		t.Fatalf("eshu_dp_correlation_drift_intents_enqueued_total = %d, want 1", got)
	}
	_ = terraformstate.BackendS3
}

func TestProjectorQueueAckDispatchesRepositoryTriggerWhenKindRepository(t *testing.T) {
	t.Parallel()

	var log []string
	var repoArgs [][2]string
	fake := repoTriggerHookFake{
		configStateDriftTriggerHookFake: configStateDriftTriggerHookFake{log: &log},
		repoArgs:                        &repoArgs,
	}

	queue := ProjectorQueue{
		database:                fake,
		LeaseOwner:              "test-owner",
		LeaseDuration:           time.Minute,
		ConfigStateDriftTrigger: fake,
	}
	work := projector.ScopeGenerationWork{
		WorkItemID: "work-repo-1",
		Scope: scope.IngestionScope{
			ScopeID:   "repo:github.com/example/infra",
			ScopeKind: scope.KindRepository,
		},
		Generation: scope.ScopeGeneration{GenerationID: "repo-gen-1"},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("Ack() error = %v", err)
	}
	if got, want := len(repoArgs), 1; got != want {
		t.Fatalf("TriggerConfigStateDriftForRepository calls = %d, want %d", got, want)
	}
	if repoArgs[0] != [2]string{"repo:github.com/example/infra", "repo-gen-1"} {
		t.Fatalf("repo trigger args = %v, want [repo:github.com/example/infra repo-gen-1]", repoArgs[0])
	}

	// Bootstrap-index must still refuse repository trigger too.
	repoArgs = nil
	queue.LeaseOwner = BootstrapIndexProjectorLeaseOwner
	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("Ack(bootstrap) error = %v", err)
	}
	if len(repoArgs) != 0 {
		t.Fatalf("bootstrap-index invoked repository trigger %v, want 0", repoArgs)
	}
}

type repoTriggerHookFake struct {
	configStateDriftTriggerHookFake
	repoArgs *[][2]string
}

func (f repoTriggerHookFake) TriggerConfigStateDriftForRepository(_ context.Context, scopeID, generationID string) error {
	*f.repoArgs = append(*f.repoArgs, [2]string{scopeID, generationID})
	return nil
}
