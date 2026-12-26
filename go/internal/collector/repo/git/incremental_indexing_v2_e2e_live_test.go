// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason End-to-end Incremental Indexing v2 equivalence proof comparing full reindex against chained filesystem+git incremental deltas (add, modify, rename, delete, callee line move, empty file) across canonical graph materialization, content search, and dead-code reachability on live PostgreSQL 18
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	codecallmat "github.com/eshu-hq/eshu/go/internal/reducer/code/call/materialization"
	"github.com/eshu-hq/eshu/go/internal/reducer/codeintel"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/inheritance"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reachabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// e2eCanonicalGraphState applies CanonicalMaterialization writes and delta
// retractions in-memory so the E2E proof compares converged graph state
// (files, entities, imports) between Full(B) and Full(A) + Delta(D1) + Delta(D2).
type e2eCanonicalGraphState struct {
	files    map[string]struct{}
	entities map[string][]string // relative_path -> sorted "type:name:line"
	imports  map[string][]string // relative_path -> sorted imported module names
}

func newE2ECanonicalGraphState() *e2eCanonicalGraphState {
	return &e2eCanonicalGraphState{
		files:    map[string]struct{}{},
		entities: map[string][]string{},
		imports:  map[string][]string{},
	}
}

func (g *e2eCanonicalGraphState) Write(_ context.Context, mat canonical.CanonicalMaterialization) error {
	if !mat.DeltaProjection {
		g.files = map[string]struct{}{}
		g.entities = map[string][]string{}
		g.imports = map[string][]string{}
	} else {
		for _, deleted := range mat.DeltaDeletedFilePaths {
			rel := normalizeE2ERelPath(mat.Repository.Path, deleted)
			delete(g.files, rel)
			delete(g.entities, rel)
			delete(g.imports, rel)
		}
		for _, touched := range mat.DeltaFilePaths {
			rel := normalizeE2ERelPath(mat.Repository.Path, touched)
			delete(g.entities, rel)
			delete(g.imports, rel)
		}
	}
	for _, f := range mat.Files {
		rel := normalizeE2ERelPath(mat.Repository.Path, f.RelativePath)
		if rel == "" {
			rel = normalizeE2ERelPath(mat.Repository.Path, f.Path)
		}
		g.files[rel] = struct{}{}
	}
	for _, e := range mat.Entities {
		rel := normalizeE2ERelPath(mat.Repository.Path, e.RelativePath)
		if rel == "" {
			rel = normalizeE2ERelPath(mat.Repository.Path, e.FilePath)
		}
		g.entities[rel] = append(g.entities[rel], fmt.Sprintf("%s:%s:%d", e.Label, e.EntityName, e.StartLine))
	}
	for _, imp := range mat.Imports {
		rel := normalizeE2ERelPath(mat.Repository.Path, imp.FilePath)
		g.imports[rel] = append(g.imports[rel], imp.ModuleName)
	}
	for rel := range g.entities {
		sort.Strings(g.entities[rel])
		g.entities[rel] = slices.Compact(g.entities[rel])
	}
	for rel := range g.imports {
		sort.Strings(g.imports[rel])
		g.imports[rel] = slices.Compact(g.imports[rel])
	}
	return nil
}

func normalizeE2ERelPath(repoRoot, raw string) string {
	clean := filepath.ToSlash(strings.TrimSpace(raw))
	root := strings.TrimSuffix(filepath.ToSlash(strings.TrimSpace(repoRoot)), "/")
	if root != "" && strings.HasPrefix(clean, root+"/") {
		return strings.TrimPrefix(clean, root+"/")
	}
	return strings.TrimPrefix(clean, "./")
}

type e2eIntentRecorder struct{}

func (e2eIntentRecorder) Enqueue(_ context.Context, intents []projectorruntime.ReducerIntent) (projectorruntime.IntentResult, error) {
	return projectorruntime.IntentResult{Count: len(intents)}, nil
}

type e2eSharedIntentWriter struct {
	database db.ExecQueryer
	now      time.Time
}

func (w e2eSharedIntentWriter) UpsertIntents(ctx context.Context, rows []sharedintent.Row) error {
	for _, row := range rows {
		payloadJSON, err := jsonMarshalE2E(row.Payload)
		if err != nil {
			return err
		}
		if _, err := w.database.ExecContext(ctx, `
INSERT INTO shared_projection_intents (
    intent_id, projection_domain, partition_key, scope_id,
    acceptance_unit_id, repository_id, source_run_id, generation_id,
    partition_hash, payload, created_at, completed_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,0,$9::jsonb,$10,$10)
ON CONFLICT (intent_id) DO UPDATE SET
    payload = EXCLUDED.payload,
    completed_at = EXCLUDED.completed_at`,
			row.IntentID, row.ProjectionDomain, row.PartitionKey, row.ScopeID,
			row.AcceptanceUnitID, row.RepositoryID, row.SourceRunID, row.GenerationID,
			payloadJSON, w.now,
		); err != nil {
			return fmt.Errorf("upsert shared intent %s: %w", row.IntentID, err)
		}
	}
	return nil
}

func jsonMarshalE2E(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func writeE2EFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func seedE2EGoRepo(t *testing.T, root string) {
	t.Helper()
	writeE2EFile(t, filepath.Join(root, "go.mod"), "module example.com/e2ev2\n\ngo 1.24\n")
	writeE2EFile(t, filepath.Join(root, "main.go"), `package main

import (
	"net/http"

	"example.com/e2ev2/legacy"
	"example.com/e2ev2/util"
)

func ServeApp(w http.ResponseWriter, r *http.Request) {
	util.Keep()
	util.MoveMe()
	legacy.Old()
}
`)
	writeE2EFile(t, filepath.Join(root, "util", "util.go"), `package util

func Keep() string { return "keep" }

func MoveMe() string { return "move" }
`)
	writeE2EFile(t, filepath.Join(root, "legacy", "legacy.go"), `package legacy

func Old() string { return "old" }
`)
	writeE2EFile(t, filepath.Join(root, "unused", "dead.go"), `package unused

func NeverCalled() string { return "dead" }
`)
	for i := range 20 {
		writeE2EFile(t, filepath.Join(root, "fill", fmt.Sprintf("fill_%02d.go", i)),
			fmt.Sprintf("package fill\n\nfunc Filler%02d() int { return %d }\n", i, i))
	}
}

func TestIncrementalIndexingV2EndToEndEquivalenceLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the Incremental Indexing v2 E2E equivalence proof")
	}
	sqlRaw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlRaw.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	sqlDB := postgres.SQLDB{DB: sqlRaw}
	if err := postgres.ApplyBootstrap(ctx, sqlDB); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine: %v", err)
	}
	suffix := fmt.Sprintf("e2ev2-%d", time.Now().UnixNano())
	deltaScopeID := "scope:git:e2e-delta:" + suffix
	oracleScopeID := "scope:git:e2e-oracle:" + suffix
	deltaRepoID := "repo:e2e-delta:" + suffix
	oracleRepoID := "repo:e2e-oracle:" + suffix

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		for _, sid := range []string{deltaScopeID, oracleScopeID} {
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM code_root_verdicts WHERE scope_id = $1`, sid)
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM code_reachability_rows WHERE scope_id = $1`, sid)
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM code_reachability_repository_watermarks WHERE scope_id = $1`, sid)
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM shared_projection_intents WHERE scope_id = $1`, sid)
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM shared_projection_acceptance WHERE scope_id = $1`, sid)
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM eshu_search_documents WHERE scope_id = $1`, sid)
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, sid)
		}
		for _, rid := range []string{deltaRepoID, oracleRepoID} {
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM content_entities WHERE repo_id = $1`, rid)
			_, _ = sqlRaw.ExecContext(cleanCtx, `DELETE FROM content_files WHERE repo_id = $1`, rid)
		}
	})

	baseTmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	fsRoot := filepath.Join(baseTmp, "src")
	repoSrc := filepath.Join(fsRoot, "app")
	reposDir := filepath.Join(baseTmp, "repos")
	if err := os.MkdirAll(repoSrc, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	seedE2EGoRepo(t, repoSrc)

	ingStore := postgres.NewIngestionStore(sqlDB)
	factStore := postgres.NewFactStore(sqlDB)
	contentWriter := postgres.NewContentWriter(sqlDB)
	searchStore := postgres.NewEshuSearchDocumentStore(sqlDB)
	reachStore := reachabilitystore.NewCodeReachabilityStore(sqlDB)
	var deltaLoadOutcomes []string
	reachStore.DeltaLoadObserver = func(_ context.Context, outcome string) {
		deltaLoadOutcomes = append(deltaLoadOutcomes, outcome)
	}

	deltaGraph := newE2ECanonicalGraphState()
	oracleGraph := newE2ECanonicalGraphState()

	runStep := func(
		stepName string,
		scopeID, repoID string,
		graph *e2eCanonicalGraphState,
		cfg RepoSyncConfig,
		expectDelta bool,
		expectFastPath bool,
		ts time.Time,
	) (string, int, int, projector.DeltaUnionOutcome) {
		t.Helper()
		selector := NativeRepositorySelector{Config: cfg}
		selected, err := selector.SelectRepositories(ctx)
		if err != nil {
			t.Fatalf("%s SelectRepositories: %v", stepName, err)
		}
		if len(selected.Repositories) != 1 {
			t.Fatalf("%s selected = %d repos, want 1", stepName, len(selected.Repositories))
		}
		repo := selected.Repositories[0]
		if repo.Delta != expectDelta {
			t.Fatalf("%s selected.Delta = %v, want %v", stepName, repo.Delta, expectDelta)
		}
		snap, err := (NativeRepositorySnapshotter{Engine: engine}).SnapshotRepository(ctx, repo)
		if err != nil {
			t.Fatalf("%s SnapshotRepository: %v", stepName, err)
		}
		meta := testCollectorRepositoryMetadata(repo.RepoPath)
		meta.ID = repoID
		meta.Name = "app"
		sourceRunID := "run-" + stepName + "-" + suffix
		built := buildStreamingGeneration(repo.RepoPath, meta, sourceRunID, ts, snap, false, "")
		built.Scope.ScopeID = scopeID
		built.Generation.ScopeID = scopeID
		built.Generation.GenerationID = "gen-" + stepName + "-" + suffix
		built.Generation.Status = scope.GenerationStatusPending
		envelopes := drainFactChannel(built.Facts)
		for i := range envelopes {
			envelopes[i].ScopeID = scopeID
			envelopes[i].GenerationID = built.Generation.GenerationID
		}
		factCh := make(chan facts.Envelope, len(envelopes))
		for _, env := range envelopes {
			factCh <- env
		}
		close(factCh)
		if err := ingStore.CommitScopeGeneration(ctx, built.Scope, built.Generation, factCh); err != nil {
			t.Fatalf("%s CommitScopeGeneration: %v", stepName, err)
		}
		if repo.CommitFSManifest != nil {
			if err := repo.CommitFSManifest(); err != nil {
				t.Fatalf("%s CommitFSManifest: %v", stepName, err)
			}
		}

		// Read current scope active state to build ScopeGenerationWork cleanly.
		var activeGenID sql.NullString
		_ = sqlRaw.QueryRowContext(ctx, `SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`, scopeID).Scan(&activeGenID)
		workScope := built.Scope
		workScope.ActiveGenerationID = activeGenID.String
		workScope.PreviousGenerationExists = activeGenID.Valid && activeGenID.String != ""
		work := projector.ScopeGenerationWork{
			Scope:      workScope,
			Generation: built.Generation,
		}
		loaded, err := factStore.LoadProjectionFacts(ctx, work)
		if err != nil {
			t.Fatalf("%s LoadProjectionFacts: %v", stepName, err)
		}
		if expectFastPath && loaded.UnionOutcome != projector.DeltaUnionFastPath {
			t.Fatalf("%s UnionOutcome = %q, want %q", stepName, loaded.UnionOutcome, projector.DeltaUnionFastPath)
		}
		projGen, err := loaded.ProjectionGeneration(work.Generation)
		if err != nil {
			t.Fatalf("%s ProjectionGeneration: %v", stepName, err)
		}
		rt := projectorruntime.Runtime{
			CanonicalWriter: graph,
			ContentWriter:   contentWriter,
			IntentWriter:    e2eIntentRecorder{},
		}
		projCtx := loaded.WithProjectionContext(ctx)
		if _, err := rt.Project(projCtx, work.Scope, projGen, loaded.Facts); err != nil {
			t.Fatalf("%s Runtime.Project: %v", stepName, err)
		}
		// Activate generation cleanly (superseding previous active).
		if activeGenID.Valid && activeGenID.String != "" {
			if _, err := sqlRaw.ExecContext(ctx,
				`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`,
				activeGenID.String, ts); err != nil {
				t.Fatalf("%s supersede prior: %v", stepName, err)
			}
		}
		if _, err := sqlRaw.ExecContext(ctx,
			`UPDATE scope_generations SET status = 'active', activated_at = $2 WHERE generation_id = $1`,
			built.Generation.GenerationID, ts); err != nil {
			t.Fatalf("%s activate gen: %v", stepName, err)
		}
		if _, err := sqlRaw.ExecContext(ctx,
			`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
			scopeID, built.Generation.GenerationID); err != nil {
			t.Fatalf("%s set scope active: %v", stepName, err)
		}

		// Record shared_projection_acceptance and run code_call + inheritance materialization.
		if _, err := sqlRaw.ExecContext(ctx, `
INSERT INTO shared_projection_acceptance (
    scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at, generation_ingested_at
) VALUES ($1,$2,$3,$4,$5,$5,$5)
ON CONFLICT (scope_id, acceptance_unit_id, source_run_id) DO UPDATE SET
    generation_id = EXCLUDED.generation_id, updated_at = EXCLUDED.updated_at`,
			scopeID, repoID, sourceRunID, built.Generation.GenerationID, ts); err != nil {
			t.Fatalf("%s acceptance: %v", stepName, err)
		}
		intentWriter := e2eSharedIntentWriter{database: sqlDB, now: ts}
		callHandler := codecallmat.Handler{FactLoader: factStore, IntentWriter: intentWriter}
		if _, err := callHandler.Handle(ctx, reducercontract.Intent{
			IntentID:     "intent-call-" + stepName + "-" + suffix,
			ScopeID:      scopeID,
			GenerationID: built.Generation.GenerationID,
			Domain:       reducercontract.DomainCodeCallMaterialization,
			EnqueuedAt:   ts,
		}); err != nil {
			t.Fatalf("%s code_call_materialization: %v", stepName, err)
		}
		inhHandler := inheritance.MaterializationHandler{FactLoader: factStore, IntentWriter: intentWriter}
		if _, err := inhHandler.Handle(ctx, reducercontract.Intent{
			IntentID:     "intent-inh-" + stepName + "-" + suffix,
			ScopeID:      scopeID,
			GenerationID: built.Generation.GenerationID,
			Domain:       reducercontract.DomainInheritanceMaterialization,
			EnqueuedAt:   ts,
		}); err != nil {
			t.Fatalf("%s inheritance_materialization: %v", stepName, err)
		}
		for _, dom := range []string{"code_call_materialization", "inheritance_materialization"} {
			if _, err := sqlRaw.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, created_at, updated_at, visible_at
) VALUES ($1,$2,$3,'reducer',$4,'succeeded',1,$5,$5,$5)
ON CONFLICT (work_item_id) DO UPDATE SET status = 'succeeded'`,
				"work-"+dom+"-"+stepName+"-"+suffix, scopeID, built.Generation.GenerationID, dom, ts); err != nil {
				t.Fatalf("%s work item %s: %v", stepName, dom, err)
			}
		}

		// Run reachability projection runner on pending inputs.
		runner := &codeintel.CodeReachabilityProjectionRunner{
			InputLoader: reachStore,
			RowWriter:   reachStore,
			Config: codeintel.CodeReachabilityProjectionRunnerConfig{
				BatchLimit:       50,
				Concurrency:      2,
				DisableIdleProbe: true,
			},
		}
		if _, err := runner.ProcessOnce(ctx, ts); err != nil {
			t.Fatalf("%s reachability ProcessOnce: %v", stepName, err)
		}
		return built.Generation.GenerationID, snap.FileCount, len(loaded.Facts), loaded.UnionOutcome
	}

	fsCfg := RepoSyncConfig{
		SourceMode:     "filesystem",
		FilesystemRoot: fsRoot,
		ReposDir:       reposDir,
		GitAuthMethod:  "none",
	}
	baseTime := time.Now().UTC().Truncate(time.Second)

	// Step 0 (F): initial full baseline.
	_, fullParsed, fullLoaded, _ := runStep("full-base", deltaScopeID, deltaRepoID, deltaGraph, fsCfg, false, false, baseTime)
	if fullParsed < 20 {
		t.Fatalf("full-base parsed %d files, want >= 20", fullParsed)
	}

	// Step 1 (D1): add extra/extra.go, modify main.go, rename legacy/legacy.go -> legacy/renamed.go, move util.MoveMe down 20 lines.
	writeE2EFile(t, filepath.Join(repoSrc, "extra", "extra.go"), "package extra\n\nfunc Extra() string { return \"extra\" }\n")
	if err := os.Remove(filepath.Join(repoSrc, "legacy", "legacy.go")); err != nil {
		t.Fatalf("remove legacy.go: %v", err)
	}
	writeE2EFile(t, filepath.Join(repoSrc, "legacy", "renamed.go"), "package legacy\n\nfunc Renamed() string { return \"renamed\" }\n")
	writeE2EFile(t, filepath.Join(repoSrc, "util", "util.go"), "package util\n\nfunc Keep() string { return \"keep\" }\n"+strings.Repeat("\n", 20)+"func MoveMe() string { return \"moved\" }\n")
	writeE2EFile(t, filepath.Join(repoSrc, "main.go"), `package main

import (
	"net/http"

	"example.com/e2ev2/extra"
	"example.com/e2ev2/legacy"
	"example.com/e2ev2/util"
)

func ServeApp(w http.ResponseWriter, r *http.Request) {
	util.Keep()
	util.MoveMe()
	legacy.Renamed()
	extra.Extra()
}
`)
	d1GenID, d1Parsed, d1Loaded, d1Outcome := runStep("delta-d1", deltaScopeID, deltaRepoID, deltaGraph, fsCfg, true, true, baseTime.Add(10*time.Second))
	if d1Parsed != 4 {
		t.Fatalf("D1 parsed %d files, want 4 (main.go, util.go, renamed.go, extra.go)", d1Parsed)
	}
	if d1Loaded >= fullLoaded {
		t.Fatalf("D1 fast-path loaded %d facts, want strictly < full baseline %d", d1Loaded, fullLoaded)
	}

	// Step 2 (D2): delete extra/extra.go, update main.go, empty unused/dead.go to 0 functions.
	if err := os.Remove(filepath.Join(repoSrc, "extra", "extra.go")); err != nil {
		t.Fatalf("remove extra.go: %v", err)
	}
	writeE2EFile(t, filepath.Join(repoSrc, "main.go"), `package main

import (
	"net/http"

	"example.com/e2ev2/legacy"
	"example.com/e2ev2/util"
)

func ServeApp(w http.ResponseWriter, r *http.Request) {
	util.Keep()
	util.MoveMe()
	legacy.Renamed()
}
`)
	writeE2EFile(t, filepath.Join(repoSrc, "unused", "dead.go"), "package unused\n")
	d2GenID, d2Parsed, d2Loaded, d2Outcome := runStep("delta-d2", deltaScopeID, deltaRepoID, deltaGraph, fsCfg, true, true, baseTime.Add(20*time.Second))
	if d2Parsed != 2 {
		t.Fatalf("D2 parsed %d files, want 2 (main.go, dead.go)", d2Parsed)
	}
	if d2Loaded >= fullLoaded {
		t.Fatalf("D2 fast-path loaded %d facts, want strictly < full baseline %d", d2Loaded, fullLoaded)
	}

	// Oracle full reindex of the EXACT final directory state on a separate scope/repo.
	oracleReposDir := filepath.Join(baseTmp, "oracle-repos")
	oracleCfg := RepoSyncConfig{
		SourceMode:     "filesystem",
		FilesystemRoot: fsRoot,
		ReposDir:       oracleReposDir,
		ForceReindex:   true,
		GitAuthMethod:  "none",
	}
	oracleGenID, _, _, _ := runStep("oracle-full", oracleScopeID, oracleRepoID, oracleGraph, oracleCfg, false, false, baseTime.Add(30*time.Second))

	// 1. Canonical graph truth parity: files, entities (including 0-entity dead.go), imports.
	if !reflect.DeepEqual(deltaGraph.files, oracleGraph.files) {
		t.Fatalf("canonical files mismatch:\ndelta = %v\noracle = %v", deltaGraph.files, oracleGraph.files)
	}
	if !reflect.DeepEqual(deltaGraph.entities, oracleGraph.entities) {
		t.Fatalf("canonical entities mismatch:\ndelta = %v\noracle = %v", deltaGraph.entities, oracleGraph.entities)
	}
	if !reflect.DeepEqual(deltaGraph.imports, oracleGraph.imports) {
		t.Fatalf("canonical imports mismatch:\ndelta = %v\noracle = %v", deltaGraph.imports, oracleGraph.imports)
	}

	// 2. Content store & search document parity.
	readContentFiles := func(repoID string) map[string]string {
		rows, err := sqlRaw.QueryContext(ctx, `SELECT relative_path, content_hash FROM content_files WHERE repo_id = $1`, repoID)
		if err != nil {
			t.Fatalf("query content_files: %v", err)
		}
		defer func() { _ = rows.Close() }()
		out := map[string]string{}
		for rows.Next() {
			var p, h string
			if err := rows.Scan(&p, &h); err != nil {
				t.Fatalf("scan content_files: %v", err)
			}
			out[p] = h
		}
		return out
	}
	readContentEntities := func(repoID string) map[string][]string {
		rows, err := sqlRaw.QueryContext(ctx, `SELECT relative_path, entity_type || ':' || entity_name || ':' || start_line::text FROM content_entities WHERE repo_id = $1`, repoID)
		if err != nil {
			t.Fatalf("query content_entities: %v", err)
		}
		defer func() { _ = rows.Close() }()
		out := map[string][]string{}
		for rows.Next() {
			var p, sig string
			if err := rows.Scan(&p, &sig); err != nil {
				t.Fatalf("scan content_entities: %v", err)
			}
			out[p] = append(out[p], sig)
		}
		for p := range out {
			sort.Strings(out[p])
		}
		return out
	}
	if got, want := readContentFiles(deltaRepoID), readContentFiles(oracleRepoID); !reflect.DeepEqual(got, want) {
		t.Fatalf("content_files mismatch:\ndelta = %v\noracle = %v", got, want)
	}
	deltaCE := readContentEntities(deltaRepoID)
	oracleCE := readContentEntities(oracleRepoID)
	if !reflect.DeepEqual(deltaCE, oracleCE) {
		t.Fatalf("content_entities mismatch:\ndelta = %v\noracle = %v", deltaCE, oracleCE)
	}
	if len(deltaCE["unused/dead.go"]) != 0 {
		t.Fatalf("expected unused/dead.go to have 0 content_entities after PurgeEntities, got %v", deltaCE["unused/dead.go"])
	}
	deltaDocs, err := searchStore.ListActiveDocuments(ctx, postgres.EshuSearchDocumentFilter{ScopeID: deltaScopeID})
	if err != nil {
		t.Fatalf("ListActiveDocuments(delta): %v", err)
	}
	oracleDocs, err := searchStore.ListActiveDocuments(ctx, postgres.EshuSearchDocumentFilter{ScopeID: oracleScopeID})
	if err != nil {
		t.Fatalf("ListActiveDocuments(oracle): %v", err)
	}
	docPaths := func(docs []postgres.EshuSearchDocumentRow) []string {
		out := make([]string, 0, len(docs))
		for _, d := range docs {
			out = append(out, d.Document.Path)
		}
		sort.Strings(out)
		return out
	}
	if got, want := docPaths(deltaDocs), docPaths(oracleDocs); !reflect.DeepEqual(got, want) {
		t.Fatalf("search documents mismatch:\ndelta = %v\noracle = %v", got, want)
	}

	// 3. Dead-code reachability watermarks (both D1 and D2 stamped -> zero no_snapshot_yet!) and reachable symbols parity.
	for _, genID := range []string{d1GenID, d2GenID} {
		var truncated bool
		var epoch int
		if err := sqlRaw.QueryRowContext(ctx, `
SELECT truncated, verdict_schema_epoch
FROM code_reachability_repository_watermarks
WHERE scope_id = $1 AND generation_id = $2 AND repository_id = $3`,
			deltaScopeID, genID, deltaRepoID).Scan(&truncated, &epoch); err != nil {
			t.Fatalf("missing reachability watermark for delta generation %s: %v", genID, err)
		}
		if truncated || epoch != reachabilitystore.CodeReachabilityVerdictSchemaEpoch {
			t.Fatalf("delta watermark %s = (truncated=%v, epoch=%d), want (false, %d)",
				genID, truncated, epoch, reachabilitystore.CodeReachabilityVerdictSchemaEpoch)
		}
	}
	readReachableNames := func(scopeID, genID, repoID string) []string {
		rows, err := sqlRaw.QueryContext(ctx, `
SELECT DISTINCT ce.relative_path || ':' || ce.entity_name
FROM code_reachability_rows r
JOIN content_entities ce ON ce.entity_id = r.entity_id AND ce.repo_id = r.repository_id
WHERE r.scope_id = $1 AND r.generation_id = $2 AND r.repository_id = $3
ORDER BY 1`, scopeID, genID, repoID)
		if err != nil {
			t.Fatalf("query reachability rows: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatalf("scan reachability row: %v", err)
			}
			out = append(out, name)
		}
		return out
	}
	deltaReach := readReachableNames(deltaScopeID, d2GenID, deltaRepoID)
	oracleReach := readReachableNames(oracleScopeID, oracleGenID, oracleRepoID)
	if !reflect.DeepEqual(deltaReach, oracleReach) {
		t.Fatalf("reachability parity mismatch:\ndelta  = %v\noracle = %v", deltaReach, oracleReach)
	}
	if !slices.Contains(deltaReach, "util/util.go:MoveMe") || !slices.Contains(deltaReach, "legacy/renamed.go:Renamed") {
		t.Fatalf("expected moved & renamed callees reachable, got %v", deltaReach)
	}
	if len(deltaLoadOutcomes) < 2 {
		t.Fatalf("expected >= 2 delta reachability load observer events, got %v", deltaLoadOutcomes)
	}
	t.Logf("E2E parity proven: full(parsed=%d,loaded=%d) D1(parsed=%d,loaded=%d,outcome=%s) D2(parsed=%d,loaded=%d,outcome=%s) reachable=%v",
		fullParsed, fullLoaded, d1Parsed, d1Loaded, d1Outcome, d2Parsed, d2Loaded, d2Outcome, deltaReach)
}
