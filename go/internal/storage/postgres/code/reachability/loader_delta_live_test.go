// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason Live PostgreSQL 18 proof for delta-generation code-reachability lineage folding, watermark stamping, fail-closed missing/pruned/incomplete/cyclic base handling, deleted-file edge retraction, callee-move rebinding, and unfenced filesystem delta chains
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	codeintel "github.com/eshu-hq/eshu/go/internal/reducer/code/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reachabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability"
)

type deltaLiveSeeder struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	suffix string
}

func newDeltaLiveSeeder(t *testing.T, ctx context.Context, db *sql.DB) *deltaLiveSeeder {
	t.Helper()
	return &deltaLiveSeeder{t: t, ctx: ctx, db: db, suffix: routeLivenessTestSuffix(t)}
}

func (s *deltaLiveSeeder) exec(q string, args ...any) {
	s.t.Helper()
	if _, err := s.db.ExecContext(s.ctx, q, args...); err != nil {
		s.t.Fatalf("seed exec %q: %v", q, err)
	}
}

func (s *deltaLiveSeeder) registerCleanup(scopeID, repoID string) {
	s.t.Helper()
	registerRouteLivenessCleanup(s.t, s.db, scopeID, repoID)
	s.t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = s.db.ExecContext(cctx, `DELETE FROM fact_records WHERE scope_id = $1`, scopeID)
		scopeHash := deltaLiveRetentionHash("scope", scopeID)
		_, _ = s.db.ExecContext(cctx, `DELETE FROM generation_retention_events WHERE scope_id_hash = $1`, scopeHash)
	})
}

func deltaLiveRetentionHash(kind, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

func (s *deltaLiveSeeder) insertScope(scopeID, activeGenID string, at time.Time) {
	s.exec(`INSERT INTO ingestion_scopes
	  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
	   observed_at, ingested_at, status, active_generation_id, payload)
	  VALUES ($1,'repository','git',$1,'git',$1,$2,$2,'active',$3,'{}'::jsonb)`,
		scopeID, at, activeGenID)
}

type seedGenOpts struct {
	genID       string
	scopeID     string
	status      string
	isDelta     bool
	commitSHA   string
	baselineSHA string
	unionSHA    string
	incremental bool
	at          time.Time
}

func (s *deltaLiveSeeder) insertGeneration(o seedGenOpts) {
	payload := "{}"
	if o.incremental {
		payload = `{"delta_incremental":"true"}`
	}
	var commit, baseline, union any
	if o.commitSHA != "" {
		commit = o.commitSHA
	}
	if o.baselineSHA != "" {
		baseline = o.baselineSHA
	}
	if o.unionSHA != "" {
		union = o.unionSHA
	}
	s.exec(`INSERT INTO scope_generations
	  (generation_id, scope_id, trigger_kind, source_commit_sha, delta_baseline_commit_sha,
	   delta_union_base_commit_sha, is_delta, observed_at, ingested_at, status, activated_at, payload)
	  VALUES ($1,$2,'manual',$3,$4,$5,$6,$7,$7,$8,$7,$9::jsonb)`,
		o.genID, o.scopeID, commit, baseline, union, o.isDelta, o.at, o.status, payload)
}

func (s *deltaLiveSeeder) insertAcceptanceAndWork(scopeID, repoID, runID, genID string, at time.Time, work map[string]string) {
	s.exec(`INSERT INTO shared_projection_acceptance
	  (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
	  VALUES ($1,$2,$3,$4,$5,$5)`, scopeID, repoID, runID, genID, at)
	if work == nil {
		work = map[string]string{
			"code_call_materialization":   "succeeded",
			"inheritance_materialization": "succeeded",
		}
	}
	for domain, status := range work {
		s.exec(`INSERT INTO fact_work_items
		  (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, payload, created_at, updated_at)
		  VALUES ($1,$2,$3,'reducer',$4,$5,1,'{}'::jsonb,$6,$6)`,
			"wi-"+genID+"-"+domain, scopeID, genID, domain, status, at)
	}
}

func (s *deltaLiveSeeder) insertRepoFact(scopeID, genID, repoID, repoPath string, isDelta bool, changed, deleted []string, at time.Time) {
	payload := map[string]any{
		"repo_id": repoID,
		"path":    repoPath,
	}
	if isDelta {
		payload["delta_generation"] = true
		payload["delta_relative_paths"] = changed
		payload["delta_deleted_relative_paths"] = deleted
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		s.t.Fatalf("marshal repo fact: %v", err)
	}
	s.exec(`INSERT INTO fact_records
	  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key,
	   observed_at, ingested_at, payload)
	  VALUES ($1,$2,$3,'repository','code',$1,'git',$1,$4,$4,$5::jsonb)`,
		"fact-repo-"+genID, scopeID, genID, at, raw)
}

func (s *deltaLiveSeeder) insertIntent(id, domain, scopeID, repoID, runID, genID string, payload map[string]any, completedAt *time.Time, createdAt time.Time) {
	raw, err := json.Marshal(payload)
	if err != nil {
		s.t.Fatalf("marshal intent: %v", err)
	}
	s.exec(`INSERT INTO shared_projection_intents
	  (intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id, repository_id,
	   source_run_id, generation_id, payload, created_at, completed_at)
	  VALUES ($1,$2,$3,$4,$3,$3,$5,$6,$7::jsonb,$8,$9)`,
		id, domain, repoID, scopeID, runID, genID, raw, createdAt, completedAt)
}

func (s *deltaLiveSeeder) insertEntity(entityID, repoID, relPath, entityType, name string, meta map[string]any, at time.Time) {
	if meta == nil {
		meta = map[string]any{}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		s.t.Fatalf("marshal entity meta: %v", err)
	}
	s.exec(`INSERT INTO content_entities
	  (entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, language, source_cache, metadata, indexed_at)
	  VALUES ($1,$2,$3,$4,$5,1,10,'go','',$6::jsonb,$7)`,
		entityID, repoID, relPath, entityType, name, raw, at)
}

func (s *deltaLiveSeeder) insertRetentionPruneEvent(scopeID, genID string, at time.Time) {
	scopeHash := deltaLiveRetentionHash("scope", scopeID)
	genHash := deltaLiveRetentionHash("generation", genID)
	eventID := deltaLiveRetentionHash("event", scopeHash+"\x00"+genHash+"\x00test")
	s.exec(`INSERT INTO generation_retention_events
	  (event_id, scope_id_hash, generation_id_hash, scope_class, policy_scope, policy_revision,
	   reason, row_counts, pruned_at)
	  VALUES ($1,$2,$3,'repository','default','test','superseded_window_expired','{}'::jsonb,$4)`,
		eventID, scopeHash, genHash, at)
}

func assertWatermarkExists(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, repoID string, wantExists bool) {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM code_reachability_repository_watermarks
	  WHERE scope_id = $1 AND generation_id = $2 AND repository_id = $3`,
		scopeID, genID, repoID).Scan(&count); err != nil {
		t.Fatalf("query watermark: %v", err)
	}
	if wantExists && count != 1 {
		t.Fatalf("watermark count for (%s, %s, %s) = %d, want 1", scopeID, genID, repoID, count)
	}
	if !wantExists && count != 0 {
		t.Fatalf("watermark count for (%s, %s, %s) = %d, want 0 (fail-closed)", scopeID, genID, repoID, count)
	}
}

// TestDeltaReachabilityChainedFencedProjectsAndStampsWatermark is scenario 1:
// an active chained delta F -> D1 -> D2 (including absolute caller_file /
// callee_file paths from native code_calls) is scheduled, folded, projected by
// codeintel.CodeReachabilityProjectionRunner, and stamps its watermark.
func TestDeltaReachabilityChainedFencedProjectsAndStampsWatermark(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	seeder := newDeltaLiveSeeder(t, ctx, db)

	scopeID := "scope-delta-chain-" + seeder.suffix
	repoID := "repo-delta-chain-" + seeder.suffix
	seeder.registerCleanup(scopeID, repoID)

	t0 := time.Date(2000, 1, 1, 1, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	repoPath := "/workspace/repos/app"

	genF, runF := "gen-f-"+seeder.suffix, "run-f-"+seeder.suffix
	genD1, runD1 := "gen-d1-"+seeder.suffix, "run-d1-"+seeder.suffix
	genD2, runD2 := "gen-d2-"+seeder.suffix, "run-d2-"+seeder.suffix

	seeder.insertScope(scopeID, genD2, t2)
	seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-a", at: t0})
	seeder.insertGeneration(seedGenOpts{genID: genD1, scopeID: scopeID, status: "superseded", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-a", unionSHA: "sha-a", incremental: true, at: t1})
	seeder.insertGeneration(seedGenOpts{genID: genD2, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-c", baselineSHA: "sha-b", unionSHA: "sha-a", incremental: true, at: t2})

	seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, nil)
	seeder.insertAcceptanceAndWork(scopeID, repoID, runD1, genD1, t1, nil)
	seeder.insertAcceptanceAndWork(scopeID, repoID, runD2, genD2, t2, nil)

	seeder.insertRepoFact(scopeID, genF, repoID, repoPath, false, nil, nil, t0)
	seeder.insertRepoFact(scopeID, genD1, repoID, repoPath, true, []string{"src/mid.go"}, nil, t1)
	seeder.insertRepoFact(scopeID, genD2, repoID, repoPath, true, []string{"src/leaf.go"}, nil, t2)

	// Live entities in content_entities after D2.
	rootID := "e:" + seeder.suffix + ":root"
	midID := "e:" + seeder.suffix + ":mid"
	oldLeafID := "e:" + seeder.suffix + ":old_leaf"
	newLeafID := "e:" + seeder.suffix + ":new_leaf"
	tailID := "e:" + seeder.suffix + ":tail"

	seeder.insertEntity(rootID, repoID, "src/main.go", "Function", "main", map[string]any{"dead_code_root_kinds": []string{"go.main_function"}}, t0)
	seeder.insertEntity(midID, repoID, "src/mid.go", "Function", "mid", nil, t1)
	seeder.insertEntity(newLeafID, repoID, "src/leaf.go", "Function", "newLeaf", nil, t2)
	seeder.insertEntity(tailID, repoID, "src/tail.go", "Function", "tail", nil, t2)

	// F: main -> mid (untouched in D1/D2), mid -> old_leaf (retracted by D1).
	seeder.insertIntent("i-f-1-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": rootID, "callee_entity_id": midID,
		"caller_file": repoPath + "/src/main.go", "callee_file": repoPath + "/src/mid.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t0, t0)
	seeder.insertIntent("i-f-2-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": midID, "callee_entity_id": oldLeafID,
		"caller_file": repoPath + "/src/mid.go", "callee_file": repoPath + "/src/leaf.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t0, t0)
	// D1: mid -> new_leaf (plus a refresh intent that must be ignored).
	seeder.insertIntent("i-d1-refresh-"+seeder.suffix, "code_calls", scopeID, repoID, runD1, genD1, map[string]any{
		"action": "refresh", "caller_entity_id": midID, "callee_entity_id": oldLeafID,
	}, &t1, t1)
	seeder.insertIntent("i-d1-1-"+seeder.suffix, "code_calls", scopeID, repoID, runD1, genD1, map[string]any{
		"caller_entity_id": midID, "callee_entity_id": newLeafID,
		"caller_file": repoPath + "/src/mid.go", "callee_file": repoPath + "/src/leaf.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t1, t1)
	// D2: new_leaf -> tail.
	seeder.insertIntent("i-d2-1-"+seeder.suffix, "code_calls", scopeID, repoID, runD2, genD2, map[string]any{
		"caller_entity_id": newLeafID, "callee_entity_id": tailID,
		"caller_file": repoPath + "/src/leaf.go", "callee_file": repoPath + "/src/tail.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t2, t2)

	var observed []string
	store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
	store.DeltaLoadObserver = func(_ context.Context, outcome string) {
		observed = append(observed, outcome)
	}
	runner := &codeintel.CodeReachabilityProjectionRunner{
		InputLoader: store,
		RowWriter:   store,
		Config:      codeintel.CodeReachabilityProjectionRunnerConfig{BatchLimit: 100},
	}

	res, err := runner.ProcessOnce(ctx, t2.Add(time.Minute))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	if res.InputsProcessed < 1 {
		t.Fatalf("InputsProcessed = %d, want >= 1", res.InputsProcessed)
	}
	if len(observed) == 0 || observed[0] != reachabilitystore.DeltaLoadOutcomeLoaded {
		t.Fatalf("DeltaLoadObserver outcomes = %v, want %q", observed, reachabilitystore.DeltaLoadOutcomeLoaded)
	}

	assertWatermarkExists(t, ctx, db, scopeID, genD2, repoID, true)
	latest, err := store.ListLatestByEntities(ctx, repoID, []string{rootID, midID, newLeafID, tailID, oldLeafID})
	if err != nil {
		t.Fatalf("ListLatestByEntities() error = %v", err)
	}
	for _, wantLive := range []string{rootID, midID, newLeafID, tailID} {
		if _, ok := latest[wantLive]; !ok {
			t.Fatalf("expected %s reachable in delta projection, got %+v", wantLive, latest)
		}
	}
	if _, leaked := latest[oldLeafID]; leaked {
		t.Fatalf("retracted old leaf %s must not be reachable: %+v", oldLeafID, latest[oldLeafID])
	}
}

// TestDeltaReachabilityNegativeCasesFailClosed is scenario 2: missing base,
// retention-pruned base, incomplete base, and cyclic chain all fail closed
// with zero watermark stamped, WARN logged, and "base_unavailable" observed.
func TestDeltaReachabilityNegativeCasesFailClosed(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	cases := []struct {
		name  string
		setup func(seeder *deltaLiveSeeder, scopeID, repoID, genD, runD string, t0, t1 time.Time)
	}{
		{
			name: "missing_base",
			setup: func(seeder *deltaLiveSeeder, scopeID, repoID, genD, runD string, t0, t1 time.Time) {
				seeder.insertScope(scopeID, genD, t1)
				seeder.insertGeneration(seedGenOpts{genID: genD, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-missing", unionSHA: "sha-missing", incremental: true, at: t1})
				seeder.insertAcceptanceAndWork(scopeID, repoID, runD, genD, t1, nil)
				seeder.insertRepoFact(scopeID, genD, repoID, "/repo", true, []string{"a.go"}, nil, t1)
				seeder.insertIntent("i-"+genD, "code_calls", scopeID, repoID, runD, genD, map[string]any{
					"caller_entity_id": "e:a", "callee_entity_id": "e:b", "caller_file": "/repo/a.go",
				}, &t1, t1)
			},
		},
		{
			name: "retention_pruned_base",
			setup: func(seeder *deltaLiveSeeder, scopeID, repoID, genD, runD string, t0, t1 time.Time) {
				genF, runF := "gen-f-"+genD, "run-f-"+genD
				seeder.insertScope(scopeID, genD, t1)
				seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-a", at: t0})
				seeder.insertGeneration(seedGenOpts{genID: genD, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-a", unionSHA: "sha-a", incremental: true, at: t1})
				seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, nil)
				seeder.insertAcceptanceAndWork(scopeID, repoID, runD, genD, t1, nil)
				seeder.insertRepoFact(scopeID, genD, repoID, "/repo", true, []string{"a.go"}, nil, t1)
				seeder.insertRetentionPruneEvent(scopeID, genF, t1)
				seeder.insertIntent("i-"+genD, "code_calls", scopeID, repoID, runD, genD, map[string]any{
					"caller_entity_id": "e:a", "callee_entity_id": "e:b", "caller_file": "/repo/a.go",
				}, &t1, t1)
			},
		},
		{
			name: "incomplete_base",
			setup: func(seeder *deltaLiveSeeder, scopeID, repoID, genD, runD string, t0, t1 time.Time) {
				genF, runF := "gen-f-"+genD, "run-f-"+genD
				seeder.insertScope(scopeID, genD, t1)
				seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-a", at: t0})
				seeder.insertGeneration(seedGenOpts{genID: genD, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-a", unionSHA: "sha-a", incremental: true, at: t1})
				seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, map[string]string{
					"code_call_materialization":   "failed",
					"inheritance_materialization": "succeeded",
				})
				seeder.insertAcceptanceAndWork(scopeID, repoID, runD, genD, t1, nil)
				seeder.insertRepoFact(scopeID, genD, repoID, "/repo", true, []string{"a.go"}, nil, t1)
				seeder.insertIntent("i-"+genD, "code_calls", scopeID, repoID, runD, genD, map[string]any{
					"caller_entity_id": "e:a", "callee_entity_id": "e:b", "caller_file": "/repo/a.go",
				}, &t1, t1)
			},
		},
		{
			name: "retention_pruned_intermediate",
			setup: func(seeder *deltaLiveSeeder, scopeID, repoID, genD, runD string, t0, t1 time.Time) {
				genF, runF := "gen-f-"+genD, "run-f-"+genD
				genD1, runD1 := "gen-d1-"+genD, "run-d1-"+genD
				t2 := t1.Add(time.Minute)
				seeder.insertScope(scopeID, genD, t2)
				seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-a", at: t0})
				seeder.insertGeneration(seedGenOpts{genID: genD1, scopeID: scopeID, status: "superseded", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-a", unionSHA: "sha-a", incremental: true, at: t1})
				seeder.insertGeneration(seedGenOpts{genID: genD, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-c", baselineSHA: "sha-b", unionSHA: "sha-a", incremental: true, at: t2})
				seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, nil)
				seeder.insertAcceptanceAndWork(scopeID, repoID, runD1, genD1, t1, nil)
				seeder.insertAcceptanceAndWork(scopeID, repoID, runD, genD, t2, nil)
				seeder.insertRepoFact(scopeID, genD1, repoID, "/repo", true, []string{"a.go"}, nil, t1)
				seeder.insertRepoFact(scopeID, genD, repoID, "/repo", true, []string{"b.go"}, nil, t2)
				seeder.insertRetentionPruneEvent(scopeID, genD1, t2)
				seeder.insertIntent("i-"+genD, "code_calls", scopeID, repoID, runD, genD, map[string]any{
					"caller_entity_id": "e:a", "callee_entity_id": "e:b", "caller_file": "/repo/b.go",
				}, &t2, t2)
			},
		},
		{
			name: "cyclic_chain",
			setup: func(seeder *deltaLiveSeeder, scopeID, repoID, genD, runD string, t0, t1 time.Time) {
				genD1, runD1 := "gen-d1-"+genD, "run-d1-"+genD
				seeder.insertScope(scopeID, genD, t1)
				// D1(A, baseline=B) <-> D2(B, baseline=A), no full root at union_base=sha-root.
				seeder.insertGeneration(seedGenOpts{genID: genD1, scopeID: scopeID, status: "superseded", isDelta: true, commitSHA: "sha-a", baselineSHA: "sha-b", unionSHA: "sha-root", incremental: true, at: t0})
				seeder.insertGeneration(seedGenOpts{genID: genD, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-a", unionSHA: "sha-root", incremental: true, at: t1})
				seeder.insertAcceptanceAndWork(scopeID, repoID, runD1, genD1, t0, nil)
				seeder.insertAcceptanceAndWork(scopeID, repoID, runD, genD, t1, nil)
				seeder.insertRepoFact(scopeID, genD1, repoID, "/repo", true, []string{"a.go"}, nil, t0)
				seeder.insertRepoFact(scopeID, genD, repoID, "/repo", true, []string{"b.go"}, nil, t1)
				seeder.insertIntent("i-"+genD, "code_calls", scopeID, repoID, runD, genD, map[string]any{
					"caller_entity_id": "e:a", "callee_entity_id": "e:b", "caller_file": "/repo/b.go",
				}, &t1, t1)
			},
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seeder := newDeltaLiveSeeder(t, ctx, db)
			scopeID := fmt.Sprintf("scope-neg-%s-%s", tc.name, seeder.suffix)
			repoID := fmt.Sprintf("repo-neg-%s-%s", tc.name, seeder.suffix)
			genD := fmt.Sprintf("gen-d-%s-%s", tc.name, seeder.suffix)
			runD := fmt.Sprintf("run-d-%s-%s", tc.name, seeder.suffix)
			seeder.registerCleanup(scopeID, repoID)

			t0 := time.Date(2000, 1, 2, i, 0, 0, 0, time.UTC)
			t1 := t0.Add(time.Minute)
			tc.setup(seeder, scopeID, repoID, genD, runD, t0, t1)

			var logs bytes.Buffer
			var outcomes []string
			store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
			store.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			store.DeltaLoadObserver = func(_ context.Context, outcome string) {
				outcomes = append(outcomes, outcome)
			}

			inputs, err := store.LoadPendingCodeReachabilityInputs(ctx, 1000)
			if err != nil {
				t.Fatalf("LoadPendingCodeReachabilityInputs() error = %v", err)
			}
			for _, in := range inputs {
				if in.ScopeID == scopeID {
					t.Fatalf("fail-closed case %s returned projection input: %+v", tc.name, in)
				}
			}
			assertWatermarkExists(t, ctx, db, scopeID, genD, repoID, false)

			sawUnavailable := false
			for _, o := range outcomes {
				if o == reachabilitystore.DeltaLoadOutcomeBaseUnavailable {
					sawUnavailable = true
				}
			}
			if !sawUnavailable {
				t.Fatalf("case %s: DeltaLoadObserver outcomes = %v, want %q", tc.name, outcomes, reachabilitystore.DeltaLoadOutcomeBaseUnavailable)
			}
			if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), scopeID) {
				t.Fatalf("case %s: expected structured WARN log mentioning %s, got:\n%s", tc.name, scopeID, logs.String())
			}
		})
	}
}

// TestDeltaReachabilityDeletedFileAndCalleeReconciliation covers scenarios 3 & 4:
// deleted-file retraction (source & target), moved callee unambiguous rebind
// (SCIP symbol & unique name/type), deleted/renamed callee drop, cross-repo
// callee preservation, and inheritance_edges deleted-parent drop.
func TestDeltaReachabilityDeletedFileAndCalleeReconciliation(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	seeder := newDeltaLiveSeeder(t, ctx, db)

	scopeID := "scope-delta-reconcile-" + seeder.suffix
	repoID := "repo-delta-reconcile-" + seeder.suffix
	otherRepoID := "repo-other-cross-" + seeder.suffix
	seeder.registerCleanup(scopeID, repoID)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM content_entities WHERE repo_id = $1`, otherRepoID)
	})

	t0 := time.Date(2000, 1, 3, 1, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	repoPath := "/workspace/repos/reconcile"

	genF, runF := "gen-f-"+seeder.suffix, "run-f-"+seeder.suffix
	genD1, runD1 := "gen-d1-"+seeder.suffix, "run-d1-"+seeder.suffix

	seeder.insertScope(scopeID, genD1, t1)
	seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-f", at: t0})
	seeder.insertGeneration(seedGenOpts{genID: genD1, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-d1", baselineSHA: "sha-f", unionSHA: "sha-f", incremental: true, at: t1})
	seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, nil)
	seeder.insertAcceptanceAndWork(scopeID, repoID, runD1, genD1, t1, nil)
	seeder.insertRepoFact(scopeID, genF, repoID, repoPath, false, nil, nil, t0)
	seeder.insertRepoFact(scopeID, genD1, repoID, repoPath, true, []string{"src/moved.go"}, []string{"src/deleted.go"}, t1)

	callerID := "e:" + seeder.suffix + ":caller"
	deletedCallerID := "e:" + seeder.suffix + ":del_caller"
	deletedTargetID := "e:" + seeder.suffix + ":del_target"
	movedOldSCIP := "e:" + seeder.suffix + ":moved_scip_old"
	movedNewSCIP := "e:" + seeder.suffix + ":moved_scip_new"
	movedOldName := "e:" + seeder.suffix + ":moved_name_old"
	movedNewName := "e:" + seeder.suffix + ":moved_name_new"
	renamedOld := "e:" + seeder.suffix + ":renamed_old"
	crossRepoTarget := "e:" + seeder.suffix + ":cross_target"
	childID := "e:" + seeder.suffix + ":child"
	deletedParentID := "e:" + seeder.suffix + ":del_parent"
	liveParentID := "e:" + seeder.suffix + ":live_parent"

	// Live entities post-D1 (deleted.go entities, old moved IDs, renamedOld, deletedParentID are absent).
	seeder.insertEntity(callerID, repoID, "src/caller.go", "Function", "main", map[string]any{"dead_code_root_kinds": []string{"go.main_function"}}, t0)
	seeder.insertEntity(movedNewSCIP, repoID, "src/moved.go", "Function", "Run", map[string]any{"scip_symbol": "scip-go app/moved/Run()."}, t1)
	seeder.insertEntity(movedNewName, repoID, "src/moved.go", "Function", "Helper", nil, t1)
	seeder.insertEntity("e:"+seeder.suffix+":renamed_now", repoID, "src/moved.go", "Function", "RenamedNow", nil, t1)
	seeder.insertEntity(crossRepoTarget, otherRepoID, "src/deleted.go", "Function", "CrossFn", nil, t0)
	seeder.insertEntity(childID, repoID, "src/child.go", "Class", "Child", nil, t0)
	seeder.insertEntity(liveParentID, repoID, "src/parent.go", "Class", "Parent", nil, t0)

	// Base full F edges:
	// 1. Sourced in deleted.go -> retracted by D1 deleted path.
	seeder.insertIntent("i-del-src-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": deletedCallerID, "callee_entity_id": liveParentID,
		"caller_file": repoPath + "/src/deleted.go", "callee_file": repoPath + "/src/parent.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t0, t0)
	// 2. Targeting deleted.go -> dropped by target liveness / netDeleted.
	seeder.insertIntent("i-del-tgt-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": callerID, "callee_entity_id": deletedTargetID,
		"caller_file": repoPath + "/src/caller.go", "callee_file": repoPath + "/src/deleted.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t0, t0)
	// 3. Targeting moved callee (SCIP symbol rebind).
	seeder.insertIntent("i-mov-scip-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": callerID, "callee_entity_id": movedOldSCIP,
		"caller_file": repoPath + "/src/caller.go", "callee_file": repoPath + "/src/moved.go",
		"callee_symbol": "scip-go app/moved/Run().", "callee_entity_type": "Function", "full_name": "moved.Run",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t0, t0)
	// 4. Targeting moved callee (unique relative_path + entity_name + entity_type rebind).
	seeder.insertIntent("i-mov-name-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": callerID, "callee_entity_id": movedOldName,
		"caller_file": repoPath + "/src/caller.go", "callee_file": repoPath + "/src/moved.go",
		"callee_entity_type": "Function", "full_name": "moved.Helper",
		"relationship_type": "CALLS", "resolution_method": "import_exact",
	}, &t0, t0)
	// 5. Targeting renamed callee -> dropped.
	seeder.insertIntent("i-ren-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": callerID, "callee_entity_id": renamedOld,
		"caller_file": repoPath + "/src/caller.go", "callee_file": repoPath + "/src/moved.go",
		"callee_entity_type": "Function", "full_name": "OldName",
		"relationship_type": "CALLS", "resolution_method": "import_exact",
	}, &t0, t0)
	// 6. Targeting live cross-repo callee (even though its relative path matches local deleted.go) -> preserved.
	seeder.insertIntent("i-xrepo-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": callerID, "callee_entity_id": crossRepoTarget,
		"caller_file": repoPath + "/src/caller.go", "callee_file": "src/deleted.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t0, t0)
	// 7. Inheritance edge with deleted parent -> dropped.
	seeder.insertIntent("i-inh-del-"+seeder.suffix, "inheritance_edges", scopeID, repoID, runF, genF, map[string]any{
		"child_entity_id": childID, "parent_entity_id": deletedParentID,
		"child_path": "src/child.go", "relationship_type": "INHERITS", "resolution_method": "ast",
	}, &t0, t0)
	// 8. Inheritance edge with live parent -> preserved.
	seeder.insertIntent("i-inh-live-"+seeder.suffix, "inheritance_edges", scopeID, repoID, runF, genF, map[string]any{
		"child_entity_id": childID, "parent_entity_id": liveParentID,
		"child_path": "src/child.go", "relationship_type": "INHERITS", "resolution_method": "ast",
	}, &t0, t0)

	// D1 completed refresh intent (no new edges needed to schedule D1).
	seeder.insertIntent("i-d1-ref-"+seeder.suffix, "code_calls", scopeID, repoID, runD1, genD1, map[string]any{
		"action": "refresh", "repo_id": repoID,
	}, &t1, t1)

	store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
	inputs, err := store.LoadPendingCodeReachabilityInputs(ctx, 1000)
	if err != nil {
		t.Fatalf("LoadPendingCodeReachabilityInputs() error = %v", err)
	}
	var gotInput *codeintel.CodeReachabilityProjectionInput
	for i := range inputs {
		if inputs[i].ScopeID == scopeID {
			gotInput = &inputs[i]
			break
		}
	}
	if gotInput == nil {
		t.Fatalf("delta candidate %s not returned by LoadPendingCodeReachabilityInputs", scopeID)
	}

	gotPairs := map[string]bool{}
	for _, e := range gotInput.Edges {
		gotPairs[e.SourceEntityID+"->"+e.TargetEntityID+":"+e.RelationshipType] = true
	}
	wantPairs := map[string]bool{
		callerID + "->" + movedNewSCIP + ":CALLS":    true,
		callerID + "->" + movedNewName + ":CALLS":    true,
		callerID + "->" + crossRepoTarget + ":CALLS": true,
		childID + "->" + liveParentID + ":INHERITS":  true,
	}
	if len(gotPairs) != len(wantPairs) {
		t.Fatalf("reconciled edges =\n%v\nwant:\n%v", gotPairs, wantPairs)
	}
	for k := range wantPairs {
		if !gotPairs[k] {
			t.Fatalf("missing expected reconciled edge %q in %v", k, gotPairs)
		}
	}
}

// TestDeltaReachabilityUnfencedFilesystemChain is scenario 5: an unfenced
// incremental filesystem delta (delta_incremental = true, empty commit SHAs)
// resolves [F, D1, D2] by (activated_at, generation_id), folds effective edges,
// and stamps its watermark.
func TestDeltaReachabilityUnfencedFilesystemChain(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	seeder := newDeltaLiveSeeder(t, ctx, db)

	scopeID := "scope-delta-fs-" + seeder.suffix
	repoID := "repo-delta-fs-" + seeder.suffix
	seeder.registerCleanup(scopeID, repoID)

	t0 := time.Date(2000, 1, 4, 1, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	repoPath := "/fs/repos/localapp"

	genF, runF := "gen-fs-f-"+seeder.suffix, "run-fs-f-"+seeder.suffix
	genD1, runD1 := "gen-fs-d1-"+seeder.suffix, "run-fs-d1-"+seeder.suffix
	genD2, runD2 := "gen-fs-d2-"+seeder.suffix, "run-fs-d2-"+seeder.suffix

	seeder.insertScope(scopeID, genD2, t2)
	// Empty commit SHAs on all three generations; delta_incremental=true on D1 & D2.
	seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, at: t0})
	seeder.insertGeneration(seedGenOpts{genID: genD1, scopeID: scopeID, status: "superseded", isDelta: true, incremental: true, at: t1})
	seeder.insertGeneration(seedGenOpts{genID: genD2, scopeID: scopeID, status: "active", isDelta: true, incremental: true, at: t2})

	seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, nil)
	seeder.insertAcceptanceAndWork(scopeID, repoID, runD1, genD1, t1, nil)
	seeder.insertAcceptanceAndWork(scopeID, repoID, runD2, genD2, t2, nil)

	seeder.insertRepoFact(scopeID, genF, repoID, repoPath, false, nil, nil, t0)
	seeder.insertRepoFact(scopeID, genD1, repoID, repoPath, true, []string{"pkg/b.go"}, nil, t1)
	seeder.insertRepoFact(scopeID, genD2, repoID, repoPath, true, []string{"pkg/c.go"}, nil, t2)

	rootID := "e:" + seeder.suffix + ":fs_root"
	bID := "e:" + seeder.suffix + ":fs_b"
	cID := "e:" + seeder.suffix + ":fs_c"
	seeder.insertEntity(rootID, repoID, "pkg/a.go", "Function", "main", map[string]any{"dead_code_root_kinds": []string{"go.main_function"}}, t0)
	seeder.insertEntity(bID, repoID, "pkg/b.go", "Function", "stepB", nil, t1)
	seeder.insertEntity(cID, repoID, "pkg/c.go", "Function", "stepC", nil, t2)

	seeder.insertIntent("i-fs-f-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
		"caller_entity_id": rootID, "callee_entity_id": bID,
		"caller_file": repoPath + "/pkg/a.go", "callee_file": repoPath + "/pkg/b.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t0, t0)
	seeder.insertIntent("i-fs-d1-"+seeder.suffix, "code_calls", scopeID, repoID, runD1, genD1, map[string]any{
		"caller_entity_id": bID, "callee_entity_id": cID,
		"caller_file": repoPath + "/pkg/b.go", "callee_file": repoPath + "/pkg/c.go",
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &t1, t1)
	seeder.insertIntent("i-fs-d2-"+seeder.suffix, "code_calls", scopeID, repoID, runD2, genD2, map[string]any{
		"action": "refresh", "repo_id": repoID,
	}, &t2, t2)

	store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
	runner := &codeintel.CodeReachabilityProjectionRunner{
		InputLoader: store,
		RowWriter:   store,
		Config:      codeintel.CodeReachabilityProjectionRunnerConfig{BatchLimit: 100},
	}
	if _, err := runner.ProcessOnce(ctx, t2.Add(time.Minute)); err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	assertWatermarkExists(t, ctx, db, scopeID, genD2, repoID, true)
	latest, err := store.ListLatestByEntities(ctx, repoID, []string{rootID, bID, cID})
	if err != nil {
		t.Fatalf("ListLatestByEntities() error = %v", err)
	}
	for _, id := range []string{rootID, bID, cID} {
		if _, ok := latest[id]; !ok {
			t.Fatalf("unfenced filesystem delta: expected %s reachable, got %+v", id, latest)
		}
	}
}

// TestDeltaReachabilityGitRevertAndLegacyCumulative verifies two lineage edge
// cases on live PostgreSQL: (1) a git-revert chain F(A) -> D1(B) -> D2(A) ->
// D3(C) walks strictly backward in (activated_at, generation_id) without
// cycling or skipping D2(A), and (2) a legacy cumulative delta
// (delta_incremental != true, union_base = A) folds [F, Dk] directly even when
// an intermediate delta is absent.
func TestDeltaReachabilityGitRevertAndLegacyCumulative(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)

	t.Run("git_revert_chain", func(t *testing.T) {
		seeder := newDeltaLiveSeeder(t, ctx, db)
		scopeID := "scope-delta-revert-" + seeder.suffix
		repoID := "repo-delta-revert-" + seeder.suffix
		seeder.registerCleanup(scopeID, repoID)

		t0 := time.Date(2000, 1, 5, 1, 0, 0, 0, time.UTC)
		t1, t2, t3 := t0.Add(time.Minute), t0.Add(2*time.Minute), t0.Add(3*time.Minute)
		genF, runF := "gen-rev-f-"+seeder.suffix, "run-rev-f-"+seeder.suffix
		genD1, runD1 := "gen-rev-d1-"+seeder.suffix, "run-rev-d1-"+seeder.suffix
		genD2, runD2 := "gen-rev-d2-"+seeder.suffix, "run-rev-d2-"+seeder.suffix
		genD3, runD3 := "gen-rev-d3-"+seeder.suffix, "run-rev-d3-"+seeder.suffix

		seeder.insertScope(scopeID, genD3, t3)
		seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-a", at: t0})
		seeder.insertGeneration(seedGenOpts{genID: genD1, scopeID: scopeID, status: "superseded", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-a", unionSHA: "sha-a", incremental: true, at: t1})
		seeder.insertGeneration(seedGenOpts{genID: genD2, scopeID: scopeID, status: "superseded", isDelta: true, commitSHA: "sha-a", baselineSHA: "sha-b", unionSHA: "sha-a", incremental: true, at: t2})
		seeder.insertGeneration(seedGenOpts{genID: genD3, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-c", baselineSHA: "sha-a", unionSHA: "sha-a", incremental: true, at: t3})

		for _, r := range []struct {
			gen, run string
			at       time.Time
		}{{genF, runF, t0}, {genD1, runD1, t1}, {genD2, runD2, t2}, {genD3, runD3, t3}} {
			seeder.insertAcceptanceAndWork(scopeID, repoID, r.run, r.gen, r.at, nil)
		}
		seeder.insertRepoFact(scopeID, genF, repoID, "/repo", false, nil, nil, t0)
		seeder.insertRepoFact(scopeID, genD1, repoID, "/repo", true, []string{"src/a.go"}, nil, t1)
		seeder.insertRepoFact(scopeID, genD2, repoID, "/repo", true, []string{"src/a.go"}, nil, t2)
		seeder.insertRepoFact(scopeID, genD3, repoID, "/repo", true, []string{"src/c.go"}, nil, t3)

		rootID := "e:" + seeder.suffix + ":rev_root"
		aID := "e:" + seeder.suffix + ":rev_a"
		cID := "e:" + seeder.suffix + ":rev_c"
		seeder.insertEntity(rootID, repoID, "src/a.go", "Function", "main", map[string]any{"dead_code_root_kinds": []string{"go.main_function"}}, t2)
		seeder.insertEntity(aID, repoID, "src/b.go", "Function", "helperA", nil, t0)
		seeder.insertEntity(cID, repoID, "src/c.go", "Function", "helperC", nil, t3)

		// D2 reverted src/a.go to call helperA; D3 added src/c.go calling helperC.
		seeder.insertIntent("i-rev-d1-"+seeder.suffix, "code_calls", scopeID, repoID, runD1, genD1, map[string]any{
			"caller_entity_id": rootID, "callee_entity_id": cID, "caller_file": "/repo/src/a.go",
		}, &t1, t1)
		seeder.insertIntent("i-rev-d2-"+seeder.suffix, "code_calls", scopeID, repoID, runD2, genD2, map[string]any{
			"caller_entity_id": rootID, "callee_entity_id": aID, "caller_file": "/repo/src/a.go",
		}, &t2, t2)
		seeder.insertIntent("i-rev-d3-"+seeder.suffix, "code_calls", scopeID, repoID, runD3, genD3, map[string]any{
			"caller_entity_id": aID, "callee_entity_id": cID, "caller_file": "/repo/src/c.go",
		}, &t3, t3)

		store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
		inputs, err := store.LoadPendingCodeReachabilityInputs(ctx, 1000)
		if err != nil {
			t.Fatalf("LoadPendingCodeReachabilityInputs() error = %v", err)
		}
		var found *codeintel.CodeReachabilityProjectionInput
		for i := range inputs {
			if inputs[i].ScopeID == scopeID {
				found = &inputs[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("git-revert delta %s not loaded", scopeID)
		}
		if len(found.Edges) != 2 {
			t.Fatalf("git-revert edges = %+v, want 2 edges (root->a and a->c)", found.Edges)
		}
	})

	t.Run("legacy_cumulative_delta", func(t *testing.T) {
		seeder := newDeltaLiveSeeder(t, ctx, db)
		scopeID := "scope-delta-legacy-" + seeder.suffix
		repoID := "repo-delta-legacy-" + seeder.suffix
		seeder.registerCleanup(scopeID, repoID)

		t0 := time.Date(2000, 1, 5, 2, 0, 0, 0, time.UTC)
		t2 := t0.Add(2 * time.Minute)
		genF, runF := "gen-leg-f-"+seeder.suffix, "run-leg-f-"+seeder.suffix
		genD2, runD2 := "gen-leg-d2-"+seeder.suffix, "run-leg-d2-"+seeder.suffix

		seeder.insertScope(scopeID, genD2, t2)
		seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-a", at: t0})
		// Legacy cumulative D2: baseline=sha-b (absent!), union_base=sha-a, incremental=false.
		seeder.insertGeneration(seedGenOpts{genID: genD2, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-c", baselineSHA: "sha-b", unionSHA: "sha-a", incremental: false, at: t2})
		seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, nil)
		seeder.insertAcceptanceAndWork(scopeID, repoID, runD2, genD2, t2, nil)
		seeder.insertRepoFact(scopeID, genF, repoID, "/repo", false, nil, nil, t0)
		seeder.insertRepoFact(scopeID, genD2, repoID, "/repo", true, []string{"src/b.go"}, nil, t2)

		rootID := "e:" + seeder.suffix + ":leg_root"
		midID := "e:" + seeder.suffix + ":leg_mid"
		leafID := "e:" + seeder.suffix + ":leg_leaf"
		seeder.insertEntity(rootID, repoID, "src/a.go", "Function", "main", map[string]any{"dead_code_root_kinds": []string{"go.main_function"}}, t0)
		seeder.insertEntity(midID, repoID, "src/b.go", "Function", "mid", nil, t2)
		seeder.insertEntity(leafID, repoID, "src/c.go", "Function", "leaf", nil, t2)

		seeder.insertIntent("i-leg-f-"+seeder.suffix, "code_calls", scopeID, repoID, runF, genF, map[string]any{
			"caller_entity_id": rootID, "callee_entity_id": midID, "caller_file": "/repo/src/a.go",
		}, &t0, t0)
		seeder.insertIntent("i-leg-d2-"+seeder.suffix, "code_calls", scopeID, repoID, runD2, genD2, map[string]any{
			"caller_entity_id": midID, "callee_entity_id": leafID, "caller_file": "/repo/src/b.go",
		}, &t2, t2)

		store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
		inputs, err := store.LoadPendingCodeReachabilityInputs(ctx, 1000)
		if err != nil {
			t.Fatalf("LoadPendingCodeReachabilityInputs() error = %v", err)
		}
		var found *codeintel.CodeReachabilityProjectionInput
		for i := range inputs {
			if inputs[i].ScopeID == scopeID {
				found = &inputs[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("legacy cumulative delta %s not loaded", scopeID)
		}
		if len(found.Edges) != 2 {
			t.Fatalf("legacy cumulative edges = %+v, want 2 edges", found.Edges)
		}
	})
}

// TestDeltaReachabilityHeadOfLineStarvationPaginatesPastRefusedDeltas proves
// R-F1 + M-6 on live PostgreSQL 18: limit+2 older base_unavailable delta repos
// (plus one pre-v2 legacy unfenced non-incremental delta excluded at the SQL
// gate) must not starve a newer healthy repository; a single
// LoadPendingCodeReachabilityInputs(ctx, limit) / runner.ProcessOnce call
// paginates past the refused candidates, loads the healthy repo, and stamps its
// watermark.
func TestDeltaReachabilityHeadOfLineStarvationPaginatesPastRefusedDeltas(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	seeder := newDeltaLiveSeeder(t, ctx, db)

	const limit = 3
	baseTime := time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)

	// Seed limit+2 older active delta repos whose base full generation is missing.
	for i := 0; i < limit+2; i++ {
		at := baseTime.Add(time.Duration(i) * time.Minute)
		scopeID := fmt.Sprintf("scope-starve-bad-%d-%s", i, seeder.suffix)
		repoID := fmt.Sprintf("repo-starve-bad-%d-%s", i, seeder.suffix)
		genD := fmt.Sprintf("gen-starve-bad-%d-%s", i, seeder.suffix)
		runD := fmt.Sprintf("run-starve-bad-%d-%s", i, seeder.suffix)
		seeder.registerCleanup(scopeID, repoID)
		seeder.insertScope(scopeID, genD, at)
		seeder.insertGeneration(seedGenOpts{
			genID: genD, scopeID: scopeID, status: "active", isDelta: true,
			commitSHA: "sha-new", baselineSHA: "sha-missing", unionSHA: "sha-missing",
			incremental: true, at: at,
		})
		seeder.insertAcceptanceAndWork(scopeID, repoID, runD, genD, at, nil)
		seeder.insertRepoFact(scopeID, genD, repoID, "/repo", true, []string{"a.go"}, nil, at)
		seeder.insertIntent("i-"+genD, "code_calls", scopeID, repoID, runD, genD, map[string]any{
			"caller_entity_id": "e:a", "callee_entity_id": "e:b", "caller_file": "/repo/a.go",
		}, &at, at)
	}

	// Seed a legacy unfenced non-incremental delta older than the healthy repo;
	// ReachabilityRunGateSQL must exclude it so it neither starves nor logs.
	legacyAt := baseTime.Add(time.Duration(limit+2) * time.Minute)
	legacyScopeID := "scope-starve-legacy-" + seeder.suffix
	legacyRepoID := "repo-starve-legacy-" + seeder.suffix
	legacyGenID := "gen-starve-legacy-" + seeder.suffix
	legacyRunID := "run-starve-legacy-" + seeder.suffix
	seeder.registerCleanup(legacyScopeID, legacyRepoID)
	seeder.insertScope(legacyScopeID, legacyGenID, legacyAt)
	seeder.insertGeneration(seedGenOpts{
		genID: legacyGenID, scopeID: legacyScopeID, status: "active", isDelta: true,
		incremental: false, at: legacyAt,
	})
	seeder.insertAcceptanceAndWork(legacyScopeID, legacyRepoID, legacyRunID, legacyGenID, legacyAt, nil)
	seeder.insertIntent("i-"+legacyGenID, "code_calls", legacyScopeID, legacyRepoID, legacyRunID, legacyGenID, map[string]any{
		"caller_entity_id": "e:a", "callee_entity_id": "e:b",
	}, &legacyAt, legacyAt)

	// Seed 1 newer healthy full repository after all refused deltas.
	healthyAt := baseTime.Add(time.Duration(limit+3) * time.Minute)
	healthyScopeID := "scope-starve-healthy-" + seeder.suffix
	healthyRepoID := "repo-starve-healthy-" + seeder.suffix
	healthyGenID := "gen-starve-healthy-" + seeder.suffix
	healthyRunID := "run-starve-healthy-" + seeder.suffix
	seeder.registerCleanup(healthyScopeID, healthyRepoID)
	seeder.insertScope(healthyScopeID, healthyGenID, healthyAt)
	seeder.insertGeneration(seedGenOpts{
		genID: healthyGenID, scopeID: healthyScopeID, status: "active", isDelta: false,
		commitSHA: "sha-healthy", at: healthyAt,
	})
	seeder.insertAcceptanceAndWork(healthyScopeID, healthyRepoID, healthyRunID, healthyGenID, healthyAt, nil)

	rootID := "e:" + seeder.suffix + ":healthy_root"
	leafID := "e:" + seeder.suffix + ":healthy_leaf"
	seeder.insertEntity(rootID, healthyRepoID, "main.go", "Function", "main", map[string]any{"dead_code_root_kinds": []string{"go.main_function"}}, healthyAt)
	seeder.insertEntity(leafID, healthyRepoID, "leaf.go", "Function", "leaf", nil, healthyAt)
	seeder.insertIntent("i-"+healthyGenID, "code_calls", healthyScopeID, healthyRepoID, healthyRunID, healthyGenID, map[string]any{
		"caller_entity_id": rootID, "callee_entity_id": leafID,
		"relationship_type": "CALLS", "resolution_method": "scip",
	}, &healthyAt, healthyAt)

	var logs bytes.Buffer
	store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
	store.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))

	inputs, err := store.LoadPendingCodeReachabilityInputs(ctx, limit)
	if err != nil {
		t.Fatalf("LoadPendingCodeReachabilityInputs(limit=%d) error = %v", limit, err)
	}
	var healthyInput *codeintel.CodeReachabilityProjectionInput
	for i := range inputs {
		if inputs[i].ScopeID == healthyScopeID {
			healthyInput = &inputs[i]
			break
		}
	}
	if healthyInput == nil {
		t.Fatalf("healthy repo %s was starved by %d older refused delta repos; got inputs = %+v", healthyScopeID, limit+2, inputs)
	}
	if strings.Contains(logs.String(), legacyScopeID) {
		t.Fatalf("legacy unfenced non-incremental delta %s should be excluded by ReachabilityRunGateSQL without refusing/logging:\n%s", legacyScopeID, logs.String())
	}

	// Run one projection pass with BatchLimit=limit and confirm the healthy repo
	// gets projected and watermarked in one cycle.
	runner := &codeintel.CodeReachabilityProjectionRunner{
		InputLoader: store,
		RowWriter:   store,
		Config:      codeintel.CodeReachabilityProjectionRunnerConfig{BatchLimit: limit},
	}
	if _, err := runner.ProcessOnce(ctx, healthyAt.Add(time.Minute)); err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	assertWatermarkExists(t, ctx, db, healthyScopeID, healthyGenID, healthyRepoID, true)
	assertWatermarkExists(t, ctx, db, legacyScopeID, legacyGenID, legacyRepoID, false)
}

// TestDeltaReachabilitySupersededGenerationMidPollFailsClosed proves M-10 on
// live PostgreSQL 18: if a candidate delta generation is superseded after
// candidate selection and before the delta snapshot begins, loading fails
// closed without reading newer content_entities.
func TestDeltaReachabilitySupersededGenerationMidPollFailsClosed(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	seeder := newDeltaLiveSeeder(t, ctx, db)

	scopeID := "scope-superseded-midpoll-" + seeder.suffix
	repoID := "repo-superseded-midpoll-" + seeder.suffix
	seeder.registerCleanup(scopeID, repoID)

	t0 := time.Date(2000, 1, 6, 1, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	genF, runF := "gen-sm-f-"+seeder.suffix, "run-sm-f-"+seeder.suffix
	genD1, runD1 := "gen-sm-d1-"+seeder.suffix, "run-sm-d1-"+seeder.suffix
	genD2 := "gen-sm-d2-" + seeder.suffix

	// Active generation has moved on to D2; D1 is now superseded.
	seeder.insertScope(scopeID, genD2, t2)
	seeder.insertGeneration(seedGenOpts{genID: genF, scopeID: scopeID, status: "superseded", isDelta: false, commitSHA: "sha-a", at: t0})
	seeder.insertGeneration(seedGenOpts{genID: genD1, scopeID: scopeID, status: "superseded", isDelta: true, commitSHA: "sha-b", baselineSHA: "sha-a", unionSHA: "sha-a", incremental: true, at: t1})
	seeder.insertGeneration(seedGenOpts{genID: genD2, scopeID: scopeID, status: "active", isDelta: true, commitSHA: "sha-c", baselineSHA: "sha-b", unionSHA: "sha-a", incremental: true, at: t2})
	seeder.insertAcceptanceAndWork(scopeID, repoID, runF, genF, t0, nil)
	seeder.insertAcceptanceAndWork(scopeID, repoID, runD1, genD1, t1, nil)

	var logs bytes.Buffer
	store := reachabilitystore.NewCodeReachabilityStore(postgres.SQLDB{DB: db})
	store.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))

	edges, ok, err := reachabilitystore.LoadDeltaCodeReachabilityEdges(store, ctx, scopeID, repoID, runD1, genD1)
	if err != nil {
		t.Fatalf("LoadDeltaCodeReachabilityEdges() error = %v", err)
	}
	if ok || len(edges) != 0 {
		t.Fatalf("superseded mid-poll delta returned (edges=%+v, ok=%v), want (nil, false)", edges, ok)
	}
	if !strings.Contains(logs.String(), "target_generation_superseded") {
		t.Fatalf("expected target_generation_superseded WARN log, got:\n%s", logs.String())
	}
}
