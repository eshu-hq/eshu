// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	"github.com/jackc/pgx/v5/pgconn"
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
	targetsJSON  string
}

type repoDriftRowsAffectedErrResult struct {
	err error
}

func (r repoDriftRowsAffectedErrResult) LastInsertId() (int64, error) { return 0, nil }
func (r repoDriftRowsAffectedErrResult) RowsAffected() (int64, error) { return 0, r.err }

type repoDriftFakeDB struct {
	mu              sync.Mutex
	activeGen       map[string]string
	scopeKinds      map[string]string
	repoLocal       map[string]string
	files           []repoDriftFakeFile
	fingerprints    map[string]repoDriftFakeFingerprint
	workItems       map[string]*repoDriftFakeWorkItem
	execs           []string
	queries         []string
	canonicalScans  int
	flagRowsErr     error
	execErrSequence []error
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

func (f *repoDriftFakeDB) Begin(context.Context) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fpBackup := make(map[string]repoDriftFakeFingerprint, len(f.fingerprints))
	for k, v := range f.fingerprints {
		fpBackup[k] = v
	}
	wiBackup := make(map[string]*repoDriftFakeWorkItem, len(f.workItems))
	for k, v := range f.workItems {
		copied := *v
		wiBackup[k] = &copied
	}
	return &repoDriftFakeTx{db: f, fpBackup: fpBackup, wiBackup: wiBackup}, nil
}

func (f *repoDriftFakeDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &repoDriftFakeTx{db: f, readOnly: true}, nil
}

func (f *repoDriftFakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, query)

	if len(f.execErrSequence) > 0 && !strings.Contains(query, "set_config") {
		err := f.execErrSequence[0]
		f.execErrSequence = f.execErrSequence[1:]
		if err != nil {
			return nil, err
		}
	}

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
		targetsJSON := "[]"
		switch raw := args[3].(type) {
		case string:
			targetsJSON = raw
		case []byte:
			targetsJSON = string(raw)
		}
		if f.activeGen[scopeID] != genID {
			return rowsAffectedResult{rowsAffected: 0}, nil
		}
		f.fingerprints[scopeID] = repoDriftFakeFingerprint{generationID: genID, fingerprint: fp, targetsJSON: targetsJSON}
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
		if f.flagRowsErr != nil {
			return repoDriftRowsAffectedErrResult{err: f.flagRowsErr}, nil
		}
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
		var affected int64
		for offset := 0; offset+2 < len(args); offset += reducerqueue.ColumnsPerReducerEnqueue {
			id, _ := args[offset].(string)
			scopeID, _ := args[offset+1].(string)
			genID, _ := args[offset+2].(string)
			if id == "" {
				continue
			}
			if _, exists := f.workItems[id]; exists {
				continue
			}
			f.workItems[id] = &repoDriftFakeWorkItem{
				workItemID:   id,
				scopeID:      scopeID,
				generationID: genID,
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
		rawTargets := []byte(fp.targetsJSON)
		if len(rawTargets) == 0 {
			rawTargets = []byte("[]")
		}
		return &queueFakeRows{rows: [][]any{{fp.fingerprint, rawTargets}}}, nil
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
		f.canonicalScans++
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
	case strings.Contains(query, "IS DISTINCT FROM") && strings.Contains(query, "fact_work_items"):
		return &queueFakeRows{}, nil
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
	db        *repoDriftFakeDB
	readOnly  bool
	committed bool
	fpBackup  map[string]repoDriftFakeFingerprint
	wiBackup  map[string]*repoDriftFakeWorkItem
}

func (t *repoDriftFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.db.QueryContext(ctx, query, args...)
}

func (t *repoDriftFakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.db.ExecContext(ctx, query, args...)
}

func (t *repoDriftFakeTx) Commit() error {
	t.committed = true
	return nil
}

func (t *repoDriftFakeTx) Rollback() error {
	if t.readOnly || t.committed {
		return nil
	}
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	t.db.fingerprints = t.fpBackup
	t.db.workItems = t.wiBackup
	return nil
}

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

	uniqueWI := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: uniqueScope.ScopeID, GenerationID: uniqueGen, Domain: reducer.DomainConfigStateDrift})
	sharedWI := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: sharedScope.ScopeID, GenerationID: sharedGen, Domain: reducer.DomainConfigStateDrift})
	inflightWI := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: inflightScope.ScopeID, GenerationID: inflightGen, Domain: reducer.DomainConfigStateDrift})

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
		Queue:       reducerqueue.NewReducerQueue(db, "", 0),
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
	addedWI := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: addedScope.ScopeID, GenerationID: addedGen, Domain: reducer.DomainConfigStateDrift})
	if got, ok := db.workItems[addedWI]; !ok || got.status != "pending" {
		t.Fatalf("missing config_state_drift item for new backend scope was not enqueued: %+v", db.workItems[addedWI])
	}
	if got := db.workItems[sharedWI].status; got != "pending" {
		t.Fatalf("de-conflicted shared item status = %q, want pending after Repo A dropped conflicting backend", got)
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
	if got := counterTotal(rm, "eshu_dp_reducer_requeue_total"); got < 4 {
		t.Fatalf("eshu_dp_reducer_requeue_total = %d, want >= 4 (3 reopens + 1 inflight flag)", got)
	}
	if got := counterTotal(rm, "eshu_dp_correlation_drift_intents_enqueued_total"); got != 1 {
		t.Fatalf("eshu_dp_correlation_drift_intents_enqueued_total = %d, want 1", got)
	}
	_ = coretfstate.BackendS3
}

func TestProjectorQueueAckDispatchesRepositoryTriggerWhenKindRepository(t *testing.T) {
	t.Parallel()

	var log []string
	var repoArgs [][2]string
	fake := repoTriggerHookFake{
		configStateDriftTriggerHookFake: configStateDriftTriggerHookFake{log: &log},
		repoArgs:                        &repoArgs,
	}

	queue := projectorqueue.NewProjectorQueue(fake, "test-owner", time.Minute)
	queue.ConfigStateDriftTrigger = fake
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
	queue.LeaseOwner = projectorqueue.BootstrapIndexProjectorLeaseOwner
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

func counterByOutcome(rm metricdata.ResourceMetrics, metricName, outcome string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if val, exists := dp.Attributes.Value("outcome"); exists && val.AsString() == outcome {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func makeS3BackendFactJSON(bucket, key string, withResource bool) string {
	res := `[]`
	if withResource {
		res = `[{"address":"aws_s3_bucket.app","resource_type":"aws_s3_bucket","resource_name":"app"}]`
	}
	return fmt.Sprintf(`{
		"terraform_backends":[{"backend_kind":"s3","bucket":%q,"bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}],
		"terraform_resources":%s,
		"terraform_variables":[],
		"terraform_locals":[]
	}`, bucket, key, res)
}

func TestConfigStateDriftRepositoryTriggerDeletionAndDeconflictionTransitions(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 6, 16, 0, 0, 0, time.UTC)
	fakeDB := newRepoDriftFakeDB()
	inst, reader := newEnqueueInstruments(t)
	trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(fakeDB, "", 0), DB: fakeDB, Instruments: inst}

	s1, _ := scope.NewTerraformStateSnapshotScope("", "s3", "s3://b1/a.tfstate", nil)
	s2, _ := scope.NewTerraformStateSnapshotScope("", "s3", "s3://b2/b.tfstate", nil)
	sShared, _ := scope.NewTerraformStateSnapshotScope("", "s3", "s3://b3/shared.tfstate", nil)
	for _, s := range []struct {
		id, gen string
	}{{s1.ScopeID, "sg-1"}, {s2.ScopeID, "sg-2"}, {sShared.ScopeID, "sg-shared"}} {
		fakeDB.scopeKinds[s.id] = string(scope.KindStateSnapshot)
		fakeDB.activeGen[s.id] = s.gen
		wi := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: s.id, GenerationID: s.gen, Domain: reducer.DomainConfigStateDrift})
		fakeDB.workItems[wi] = &repoDriftFakeWorkItem{workItemID: wi, scopeID: s.id, generationID: s.gen, status: "succeeded"}
	}

	repoA, repoB := "repo:github.com/example/a", "repo:github.com/example/b"
	fakeDB.scopeKinds[repoA] = string(scope.KindRepository)
	fakeDB.activeGen[repoA] = "a-gen-1"
	fakeDB.scopeKinds[repoB] = string(scope.KindRepository)
	fakeDB.activeGen[repoB] = "b-gen-1"

	fakeDB.files = []repoDriftFakeFile{
		{factID: "fa-1", scopeID: repoA, generationID: "a-gen-1", stableFactKey: "file:a.tf", repoID: "a", relativePath: "a.tf", observedAt: now, contextJSON: makeS3BackendFactJSON("b1", "a.tfstate", true)},
		{factID: "fa-2", scopeID: repoA, generationID: "a-gen-1", stableFactKey: "file:b.tf", repoID: "a", relativePath: "b.tf", observedAt: now, contextJSON: makeS3BackendFactJSON("b2", "b.tfstate", false)},
		{factID: "fb-1", scopeID: repoB, generationID: "b-gen-1", stableFactKey: "file:shared.tf", repoID: "b", relativePath: "shared.tf", observedAt: now, contextJSON: makeS3BackendFactJSON("b3", "shared.tfstate", false)},
	}

	// Initial trigger persists targets [s1, s2] and reopens both.
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoA, "a-gen-1"); err != nil {
		t.Fatalf("Trigger(a-gen-1) error = %v", err)
	}
	wi1 := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: s1.ScopeID, GenerationID: "sg-1", Domain: reducer.DomainConfigStateDrift})
	wi2 := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: s2.ScopeID, GenerationID: "sg-2", Domain: reducer.DomainConfigStateDrift})
	wiShared := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: sShared.ScopeID, GenerationID: "sg-shared", Domain: reducer.DomainConfigStateDrift})

	// Transition 1: remove b2 while keeping b1; both b1 (still owned) and b2 (deleted -> now unowned) reopen.
	fakeDB.workItems[wi1].status = "succeeded"
	fakeDB.workItems[wi2].status = "succeeded"
	fakeDB.activeGen[repoA] = "a-gen-2"
	fakeDB.files[0].generationID = "a-gen-2"
	fakeDB.files[0].factID = "fa-1b"
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoA, "a-gen-2"); err != nil {
		t.Fatalf("Trigger(a-gen-2 remove s2) error = %v", err)
	}
	if fakeDB.workItems[wi1].status != "pending" || fakeDB.workItems[wi2].status != "pending" {
		t.Fatalf("single backend removal statuses: wi1=%q wi2=%q, both want pending", fakeDB.workItems[wi1].status, fakeDB.workItems[wi2].status)
	}

	// Transition 2: remove last .tf file on repoA; s1 must reopen before fingerprint is cleared!
	fakeDB.workItems[wi1].status = "succeeded"
	fakeDB.activeGen[repoA] = "a-gen-3"
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoA, "a-gen-3"); err != nil {
		t.Fatalf("Trigger(a-gen-3 last .tf removed) error = %v", err)
	}
	if fakeDB.workItems[wi1].status != "pending" {
		t.Fatalf("last .tf removed wi1 status = %q, want pending", fakeDB.workItems[wi1].status)
	}
	if _, exists := fakeDB.fingerprints[repoA]; exists {
		t.Fatal("fingerprint row still exists after removing last .tf file")
	}

	// Next non-TF activation hits fast non_tf_skip.
	fakeDB.activeGen[repoA] = "a-gen-4"
	execBefore := len(fakeDB.execs)
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoA, "a-gen-4"); err != nil {
		t.Fatalf("Trigger(a-gen-4 subsequent non-tf) error = %v", err)
	}
	if len(fakeDB.execs) != execBefore {
		t.Fatalf("subsequent non-tf executed %d writes, want 0", len(fakeDB.execs)-execBefore)
	}

	// Transition 3: Repo A adds conflicting shared backend (ambiguous -> skipped), then drops it freeing Repo B!
	fakeDB.activeGen[repoA] = "a-gen-5"
	fakeDB.files = append(fakeDB.files, repoDriftFakeFile{
		factID: "fa-conflict", scopeID: repoA, generationID: "a-gen-5", stableFactKey: "file:conflict.tf", repoID: "a", relativePath: "conflict.tf", observedAt: now, contextJSON: makeS3BackendFactJSON("b3", "shared.tfstate", false),
	})
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoA, "a-gen-5"); err != nil {
		t.Fatalf("Trigger(a-gen-5 conflict) error = %v", err)
	}
	if fakeDB.workItems[wiShared].status != "succeeded" {
		t.Fatalf("ambiguous shared status = %q, want succeeded", fakeDB.workItems[wiShared].status)
	}
	fakeDB.activeGen[repoA] = "a-gen-6"
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoA, "a-gen-6"); err != nil {
		t.Fatalf("Trigger(a-gen-6 drop conflict) error = %v", err)
	}
	if fakeDB.workItems[wiShared].status != "pending" {
		t.Fatalf("after conflict cleared wiShared status = %q, want pending", fakeDB.workItems[wiShared].status)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeNonTFCleared); got != 2 {
		t.Fatalf("non_tf_cleared outcome count = %d, want 2", got)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeNonTFSkip); got != 1 {
		t.Fatalf("non_tf_skip outcome count = %d, want 1", got)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeAmbiguousSkipped); got != 1 {
		t.Fatalf("ambiguous_skipped outcome count = %d, want 1", got)
	}
}

func TestConfigStateDriftRepositoryTriggerBatchesCanonicalScan(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 6, 16, 15, 0, 0, time.UTC)
	fakeDB := newRepoDriftFakeDB()
	inst, reader := newEnqueueInstruments(t)
	trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(fakeDB, "", 0), DB: fakeDB, Instruments: inst}

	repoScope := "repo:github.com/example/multi"
	fakeDB.scopeKinds[repoScope] = string(scope.KindRepository)
	fakeDB.activeGen[repoScope] = "gen-1"

	var backendsJSON []string
	var workIDs []string
	for i := 0; i < 5; i++ {
		key := fmt.Sprintf("s%d.tfstate", i)
		s, err := scope.NewTerraformStateSnapshotScope("", "s3", fmt.Sprintf("s3://multi/%s", key), nil)
		if err != nil {
			t.Fatalf("NewTerraformStateSnapshotScope error = %v", err)
		}
		fakeDB.scopeKinds[s.ScopeID] = string(scope.KindStateSnapshot)
		fakeDB.activeGen[s.ScopeID] = fmt.Sprintf("sg-%d", i)
		wi := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: s.ScopeID, GenerationID: fakeDB.activeGen[s.ScopeID], Domain: reducer.DomainConfigStateDrift})
		fakeDB.workItems[wi] = &repoDriftFakeWorkItem{workItemID: wi, scopeID: s.ScopeID, generationID: fakeDB.activeGen[s.ScopeID], status: "succeeded"}
		workIDs = append(workIDs, wi)
		backendsJSON = append(backendsJSON, fmt.Sprintf(`{"backend_kind":"s3","bucket":"multi","bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}`, key))
	}
	fakeDB.files = []repoDriftFakeFile{{
		factID: "f-multi", scopeID: repoScope, generationID: "gen-1", stableFactKey: "file:main.tf", repoID: "multi", relativePath: "main.tf", observedAt: now,
		contextJSON: fmt.Sprintf(`{"terraform_backends":[%s],"terraform_resources":[],"terraform_variables":[],"terraform_locals":[]}`, strings.Join(backendsJSON, ",")),
	}}

	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoScope, "gen-1"); err != nil {
		t.Fatalf("TriggerConfigStateDriftForRepository() error = %v", err)
	}
	if fakeDB.canonicalScans != 1 {
		t.Fatalf("canonicalScans = %d, want 1 across 5 active backends (zero N+1 scans)", fakeDB.canonicalScans)
	}
	for _, wi := range workIDs {
		if fakeDB.workItems[wi].status != "pending" {
			t.Fatalf("work item %q status = %q, want pending", wi, fakeDB.workItems[wi].status)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeReopened); got != 1 {
		t.Fatalf("reopened outcome = %d, want 1", got)
	}
}

func TestConfigStateDriftRepositoryTriggerRowsAffectedChunkingAndContentionRetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 6, 16, 30, 0, 0, time.UTC)
	// 1. Over-500-item chunking check (505 owned active backends -> 2 batches of 500 + 5).
	chunkDB := newRepoDriftFakeDB()
	repoScope := "repo:github.com/example/scale"
	chunkDB.scopeKinds[repoScope] = string(scope.KindRepository)
	chunkDB.activeGen[repoScope] = "gen-1"
	var backendsJSON []string
	for i := 0; i < 505; i++ {
		key := fmt.Sprintf("state-%04d.tfstate", i)
		s, err := scope.NewTerraformStateSnapshotScope("", "s3", fmt.Sprintf("s3://scale/%s", key), nil)
		if err != nil {
			t.Fatalf("NewTerraformStateSnapshotScope error = %v", err)
		}
		chunkDB.scopeKinds[s.ScopeID] = string(scope.KindStateSnapshot)
		chunkDB.activeGen[s.ScopeID] = fmt.Sprintf("sg-%04d", i)
		wi := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{ScopeID: s.ScopeID, GenerationID: chunkDB.activeGen[s.ScopeID], Domain: reducer.DomainConfigStateDrift})
		chunkDB.workItems[wi] = &repoDriftFakeWorkItem{workItemID: wi, scopeID: s.ScopeID, generationID: chunkDB.activeGen[s.ScopeID], status: "succeeded"}
		backendsJSON = append(backendsJSON, fmt.Sprintf(`{"backend_kind":"s3","bucket":"scale","bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}`, key))
	}
	chunkDB.files = []repoDriftFakeFile{{
		factID: "f-scale", scopeID: repoScope, generationID: "gen-1", stableFactKey: "file:main.tf", repoID: "scale", relativePath: "main.tf", observedAt: now,
		contextJSON: fmt.Sprintf(`{"terraform_backends":[%s],"terraform_resources":[],"terraform_variables":[],"terraform_locals":[]}`, strings.Join(backendsJSON, ",")),
	}}

	trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(chunkDB, "", 0), DB: chunkDB}
	if err := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoScope, "gen-1"); err != nil {
		t.Fatalf("Trigger(505 items) error = %v", err)
	}
	var flagExecs, reopenExecs int
	for _, stmt := range chunkDB.execs {
		if strings.Contains(stmt, "cross_scope_replay_required = TRUE") {
			flagExecs++
		} else if strings.Contains(stmt, "status = 'pending'") && strings.Contains(stmt, "UPDATE fact_work_items") {
			reopenExecs++
		}
	}
	if flagExecs != 2 || reopenExecs != 2 {
		t.Fatalf("505-item chunked execs: flag=%d reopen=%d, want 2 and 2", flagExecs, reopenExecs)
	}

	// 2. RowsAffected() error on flag query must be propagated (never swallowed) and roll back.
	errDB := newRepoDriftFakeDB()
	errDB.scopeKinds[repoScope] = string(scope.KindRepository)
	errDB.activeGen[repoScope] = "gen-1"
	s1, _ := scope.NewTerraformStateSnapshotScope("", "s3", "s3://err/a.tfstate", nil)
	errDB.scopeKinds[s1.ScopeID] = string(scope.KindStateSnapshot)
	errDB.activeGen[s1.ScopeID] = "sg-1"
	errDB.files = []repoDriftFakeFile{{
		factID: "f-err", scopeID: repoScope, generationID: "gen-1", stableFactKey: "file:main.tf", repoID: "err", relativePath: "main.tf", observedAt: now,
		contextJSON: makeS3BackendFactJSON("err", "a.tfstate", false),
	}}
	wantRowsErr := errors.New("rows affected driver failure")
	errDB.flagRowsErr = wantRowsErr
	inst, reader := newEnqueueInstruments(t)
	errTrigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(errDB, "", 0), DB: errDB, Instruments: inst}
	execsBeforeNonTransient := len(errDB.execs)
	if err := errTrigger.TriggerConfigStateDriftForRepository(context.Background(), repoScope, "gen-1"); !errors.Is(err, wantRowsErr) {
		t.Fatalf("Trigger with flag RowsAffected err = %v, want %v", err, wantRowsErr)
	}
	if _, exists := errDB.fingerprints[repoScope]; exists {
		t.Fatal("fingerprint committed despite flag RowsAffected error")
	}
	nonTransientAttempts := 0
	for _, stmt := range errDB.execs[execsBeforeNonTransient:] {
		if strings.Contains(stmt, "set_config") {
			nonTransientAttempts++
		}
	}
	if nonTransientAttempts != 1 {
		t.Fatalf("non-transient error triggered %d transaction attempts, want 1 (no retry)", nonTransientAttempts)
	}

	// 2b. Persistent transient contention (40001) stops after CompletionWakeMaxContentionRetries retries.
	errDB.flagRowsErr = nil
	errDB.execErrSequence = []error{
		&pgconn.PgError{Code: "40001"},
		&pgconn.PgError{Code: "40001"},
		&pgconn.PgError{Code: "40001"},
		&pgconn.PgError{Code: "40001"},
	}
	execsBeforeCap := len(errDB.execs)
	if err := errTrigger.TriggerConfigStateDriftForRepository(context.Background(), repoScope, "gen-1"); err == nil {
		t.Fatal("Trigger with persistent 40001 contention error = nil, want error")
	}
	cappedAttempts := 0
	for _, stmt := range errDB.execs[execsBeforeCap:] {
		if strings.Contains(stmt, "set_config") {
			cappedAttempts++
		}
	}
	if cappedAttempts != 3 {
		t.Fatalf("persistent 40001 contention ran %d attempts, want 3 (1 initial + 2 retries)", cappedAttempts)
	}

	// 3. Transient contention (40001) on tx write retries and succeeds cleanly.
	errDB.execErrSequence = []error{&pgconn.PgError{Code: "40001"}}
	if err := errTrigger.TriggerConfigStateDriftForRepository(context.Background(), repoScope, "gen-1"); err != nil {
		t.Fatalf("Trigger with transient 40001 retry error = %v", err)
	}
	if _, exists := errDB.fingerprints[repoScope]; !exists {
		t.Fatal("fingerprint not committed after contention retry")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeError); got != 2 {
		t.Fatalf("error outcome count = %d, want 2", got)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeReopened); got != 1 {
		t.Fatalf("reopened outcome count = %d, want 1", got)
	}
	_ = tfstate.RepoReopenFingerprintState{}
}

func TestConfigStateDriftRepositoryTriggerDoesNotRetryNonTransientPgError(t *testing.T) {
	t.Parallel()

	classifyCases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "non-pg error", err: errors.New("connection reset"), want: false},
		{name: "lock_not_available 55P03", err: &pgconn.PgError{Code: "55P03"}, want: true},
		{name: "deadlock_detected 40P01", err: fmt.Errorf("tx: %w", &pgconn.PgError{Code: "40P01"}), want: true},
		{name: "serialization_failure 40001", err: &pgconn.PgError{Code: "40001"}, want: true},
		{name: "unique_violation 23505", err: &pgconn.PgError{Code: "23505"}, want: false},
		{name: "undefined_table 42P01", err: fmt.Errorf("tx: %w", &pgconn.PgError{Code: "42P01"}), want: false},
		{name: "invalid_text_representation 22P02", err: &pgconn.PgError{Code: "22P02"}, want: false},
	}
	for _, tc := range classifyCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTransientRepoReopenContention(tc.err); got != tc.want {
				t.Fatalf("isTransientRepoReopenContention(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}

	now := time.Date(2026, time.December, 6, 16, 45, 0, 0, time.UTC)
	dbFake := newRepoDriftFakeDB()
	repoScope := "repo:github.com/example/non-transient-pg"
	dbFake.scopeKinds[repoScope] = string(scope.KindRepository)
	dbFake.activeGen[repoScope] = "gen-1"
	s1, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://err/non-transient.tfstate", nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope error = %v", err)
	}
	dbFake.scopeKinds[s1.ScopeID] = string(scope.KindStateSnapshot)
	dbFake.activeGen[s1.ScopeID] = "sg-1"
	dbFake.files = []repoDriftFakeFile{{
		factID: "f-non-transient", scopeID: repoScope, generationID: "gen-1", stableFactKey: "file:main.tf", repoID: "err", relativePath: "main.tf", observedAt: now,
		contextJSON: makeS3BackendFactJSON("err", "non-transient.tfstate", false),
	}}
	dbFake.execErrSequence = []error{
		&pgconn.PgError{Code: "42P01", Message: "undefined table"},
		&pgconn.PgError{Code: "42P01", Message: "undefined table"},
	}

	trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(dbFake, "", 0), DB: dbFake}
	gotErr := trigger.TriggerConfigStateDriftForRepository(context.Background(), repoScope, "gen-1")
	var pgErr *pgconn.PgError
	if !errors.As(gotErr, &pgErr) || pgErr.Code != "42P01" {
		t.Fatalf("Trigger with non-transient PgError = %v, want SQLSTATE 42P01", gotErr)
	}
	attempts := 0
	for _, stmt := range dbFake.execs {
		if strings.Contains(stmt, "set_config") {
			attempts++
		}
	}
	if attempts != 1 {
		t.Fatalf("non-transient PgError 42P01 ran %d attempts, want 1 (no retry)", attempts)
	}
	if _, exists := dbFake.fingerprints[repoScope]; exists {
		t.Fatal("fingerprint committed despite non-transient PgError")
	}
}
