// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8779 disposable PostgreSQL proof that a git delta generation projects over its #7797 union base through the production projector service (projectorqueue.ProjectorQueue claim, union FactStore load, runtime Project, content writer, reducer queue, Ack activation) without base facts tripping the fact boundary check or re-firing base-only reducer follow-ups under either generation; isolated bootstrapped schema per test; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

// Live proof for #8779 (ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN, a disposable
// database). A full generation A is committed through the production
// IngestionStore with the git collector's own envelope builders and projected
// through the production projector Service; a delta B diffed from A is then
// committed and projected the same way. The union FactStore loads B overlaid
// on A, so the projection input carries base rows that keep A's generation id.
// The delta must project and activate, the content store and the canonical
// materialization must hold the union tree, and the reducer intents must
// match what B's own facts derive: base-only follow-ups (the shared_followup
// rows and the dataflow-scanned marker a delta never emits, see
// internal/collector/repo/git/fact_builder.go) must not re-fire.

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	// Register the relationship evidence discoverer that IngestionStore.CommitScopeGeneration
	// invokes when committing repository facts in live projection proofs.
	_ "github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	contentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/content"
)

const (
	deltaProjCommitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa8779"
	deltaProjCommitB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb8779"
	deltaProjGenA    = "gen-8779-full-a"
	deltaProjGenB    = "gen-8779-delta-b"
	deltaProjCommitC = "cccccccccccccccccccccccccccccccccccc8779"
	deltaProjGenC    = "gen-8779-delta-c"
)

// deltaProjFile is one file a proof generation carries.
type deltaProjFile struct {
	rel, body, entity string
}

// deltaProjGen is one proof generation: its files, and for a delta the
// changed and deleted paths relative to its baseline.
type deltaProjGen struct {
	id, commit, baseline string
	// unionBase is the #8780 union-base commit; empty for the legacy shape.
	unionBase        string
	delta            bool
	files            []deltaProjFile
	changed, deleted []string
}

var (
	// deltaProjFullA is the base tree {keep.go, w.go, other.go}.
	deltaProjFullA = deltaProjGen{
		id: deltaProjGenA, commit: deltaProjCommitA,
		files: []deltaProjFile{
			{"keep.go", "package p\nfunc keep() {}\n", "keep"},
			{"w.go", "package p\nfunc w() {}\n", "w"},
			{"other.go", "package p\nfunc other() {}\n", "other"},
		},
	}
	// deltaProjDeltaB modifies keep.go, adds x.go, deletes w.go, and leaves
	// other.go untouched, so the union tree is {keep.go, other.go, x.go}.
	deltaProjDeltaB = deltaProjGen{
		id: deltaProjGenB, commit: deltaProjCommitB, baseline: deltaProjCommitA, delta: true,
		files: []deltaProjFile{
			{"keep.go", "package p\nfunc keepNew() {}\n", "keepNew"},
			{"x.go", "package p\nfunc x() {}\n", "x"},
		},
		changed: []string{"keep.go", "x.go"},
		deleted: []string{"w.go"},
	}
)

// deltaProjDeltaC is a chained delta diffed from the active delta B's commit.
// No full generation exists at that commit, so its union has no base.
var deltaProjDeltaC = deltaProjGen{
	id: deltaProjGenC, commit: deltaProjCommitC, baseline: deltaProjCommitB, delta: true,
	files:   []deltaProjFile{{"x.go", "package p\nfunc x2() {}\n", "x2"}},
	changed: []string{"x.go"},
}

// deltaProjHarness drives the production projector service over one
// bootstrapped proof schema.
type deltaProjHarness struct {
	t         *testing.T
	proof     *reprojectProof
	repo      repositoryidentity.Metadata
	canonical *recordingCanonicalWriter
	observed  time.Time
	// factLog, when set, receives the union FactStore's decision log.
	factLog *slog.Logger
}

func newDeltaProjHarness(t *testing.T) *deltaProjHarness {
	t.Helper()
	proof := openReprojectProof(t)
	repo, err := repositoryidentity.MetadataFor("proof-8779", "/repos/proof-8779",
		"https://github.com/eshu-proof/proof-8779.git")
	if err != nil {
		t.Fatalf("repository identity: %v", err)
	}
	// Mirrors the git collector's buildScope for a default-branch repository,
	// as the cmd/projector overlay harness does.
	proof.scope = scope.IngestionScope{
		ScopeID: "git-repository-scope:" + repo.ID, SourceSystem: "git", ScopeKind: scope.KindRepository,
		CollectorKind: scope.CollectorGit, PartitionKey: repo.ID,
		Metadata: map[string]string{
			"repo_id": repo.ID, "repo_name": repo.Name, "source_key": repo.ID,
			"remote_url": repo.RemoteURL, "local_path": repo.LocalPath,
		},
	}
	return &deltaProjHarness{
		t: t, proof: proof, repo: repo, canonical: &recordingCanonicalWriter{},
		observed: time.Now().UTC().Add(-time.Hour).Truncate(time.Second),
	}
}

// commit stores gen through the production IngestionStore. Each generation is
// observed one minute after the previous one, so base rows sort before delta
// rows in the union's (observed_at, fact_id) order.
func (h *deltaProjHarness) commit(gen deltaProjGen) {
	h.t.Helper()
	h.observed = h.observed.Add(time.Minute)
	observed := h.observed
	scopeID := h.proof.scope.ScopeID
	generation := scope.ScopeGeneration{
		GenerationID: gen.id, ScopeID: scopeID, ObservedAt: observed, IngestedAt: observed,
		Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
		FreshnessHint: "hint-" + gen.id, SourceCommitSHA: gen.commit, IsDelta: gen.delta,
		DeltaBaselineCommitSHA: gen.baseline, DeltaUnionBaseCommitSHA: gen.unionBase,
	}
	repoPath := h.repo.LocalPath
	envelopes := []facts.Envelope{pgTestRepositoryFactEnvelope(
		repoPath, h.repo, "run-"+gen.id, scopeID, gen.id, observed, len(gen.files),
		"main", gen.delta, gen.changed, gen.deleted,
	)}
	for _, file := range gen.files {
		envelopes = append(envelopes,
			pgTestFileFactEnvelope(repoPath, h.repo.ID, scopeID, gen.id, observed, map[string]any{
				"path": repoPath + "/" + file.rel, "language": "go",
			}),
			pgTestContentFactEnvelope(repoPath, h.repo.ID, scopeID, gen.id, observed, pgTestContentFile{
				relativePath: file.rel, body: file.body, digest: fmt.Sprintf("digest-%s-%s", gen.id, file.rel),
				language: "go", commitSHA: gen.commit,
			}),
			pgTestContentEntityFactEnvelope(repoPath, h.repo.ID, scopeID, gen.id, observed, pgTestContentEntity{
				entityID: "fn-8779-" + gen.id + "-" + file.entity, relativePath: file.rel, entityType: "Function",
				entityName: file.entity, startLine: 2, endLine: 2, language: "go", indexedAt: observed,
			}),
		)
	}
	for _, rel := range gen.deleted {
		// The delta collector's tombstones for a deleted path, as the
		// cmd/projector union harness builds them.
		fileTombstone := pgTestFactEnvelope("file", scopeID, gen.id, observed, "file:"+h.repo.ID+":"+rel,
			map[string]any{
				"graph_id": h.repo.ID + ":" + rel, "graph_kind": "file", "repo_id": h.repo.ID,
				"relative_path": rel, "is_dependency": false,
			}, repoPath+"/"+rel)
		fileTombstone.IsTombstone = true
		contentTombstone := pgTestFactEnvelope("content", scopeID, gen.id, observed, "content:"+h.repo.ID+":"+rel,
			map[string]any{"content_path": rel, "content_digest": "", "repo_id": h.repo.ID}, repoPath+"/"+rel)
		contentTombstone.IsTombstone = true
		envelopes = append(envelopes, fileTombstone, contentTombstone)
	}
	if !gen.delta {
		envelopes = append(envelopes, deltaProjFullOnlyFollowups(repoPath, h.repo.ID, scopeID, gen.id, observed)...)
	}
	stream := make(chan facts.Envelope, len(envelopes))
	for _, envelope := range envelopes {
		stream <- envelope
	}
	close(stream)
	if err := h.proof.store.CommitScopeGeneration(context.Background(), h.proof.scope, generation, stream); err != nil {
		h.t.Fatalf("commit %s: %v", gen.id, err)
	}
}

// deltaProjFullOnlyFollowups builds two facts the git collector emits on a
// full generation only (fact_builder.go returns before them on a delta): the
// workload_identity shared_followup and the value-flow dataflow-scanned
// marker. Field names and stable keys copy workloadIdentityFactEnvelope and
// dataflowScannedFactEnvelope in internal/collector/repo/git/followup_facts.go.
// Their stable keys never appear in a delta, so the union keeps both base rows.
func deltaProjFullOnlyFollowups(repoPath, repoID, scopeID, generationID string, observed time.Time) []facts.Envelope {
	return []facts.Envelope{
		pgTestFactEnvelope("shared_followup", scopeID, generationID, observed,
			"shared_followup:"+repoID+":workload_identity", map[string]any{
				"reducer_domain": "workload_identity",
				"entity_key":     "workload:" + repoID,
				"reason":         "repository snapshot emitted shared workload identity follow-up",
				"repo_id":        repoID,
			}, repoPath),
		pgTestFactEnvelope(code.DataflowScannedFactKind, scopeID, generationID, observed,
			code.DataflowScannedFactKind+":"+repoID, map[string]any{
				"reason":  "value-flow gate scanned the repository snapshot",
				"repo_id": repoID,
			}, repoPath),
	}
}

// project drains the projector queue through the production Service: the
// projectorqueue.ProjectorQueue claims, fences, marks, and acks; the union FactStore loads;
// the runtime projects onto the recording canonical writer, the production
// content writer, and the production reducer queue.
func (h *deltaProjHarness) project() {
	h.t.Helper()
	database := postgres.SQLDB{DB: h.proof.db}
	queue := projectorqueue.NewProjectorQueue(database, "proof-8779-projector", time.Minute)
	service := projector.Service{
		PollInterval: time.Millisecond,
		WorkSource:   queue,
		FactStore:    factstore.NewFactStore(database).WithLogger(h.factLog),
		Runner: runtime.Runtime{
			CanonicalWriter: h.canonical,
			ContentWriter:   contentstore.NewContentWriter(database),
			IntentWriter:    reducerqueue.NewReducerQueue(database, "proof-8779-reducer", time.Minute),
		},
		WorkSink:           queue,
		Heartbeater:        queue,
		DeltaBaselineFence: queue,
		WriteMarker:        queue,
		Wait:               func(context.Context, time.Duration) error { return context.Canceled },
	}
	start := time.Now()
	err := service.Run(context.Background())
	h.t.Logf("projector service drained in %s (run error: %v)", time.Since(start), err)
}

// projectorRow is one generation's projector work row and generation status.
type projectorRow struct {
	workStatus, failureClass, failureMessage, generationStatus string
}

func (h *deltaProjHarness) projectorRow(generationID string) projectorRow {
	h.t.Helper()
	var row projectorRow
	if err := h.proof.db.QueryRowContext(context.Background(), `
SELECT w.status, COALESCE(w.failure_class, ''), COALESCE(w.failure_message, ''), g.status
FROM fact_work_items w
JOIN scope_generations g ON g.generation_id = w.generation_id
WHERE w.stage = 'projector' AND w.generation_id = $1`, generationID).Scan(
		&row.workStatus, &row.failureClass, &row.failureMessage, &row.generationStatus); err != nil {
		h.t.Fatalf("read projector row %s: %v", generationID, err)
	}
	return row
}

// reducerRows returns "<generation_id> <domain>" for every reducer work row.
func (h *deltaProjHarness) reducerRows() []string {
	h.t.Helper()
	rows, err := h.proof.db.QueryContext(context.Background(), `
SELECT generation_id, domain FROM fact_work_items
WHERE stage = 'reducer' AND scope_id = $1 ORDER BY generation_id, domain, work_item_id`, h.proof.scope.ScopeID)
	if err != nil {
		h.t.Fatalf("read reducer rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var generationID, domain string
		if err := rows.Scan(&generationID, &domain); err != nil {
			h.t.Fatalf("scan reducer row: %v", err)
		}
		out = append(out, generationID+" "+domain)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatalf("read reducer rows: %v", err)
	}
	return out
}

// contentFiles returns the content store's file set for the proof repository.
func (h *deltaProjHarness) contentFiles() []string {
	h.t.Helper()
	return h.queryStrings(`SELECT relative_path FROM content_files WHERE repo_id = $1 ORDER BY relative_path`, h.repo.ID)
}

func (h *deltaProjHarness) queryStrings(query string, args ...any) []string {
	h.t.Helper()
	rows, err := h.proof.db.QueryContext(context.Background(), query, args...)
	if err != nil {
		h.t.Fatalf("query %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var value sql.NullString
		if err := rows.Scan(&value); err != nil {
			h.t.Fatalf("scan %q: %v", query, err)
		}
		out = append(out, value.String)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatalf("query %q: %v", query, err)
	}
	return out
}

// TestDeltaGenerationProjectsOverUnionBaseLive is the #8779 acceptance proof.
// On main the first base fact in the union fails validateFactBoundary and the
// delta dead-letters as projection_bug, exactly as production reported.
func TestDeltaGenerationProjectsOverUnionBaseLive(t *testing.T) {
	h := newDeltaProjHarness(t)

	h.commit(deltaProjFullA)
	h.project()
	if row := h.projectorRow(deltaProjGenA); row.generationStatus != "active" {
		t.Fatalf("base full A = %+v, want an active generation before the delta", row)
	}
	reducerBefore := h.reducerRows()
	canonicalBefore := len(h.canonical.calls)

	h.commit(deltaProjDeltaB)
	h.project()

	row := h.projectorRow(deltaProjGenB)
	if row.workStatus != "succeeded" || row.generationStatus != "active" {
		t.Fatalf("delta B work status = %q, generation status = %q, failure_class = %q, failure_message = %q; "+
			"want the delta projected over its union base and activated",
			row.workStatus, row.generationStatus, row.failureClass, row.failureMessage)
	}
	if base := h.projectorRow(deltaProjGenA); base.generationStatus != "superseded" {
		t.Fatalf("base full A generation status = %q after the delta activated, want superseded", base.generationStatus)
	}

	// Canonical: under Incremental Indexing v2 (#13395), a live pending delta
	// over an active predecessor without cross-file Helm/Flux files takes the
	// O(changed) fast path, emitting only its own changed files and entities
	// alongside delta_relative_paths / delta_deleted_relative_paths while
	// leaving untouched base files intact in the graph and content store.
	if len(h.canonical.calls) <= canonicalBefore {
		t.Fatal("delta B wrote no canonical materialization")
	}
	mat := h.canonical.calls[len(h.canonical.calls)-1]
	if mat.GenerationID != deltaProjGenB || !mat.DeltaProjection {
		t.Fatalf("canonical generation = %q, delta projection = %v; want %q and true",
			mat.GenerationID, mat.DeltaProjection, deltaProjGenB)
	}
	files := make([]string, 0, len(mat.Files))
	for _, file := range mat.Files {
		files = append(files, file.RelativePath)
	}
	sort.Strings(files)
	if got, want := strings.Join(files, ","), "keep.go,x.go"; got != want {
		t.Fatalf("fast-path canonical files = %s, want %s (changed files only)", got, want)
	}
	if got, want := strings.Join(mat.DeltaDeletedFilePaths, ","), h.repo.LocalPath+"/w.go"; got != want {
		t.Fatalf("canonical deleted paths = %s, want %s", got, want)
	}

	entitiesByFile := make(map[string][]string)
	for _, entity := range mat.Entities {
		entitiesByFile[entity.RelativePath] = append(entitiesByFile[entity.RelativePath], entity.EntityName)
	}
	for file, want := range map[string]string{"keep.go": "keepNew", "x.go": "x"} {
		got := entitiesByFile[file]
		if len(got) != 1 || got[0] != want {
			t.Fatalf("fast-path canonical entities under %s = %v, want exactly [%s]", file, got, want)
		}
	}
	if len(entitiesByFile) != 2 {
		t.Fatalf("fast-path canonical entities by file = %v, want only keep.go and x.go (nothing under deleted w.go)",
			entitiesByFile)
	}

	// Full-union reader (ListFacts) still overlays delta B on full A so rebuild
	// and replay callers observe the complete union tree {keep.go, other.go, x.go}.
	unionFacts, err := factstore.NewFactStore(postgres.SQLDB{DB: h.proof.db}).ListFacts(context.Background(), h.proof.scope.ScopeID, deltaProjGenB)
	if err != nil {
		t.Fatalf("ListFacts(delta B union): %v", err)
	}
	var unionFiles []string
	unionEntities := make(map[string][]string)
	for _, env := range unionFacts {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case "file":
			if rel, _ := env.Payload["relative_path"].(string); rel != "" {
				unionFiles = append(unionFiles, rel)
			}
		case "content_entity":
			rel, _ := env.Payload["relative_path"].(string)
			name, _ := env.Payload["entity_name"].(string)
			if rel != "" && name != "" {
				unionEntities[rel] = append(unionEntities[rel], name)
			}
		}
	}
	sort.Strings(unionFiles)
	if got, want := strings.Join(unionFiles, ","), "keep.go,other.go,x.go"; got != want {
		t.Fatalf("union ListFacts files = %s, want %s (the base's untouched other.go must survive)", got, want)
	}
	for file, want := range map[string]string{"keep.go": "keepNew", "other.go": "other", "x.go": "x"} {
		if got := unionEntities[file]; len(got) != 1 || got[0] != want {
			t.Fatalf("union ListFacts entities under %s = %v, want exactly [%s]", file, got, want)
		}
	}
	if len(unionEntities) != 3 {
		t.Fatalf("union ListFacts entities by file = %v, want only keep.go, other.go, and x.go", unionEntities)
	}

	// Content: the store holds the union tree; w.go's tombstone removed it.
	if got, want := strings.Join(h.contentFiles(), ","), "keep.go,other.go,x.go"; got != want {
		t.Fatalf("content_files = %s, want %s", got, want)
	}

	// Reducer intents: a delta projection derives the intents its own facts
	// derive. No new row may name the base generation, and base-only
	// follow-ups must not re-fire under the delta.
	var added []string
	beforeSet := make(map[string]int, len(reducerBefore))
	for _, entry := range reducerBefore {
		beforeSet[entry]++
	}
	for _, entry := range h.reducerRows() {
		if beforeSet[entry] > 0 {
			beforeSet[entry]--
			continue
		}
		added = append(added, entry)
	}
	t.Logf("reducer rows added by delta B: %v", added)
	for _, entry := range added {
		generationID, domain, _ := strings.Cut(entry, " ")
		if generationID != deltaProjGenB {
			t.Fatalf("delta projection enqueued reducer row %q for generation %q, want only %q", domain, generationID, deltaProjGenB)
		}
		if domain == "workload_identity" || domain == "code_taint_evidence" {
			t.Fatalf("delta projection re-fired base-only follow-up %q under the delta generation", domain)
		}
	}

	// Legacy chained shape (#8780): C records B's commit as its baseline and
	// no union base, so the base resolves at COALESCE(union base, baseline) =
	// B's commit, where no full generation exists. C refuses base-missing
	// before any write and the active delta B stays active. A cumulative
	// delta that records its union base is TestChainedDeltaProjectsOverNewestFullLive.
	canonicalBeforeC := len(h.canonical.calls)
	h.commit(deltaProjDeltaC)
	h.project()
	refused := h.projectorRow(deltaProjGenC)
	if refused.failureClass != projector.DeltaBaselineBaseMissingClass || refused.generationStatus != "superseded" {
		t.Fatalf("chained delta C = %+v, want superseded with failure class %q", refused, projector.DeltaBaselineBaseMissingClass)
	}
	if len(h.canonical.calls) != canonicalBeforeC {
		t.Fatal("refused chained delta C wrote a canonical materialization")
	}
	if active := h.projectorRow(deltaProjGenB); active.generationStatus != "active" {
		t.Fatalf("delta B generation status = %q after C refused, want active", active.generationStatus)
	}
}
