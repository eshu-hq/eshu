// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package rulepack_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

func liveCodeMetadataCleanup(t *testing.T, exec *liveRulePackBoltExecutor, repos, teams []string) {
	t.Helper()
	cleanup := func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		if len(repos) > 0 {
			_ = exec.Execute(cleanCtx, sourcecypher.Statement{
				Operation:  sourcecypher.OperationCanonicalRetract,
				Cypher:     `MATCH (n:RuntimeDeclaration) WHERE n.repo_id IN $repos DETACH DELETE n`,
				Parameters: map[string]any{"repos": repos},
			})
		}
		if len(teams) > 0 {
			_ = exec.Execute(cleanCtx, sourcecypher.Statement{
				Operation:  sourcecypher.OperationCanonicalRetract,
				Cypher:     `MATCH (t:CodeownerTeam) WHERE t.ref IN $refs DETACH DELETE t`,
				Parameters: map[string]any{"refs": teams},
			})
		}
		if len(repos) > 0 {
			_ = exec.Execute(cleanCtx, sourcecypher.Statement{
				Operation:  sourcecypher.OperationCanonicalRetract,
				Cypher:     `MATCH (r:Repository) WHERE r.id IN $repos DETACH DELETE r`,
				Parameters: map[string]any{"repos": repos},
			})
		}
	}
	cleanup()
	t.Cleanup(cleanup)
}

func liveRuntimeCounts(t *testing.T, ctx context.Context, exec *liveRulePackBoltExecutor, repoID string) (int64, int64, []string) {
	t.Helper()
	nRows, err := exec.Query(ctx, `MATCH (d:RuntimeDeclaration {repo_id: $repo_id}) RETURN count(d) AS c`, map[string]any{"repo_id": repoID})
	if err != nil || len(nRows) != 1 {
		t.Fatalf("count RuntimeDeclaration(%s): rows=%v err=%v", repoID, nRows, err)
	}
	eRows, err := exec.Query(ctx, `MATCH (:Repository {id: $repo_id})-[r:DECLARES_RUNTIME]->(:RuntimeDeclaration) RETURN count(r) AS c`, map[string]any{"repo_id": repoID})
	if err != nil || len(eRows) != 1 {
		t.Fatalf("count DECLARES_RUNTIME(%s): rows=%v err=%v", repoID, eRows, err)
	}
	pRows, err := exec.Query(ctx, `MATCH (d:RuntimeDeclaration {repo_id: $repo_id}) RETURN DISTINCT d.relative_path AS path ORDER BY path`, map[string]any{"repo_id": repoID})
	if err != nil {
		t.Fatalf("list paths(%s): %v", repoID, err)
	}
	paths := make([]string, 0, len(pRows))
	for _, r := range pRows {
		if p, ok := r["path"].(string); ok {
			paths = append(paths, p)
		}
	}
	return nRows[0]["c"].(int64), eRows[0]["c"].(int64), paths
}

func TestBundledCodeMetadataPacksLiveNeo4jUpgradeAndRetraction(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	runID := fmt.Sprintf("rp-code-live-%d", time.Now().UnixNano())
	repoA := "repository:" + runID + "-a"
	repoB := "repository:" + runID + "-b"
	scopeA := "scope:" + runID + "-a"
	scopeB := "scope:" + runID + "-b"
	teamShared := "@org/" + runID + "-shared"
	teamOnlyA := "@org/" + runID + "-only-a"
	teamForeign := "@org/" + runID + "-foreign"

	liveCodeMetadataCleanup(t, exec, []string{repoA, repoB}, []string{teamShared, teamOnlyA, teamForeign})

	// Seed canonical Repositories plus:
	// 1. Legacy Tier-1 RuntimeDeclaration lacking scope_id and rule_pack (same evidence_source)
	// 2. Foreign-owned RuntimeDeclaration (evidence_source = 'some/other-writer') at colliding key AND separate path
	// 3. Bare-NULL unowned RuntimeDeclaration (evidence_source IS NULL, rule_pack IS NULL) — must NOT be adopted
	// 4. Legacy CodeownerTeam bare MERGE lacking evidence_source and rule_pack — MUST be adopted
	// 5. Foreign-owned CodeownerTeam (evidence_source = 'some/other-writer') — MUST survive write + retract untouched
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher: `MERGE (ra:Repository {id: $repoA}) SET ra.evidence_source = 'projector/git'
MERGE (rb:Repository {id: $repoB}) SET rb.evidence_source = 'projector/git'
MERGE (legacyRD:RuntimeDeclaration {repo_id: $repoA, relative_path: '.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
SET legacyRD.scope_dir = '.', legacyRD.source_kind = 'nvmrc', legacyRD.raw_spec = '18', legacyRD.spec_kind = 'exact',
    legacyRD.version_major = 18, legacyRD.generation_id = 'gen-legacy', legacyRD.evidence_source = 'reducer/runtime_declaration'
MERGE (ra)-[r1:DECLARES_RUNTIME]->(legacyRD)
SET r1.generation_id = 'gen-legacy', r1.evidence_source = 'reducer/runtime_declaration', r1.raw_spec = '18', r1.spec_kind = 'exact'
MERGE (foreignRDCollide:RuntimeDeclaration {repo_id: $repoA, relative_path: 'foreign-collide/.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
SET foreignRDCollide.raw_spec = '16-foreign', foreignRDCollide.spec_kind = 'exact', foreignRDCollide.version_major = 16,
    foreignRDCollide.evidence_source = 'some/other-writer', foreignRDCollide.rule_pack = 'other_pack'
MERGE (ra)-[rf1:DECLARES_RUNTIME]->(foreignRDCollide)
SET rf1.evidence_source = 'some/other-writer', rf1.raw_spec = '16-foreign', rf1.spec_kind = 'exact'
MERGE (bareNullRD:RuntimeDeclaration {repo_id: $repoA, relative_path: 'bare-null/.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
SET bareNullRD.raw_spec = '14-unowned', bareNullRD.spec_kind = 'exact', bareNullRD.version_major = 14
MERGE (legacyTeam:CodeownerTeam {ref: $teamShared})
MERGE (ra)-[r2:DECLARES_CODEOWNER {pattern: '*.go', source_path: 'CODEOWNERS'}]->(legacyTeam)
SET r2.order_index = 0, r2.generation_id = 'gen-legacy', r2.evidence_source = 'reducer/codeowners'
MERGE (foreignTeam:CodeownerTeam {ref: $teamForeign})
SET foreignTeam.evidence_source = 'some/other-writer', foreignTeam.rule_pack = 'other_pack', foreignTeam.custom_keep = 'keep-me'
MERGE (ra)-[rf2:DECLARES_CODEOWNER {pattern: '*.sql', source_path: 'CODEOWNERS'}]->(foreignTeam)
SET rf2.order_index = 9, rf2.evidence_source = 'some/other-writer'`,
		Parameters: map[string]any{"repoA": repoA, "repoB": repoB, "teamShared": teamShared, "teamForeign": teamForeign},
	}); err != nil {
		t.Fatalf("seed legacy and foreign graph: %v", err)
	}

	nodes := generic.NewGenericNodeWriterWithDialect(exec, 500, search.Off)
	edges := generic.NewGenericEdgeWriter(exec, 500)
	adm := &recordingGraphWriters{}

	rdPack := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	coPack := loadBundledPack(t, reducercontract.DomainCodeownersOwnership)

	// 1. Upgrade + full projection for repoA and repoB (both have .nvmrc).
	// Also emit facts targeting the colliding foreign-owned and bare-NULL RuntimeDeclaration keys
	// so PreserveForeignOwner and non-bare-NULL adoption are proven non-vacuously on write + retract.
	rdHandlerA := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeA, "gen-2", "r-a", repoA, false, nil, nil),
			runtimeDeclFact(scopeA, "gen-2", "rd-a1", repoA, ".nvmrc", 1, 0, "node", "20", "exact", map[string]any{"version_major": 20}),
			runtimeDeclFact(scopeA, "gen-2", "rd-a2", repoA, "go.mod", 3, 0, "go", "1.26", "exact", map[string]any{"version_major": 1, "version_minor": 26}),
			runtimeDeclFact(scopeA, "gen-2", "rd-a-collide", repoA, "foreign-collide/.nvmrc", 1, 0, "node", "99", "exact", map[string]any{"version_major": 99}),
			runtimeDeclFact(scopeA, "gen-2", "rd-a-bare", repoA, "bare-null/.nvmrc", 1, 0, "node", "88", "exact", map[string]any{"version_major": 88}),
		}},
	}
	if _, err := rdHandlerA.Handle(ctx, reducercontract.Intent{
		IntentID: "live-rd-a1", ScopeID: scopeA, GenerationID: "gen-2", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("rdHandlerA full: %v", err)
	}

	// Read back upgraded .nvmrc RuntimeDeclaration and DECLARES_RUNTIME edge right after full
	// projection and assert rule_pack is stamped and all upgraded properties match.
	upgradedRows, err := exec.Query(ctx, `MATCH (:Repository {id: $repo})-[rel:DECLARES_RUNTIME]->(d:RuntimeDeclaration {repo_id: $repo, relative_path: '.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
RETURN d.rule_pack AS pack, d.evidence_source AS src, d.scope_id AS scope, d.generation_id AS gen, d.raw_spec AS raw, d.spec_kind AS kind, d.version_major AS major,
       rel.rule_pack AS rpack, rel.evidence_source AS rsrc, rel.raw_spec AS rraw, rel.spec_kind AS rkind`,
		map[string]any{"repo": repoA})
	if err != nil || len(upgradedRows) != 1 {
		t.Fatalf("readback upgraded .nvmrc RuntimeDeclaration + edge: rows=%+v err=%v", upgradedRows, err)
	}
	u := upgradedRows[0]
	if u["pack"] != "runtime_declaration_projection" || u["src"] != "reducer/runtime_declaration" ||
		u["scope"] != scopeA || u["gen"] != "gen-2" || u["raw"] != "20" || u["kind"] != "exact" || u["major"] != int64(20) ||
		u["rpack"] != "runtime_declaration_projection" || u["rsrc"] != "reducer/runtime_declaration" ||
		u["rraw"] != "20" || u["rkind"] != "exact" {
		t.Fatalf("upgraded .nvmrc RuntimeDeclaration or edge mismatch: %+v", u)
	}

	// Assert colliding foreign-owned RuntimeDeclaration kept its properties and provenance untouched,
	// AND its colliding foreign DECLARES_RUNTIME edge kept evidence_source, raw_spec, and NULL rule_pack.
	foreignRDRows, err := exec.Query(ctx, `MATCH (r:Repository {id: $repo})-[rel:DECLARES_RUNTIME]->(d:RuntimeDeclaration {repo_id: $repo, relative_path: 'foreign-collide/.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
RETURN d.evidence_source AS src, d.rule_pack AS pack, d.raw_spec AS raw, d.version_major AS major,
       rel.evidence_source AS rsrc, rel.rule_pack AS rpack, rel.raw_spec AS rraw, rel.spec_kind AS rkind`,
		map[string]any{"repo": repoA})
	if err != nil || len(foreignRDRows) != 1 {
		t.Fatalf("readback foreign RuntimeDeclaration + edge: rows=%+v err=%v", foreignRDRows, err)
	}
	if foreignRDRows[0]["src"] != "some/other-writer" || foreignRDRows[0]["pack"] != "other_pack" ||
		foreignRDRows[0]["raw"] != "16-foreign" || foreignRDRows[0]["major"] != int64(16) {
		t.Fatalf("foreign RuntimeDeclaration was clobbered: %+v", foreignRDRows[0])
	}
	if foreignRDRows[0]["rsrc"] != "some/other-writer" || foreignRDRows[0]["rpack"] != nil ||
		foreignRDRows[0]["rraw"] != "16-foreign" || foreignRDRows[0]["rkind"] != "exact" {
		t.Fatalf("foreign DECLARES_RUNTIME edge was clobbered on write: %+v", foreignRDRows[0])
	}

	// Assert bare-NULL unowned RuntimeDeclaration was NOT adopted (bare-NULL is restricted to CodeownerTeam)
	// AND no DECLARES_RUNTIME edge was created onto it.
	bareRDRows, err := exec.Query(ctx, `MATCH (d:RuntimeDeclaration {repo_id: $repo, relative_path: 'bare-null/.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
OPTIONAL MATCH (:Repository {id: $repo})-[rel:DECLARES_RUNTIME]->(d)
RETURN d.evidence_source AS src, d.rule_pack AS pack, d.raw_spec AS raw, d.version_major AS major, count(rel) AS rel_count`,
		map[string]any{"repo": repoA})
	if err != nil || len(bareRDRows) != 1 {
		t.Fatalf("readback bare-NULL RuntimeDeclaration: rows=%+v err=%v", bareRDRows, err)
	}
	if bareRDRows[0]["src"] != nil || bareRDRows[0]["pack"] != nil || bareRDRows[0]["raw"] != "14-unowned" ||
		bareRDRows[0]["major"] != int64(14) || bareRDRows[0]["rel_count"] != int64(0) {
		t.Fatalf("bare-NULL RuntimeDeclaration or edge must not be adopted/created: %+v", bareRDRows[0])
	}

	rdHandlerB := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeB, "gen-2", "r-b", repoB, false, nil, nil),
			runtimeDeclFact(scopeB, "gen-2", "rd-b1", repoB, ".nvmrc", 1, 0, "node", "22", "exact", map[string]any{"version_major": 22}),
		}},
	}
	if _, err := rdHandlerB.Handle(ctx, reducercontract.Intent{
		IntentID: "live-rd-b1", ScopeID: scopeB, GenerationID: "gen-2", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("rdHandlerB full: %v", err)
	}

	// Delta deletion of .nvmrc, foreign-collide/.nvmrc, and bare-null/.nvmrc in repoA:
	// - repoA's .nvmrc is retracted
	// - repoA's go.mod and repoB's .nvmrc survive
	// - foreign-collide/.nvmrc and bare-null/.nvmrc nodes survive retract untouched
	rdHandlerADelta := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeA, "gen-3", "r-a-delta", repoA, true, nil, []string{".nvmrc", "foreign-collide/.nvmrc", "bare-null/.nvmrc"}),
		}},
	}
	if _, err := rdHandlerADelta.Handle(ctx, reducercontract.Intent{
		IntentID: "live-rd-a2", ScopeID: scopeA, GenerationID: "gen-3", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("rdHandlerADelta: %v", err)
	}
	rows, err := exec.Query(ctx, `MATCH (r:Repository)-[rel:DECLARES_RUNTIME]->(d:RuntimeDeclaration) WHERE r.id IN $repos AND rel.evidence_source = 'reducer/runtime_declaration' RETURN r.id AS repo, d.relative_path AS path, d.rule_pack AS pack ORDER BY repo, path`, map[string]any{"repos": []string{repoA, repoB}})
	if err != nil {
		t.Fatalf("query owned RuntimeDeclaration: %v", err)
	}
	if len(rows) != 2 || rows[0]["repo"] != repoA || rows[0]["path"] != "go.mod" || rows[1]["repo"] != repoB || rows[1]["path"] != ".nvmrc" {
		t.Fatalf("unexpected owned RuntimeDeclaration rows after cross-repo delta delete: %+v", rows)
	}
	foreignAfterRetract, err := exec.Query(ctx, `MATCH (r:Repository {id: $repo})-[rel:DECLARES_RUNTIME]->(d:RuntimeDeclaration {repo_id: $repo, relative_path: 'foreign-collide/.nvmrc'})
RETURN d.evidence_source AS src, d.rule_pack AS pack, d.raw_spec AS raw,
       rel.evidence_source AS rsrc, rel.rule_pack AS rpack, rel.raw_spec AS rraw, rel.spec_kind AS rkind`,
		map[string]any{"repo": repoA})
	if err != nil || len(foreignAfterRetract) != 1 ||
		foreignAfterRetract[0]["src"] != "some/other-writer" || foreignAfterRetract[0]["pack"] != "other_pack" || foreignAfterRetract[0]["raw"] != "16-foreign" ||
		foreignAfterRetract[0]["rsrc"] != "some/other-writer" || foreignAfterRetract[0]["rpack"] != nil || foreignAfterRetract[0]["rraw"] != "16-foreign" || foreignAfterRetract[0]["rkind"] != "exact" {
		t.Fatalf("foreign RuntimeDeclaration and edge did not survive retract untouched: rows=%+v err=%v", foreignAfterRetract, err)
	}

	// 2. Codeowners upgrade: adopts legacy bare-MERGE CodeownerTeam, preserves foreign-owned CodeownerTeam,
	// keeps parallel edges, max(order_index), and foreign CodeownerTeam survives subsequent retract too.
	coHandlerA := rulepack.Handler{
		Pack: coPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeA, "gen-2", "rco-a", repoA, false, nil, nil),
			codeownersFact(scopeA, "gen-2", "co-a1", repoA, ".github/CODEOWNERS", "*.go", 1, []string{teamShared, teamOnlyA, teamForeign}),
			codeownersFact(scopeA, "gen-2", "co-a2", repoA, ".github/CODEOWNERS", "*.go", 4, []string{teamShared}),
			codeownersFact(scopeA, "gen-2", "co-a3", repoA, ".github/CODEOWNERS", "*.md", 2, []string{teamShared}),
		}},
	}
	if _, err := coHandlerA.Handle(ctx, reducercontract.Intent{
		IntentID: "live-co-a1", ScopeID: scopeA, GenerationID: "gen-2", Domain: coPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("coHandlerA: %v", err)
	}
	coRows, err := exec.Query(ctx, `MATCH (r:Repository {id: $repo})-[rel:DECLARES_CODEOWNER]->(t:CodeownerTeam) WHERE rel.evidence_source = 'reducer/codeowners' RETURN t.ref AS ref, rel.pattern AS pat, rel.order_index AS ord, t.rule_pack AS tpack ORDER BY ref, pat`, map[string]any{"repo": repoA})
	if err != nil {
		t.Fatalf("query DECLARES_CODEOWNER: %v", err)
	}
	if len(coRows) != 4 {
		t.Fatalf("DECLARES_CODEOWNER owned rows = %+v, want 4 parallel edges", coRows)
	}
	foundAdopted := false
	for _, r := range coRows {
		if r["ref"] == teamShared && r["pat"] == "*.go" {
			if r["ord"] != int64(4) || r["tpack"] != "codeowners_ownership" {
				t.Fatalf("adopted shared team edge mismatch: %+v", r)
			}
			foundAdopted = true
		}
	}
	if !foundAdopted {
		t.Fatalf("missing adopted %s *.go row in %+v", teamShared, coRows)
	}

	// Retract all codeowners for repoA via candidate-path deletion and assert foreign CodeownerTeam
	// and its foreign edge survive completely untouched.
	coHandlerARetract := rulepack.Handler{
		Pack: coPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeA, "gen-3", "rco-a-del", repoA, true, nil, []string{".github/CODEOWNERS"}),
		}},
	}
	if _, err := coHandlerARetract.Handle(ctx, reducercontract.Intent{
		IntentID: "live-co-a2", ScopeID: scopeA, GenerationID: "gen-3", Domain: coPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("coHandlerARetract: %v", err)
	}
	ftRows, err := exec.Query(ctx, `MATCH (r:Repository {id: $repo})-[rel:DECLARES_CODEOWNER]->(t:CodeownerTeam {ref: $ref})
RETURN t.evidence_source AS src, t.rule_pack AS pack, t.custom_keep AS keep, rel.evidence_source AS rsrc, rel.pattern AS pat`,
		map[string]any{"repo": repoA, "ref": teamForeign})
	if err != nil || len(ftRows) != 1 {
		t.Fatalf("foreign CodeownerTeam did not survive write+retract: rows=%+v err=%v", ftRows, err)
	}
	if ftRows[0]["src"] != "some/other-writer" || ftRows[0]["pack"] != "other_pack" ||
		ftRows[0]["keep"] != "keep-me" || ftRows[0]["rsrc"] != "some/other-writer" || ftRows[0]["pat"] != "*.sql" {
		t.Fatalf("foreign CodeownerTeam mutated across write+retract: %+v", ftRows[0])
	}
}

func TestBundledCodeMetadataPacksLiveNeo4jMissingRepositoryDefersThenRecovers(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	runID := fmt.Sprintf("rp-code-missing-repo-%d", time.Now().UnixNano())
	repoID := "repository:" + runID
	scopeID := "scope:" + runID
	teamRef := "@org/" + runID + "-team"

	liveCodeMetadataCleanup(t, exec, []string{repoID}, []string{teamRef})

	nodes := generic.NewGenericNodeWriterWithDialect(exec, 500, search.Off)
	edges := generic.NewGenericEdgeWriter(exec, 500)
	adm := &recordingGraphWriters{}

	rdPack := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	coPack := loadBundledPack(t, reducercontract.DomainCodeownersOwnership)

	rdHandler := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeID, "gen-1", "r1", repoID, false, nil, nil),
			runtimeDeclFact(scopeID, "gen-1", "rd1", repoID, ".nvmrc", 1, 0, "node", "20", "exact", map[string]any{"version_major": 20}),
		}},
	}
	coHandler := rulepack.Handler{
		Pack: coPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeID, "gen-1", "r2", repoID, false, nil, nil),
			codeownersFact(scopeID, "gen-1", "co1", repoID, ".github/CODEOWNERS", "*.go", 0, []string{teamRef}),
		}},
	}

	// Before Repository exists in Neo4j, both handlers MUST defer with retryable NodesNotReadyError.
	var nr rulepack.NodesNotReadyError
	if _, err := rdHandler.Handle(ctx, reducercontract.Intent{
		IntentID: "live-missing-rd-1", ScopeID: scopeID, GenerationID: "gen-1", Domain: rdPack.Domain, AttemptCount: 1,
	}); !errors.As(err, &nr) || nr.FailureClass() != readiness.RulePackNodesNotReadyFailureClass {
		t.Fatalf("runtime_declaration without Repository err = %v, want NodesNotReadyError(%s)", err, readiness.RulePackNodesNotReadyFailureClass)
	}
	if _, err := coHandler.Handle(ctx, reducercontract.Intent{
		IntentID: "live-missing-co-1", ScopeID: scopeID, GenerationID: "gen-1", Domain: coPack.Domain, AttemptCount: 1,
	}); !errors.As(err, &nr) || nr.FailureClass() != readiness.RulePackNodesNotReadyFailureClass {
		t.Fatalf("codeowners without Repository err = %v, want NodesNotReadyError(%s)", err, readiness.RulePackNodesNotReadyFailureClass)
	}

	// Once canonical Repository commits, retries succeed and materialize both edges.
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalUpsert,
		Cypher:     `MERGE (r:Repository {id: $repo}) SET r.evidence_source = 'projector/git'`,
		Parameters: map[string]any{"repo": repoID},
	}); err != nil {
		t.Fatalf("seed Repository: %v", err)
	}
	if _, err := rdHandler.Handle(ctx, reducercontract.Intent{
		IntentID: "live-missing-rd-2", ScopeID: scopeID, GenerationID: "gen-1", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("runtime_declaration retry after Repository commit: %v", err)
	}
	if _, err := coHandler.Handle(ctx, reducercontract.Intent{
		IntentID: "live-missing-co-2", ScopeID: scopeID, GenerationID: "gen-1", Domain: coPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("codeowners retry after Repository commit: %v", err)
	}

	n, e, paths := liveRuntimeCounts(t, ctx, exec, repoID)
	if n != 1 || e != 1 || !slices.Equal(paths, []string{".nvmrc"}) {
		t.Fatalf("after Repository commit runtime_declaration = (%d,%d,%v), want (1,1,[.nvmrc])", n, e, paths)
	}
	coRows, err := exec.Query(ctx, `MATCH (:Repository {id: $repo})-[rel:DECLARES_CODEOWNER]->(:CodeownerTeam {ref: $ref}) RETURN count(rel) AS c`,
		map[string]any{"repo": repoID, "ref": teamRef})
	if err != nil || len(coRows) != 1 || coRows[0]["c"] != int64(1) {
		t.Fatalf("after Repository commit codeowners edges = %+v (err=%v), want 1", coRows, err)
	}
}

func TestBundledRuntimeDeclarationLiveNeo4jLastPinFileDelete(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	repoID := fmt.Sprintf("repository:rp-lastfile-%d", time.Now().UnixNano())
	scopeID := "scope:" + repoID
	liveCodeMetadataCleanup(t, exec, []string{repoID}, nil)

	if err := exec.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalUpsert,
		Cypher:     `MERGE (r:Repository {id: $repo}) SET r.evidence_source = 'projector/git'`,
		Parameters: map[string]any{"repo": repoID},
	}); err != nil {
		t.Fatalf("seed Repository: %v", err)
	}

	rdPack := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	nodes := generic.NewGenericNodeWriterWithDialect(exec, 500, search.Off)
	edges := generic.NewGenericEdgeWriter(exec, 500)
	adm := &recordingGraphWriters{}

	h1 := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeID, "gen-1", "r1", repoID, false, nil, nil),
			runtimeDeclFact(scopeID, "gen-1", "rd1", repoID, ".python-version", 1, 0, "python", "3.12.1", "exact", map[string]any{"version_major": 3}),
		}},
	}
	if _, err := h1.Handle(ctx, reducercontract.Intent{
		IntentID: "live-lf-1", ScopeID: scopeID, GenerationID: "gen-1", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("gen-1 Handle: %v", err)
	}
	// Seed a foreign-owned declaration on the same repository.
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher: `MATCH (r:Repository {id: $repo})
MERGE (d:RuntimeDeclaration {repo_id: $repo, relative_path: 'foreign/.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
SET d.evidence_source = 'some/other-writer'
MERGE (r)-[rel:DECLARES_RUNTIME]->(d)
SET rel.evidence_source = 'some/other-writer'`,
		Parameters: map[string]any{"repo": repoID},
	}); err != nil {
		t.Fatalf("seed foreign declaration: %v", err)
	}

	// Full generation with zero pin files retracts every owned declaration while preserving foreign.
	h2 := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeID, "gen-2", "r2", repoID, false, nil, nil),
		}},
	}
	if _, err := h2.Handle(ctx, reducercontract.Intent{
		IntentID: "live-lf-2", ScopeID: scopeID, GenerationID: "gen-2", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("gen-2 Handle: %v", err)
	}
	ownedRows, err := exec.Query(ctx, `MATCH (:Repository {id: $repo})-[rel:DECLARES_RUNTIME]->(d:RuntimeDeclaration) WHERE d.evidence_source = 'reducer/runtime_declaration' RETURN count(rel) AS c`, map[string]any{"repo": repoID})
	if err != nil || len(ownedRows) != 1 || ownedRows[0]["c"] != int64(0) {
		t.Fatalf("owned declarations after last pin file deleted = %+v (err=%v), want 0", ownedRows, err)
	}
	n, e, paths := liveRuntimeCounts(t, ctx, exec, repoID)
	if n != 1 || e != 1 || !slices.Equal(paths, []string{"foreign/.nvmrc"}) {
		t.Fatalf("after last-pin-file delete: (%d,%d,%v), want only [foreign/.nvmrc]", n, e, paths)
	}
}

func TestBundledRuntimeDeclarationLiveNeo4jCrossedRepoPathLists(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	runID := time.Now().UnixNano()
	repoA := fmt.Sprintf("repository:rp-cross-a-%d", runID)
	repoB := fmt.Sprintf("repository:rp-cross-b-%d", runID)
	scopeID := fmt.Sprintf("scope:rp-cross-%d", runID)
	liveCodeMetadataCleanup(t, exec, []string{repoA, repoB}, nil)

	if err := exec.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalUpsert,
		Cypher:     `UNWIND $repos AS id MERGE (r:Repository {id: id}) SET r.evidence_source = 'projector/git'`,
		Parameters: map[string]any{"repos": []string{repoA, repoB}},
	}); err != nil {
		t.Fatalf("seed Repositories: %v", err)
	}

	rdPack := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	nodes := generic.NewGenericNodeWriterWithDialect(exec, 500, search.Off)
	edges := generic.NewGenericEdgeWriter(exec, 500)
	adm := &recordingGraphWriters{}

	hFull := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeID, "gen-1", "r-a", repoA, false, nil, nil),
			repoFact(scopeID, "gen-1", "r-b", repoB, false, nil, nil),
			runtimeDeclFact(scopeID, "gen-1", "rd-a1", repoA, ".nvmrc", 1, 0, "node", "20", "exact", map[string]any{"version_major": 20}),
			runtimeDeclFact(scopeID, "gen-1", "rd-a2", repoA, ".tool-versions", 1, 0, "python", "3.12.1", "exact", map[string]any{"version_major": 3}),
			runtimeDeclFact(scopeID, "gen-1", "rd-b1", repoB, ".nvmrc", 1, 0, "node", "20", "exact", map[string]any{"version_major": 20}),
			runtimeDeclFact(scopeID, "gen-1", "rd-b2", repoB, ".tool-versions", 1, 0, "python", "3.12.1", "exact", map[string]any{"version_major": 3}),
		}},
	}
	if _, err := hFull.Handle(ctx, reducercontract.Intent{
		IntentID: "live-cross-1", ScopeID: scopeID, GenerationID: "gen-1", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("full Handle: %v", err)
	}

	// Crossed delta lists in one intent: repoA deletes .nvmrc, repoB deletes .tool-versions.
	hDelta := rulepack.Handler{
		Pack: rdPack, Nodes: nodes, Edges: edges, AdmissionWriter: adm,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeID, "gen-2", "r-a-d", repoA, true, nil, []string{".nvmrc"}),
			repoFact(scopeID, "gen-2", "r-b-d", repoB, true, nil, []string{".tool-versions"}),
		}},
	}
	if _, err := hDelta.Handle(ctx, reducercontract.Intent{
		IntentID: "live-cross-2", ScopeID: scopeID, GenerationID: "gen-2", Domain: rdPack.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("crossed delta Handle: %v", err)
	}

	if n, e, p := liveRuntimeCounts(t, ctx, exec, repoA); n != 1 || e != 1 || !slices.Equal(p, []string{".tool-versions"}) {
		t.Fatalf("repoA after crossed delta = (%d,%d,%v), want (1,1,[.tool-versions])", n, e, p)
	}
	if n, e, p := liveRuntimeCounts(t, ctx, exec, repoB); n != 1 || e != 1 || !slices.Equal(p, []string{".nvmrc"}) {
		t.Fatalf("repoB after crossed delta = (%d,%d,%v), want (1,1,[.nvmrc])", n, e, p)
	}
}

func TestBundledRuntimeDeclarationLiveNeo4jConcurrentRepositories(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	const repoCount = 8
	runID := time.Now().UnixNano()
	ids := make([]string, repoCount)
	for i := range ids {
		ids[i] = fmt.Sprintf("repository:rp-race-%d-%d", runID, i)
	}
	liveCodeMetadataCleanup(t, exec, ids, nil)

	if err := exec.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalUpsert,
		Cypher:     `UNWIND $repos AS id MERGE (r:Repository {id: id}) SET r.evidence_source = 'projector/git'`,
		Parameters: map[string]any{"repos": ids},
	}); err != nil {
		t.Fatalf("seed Repositories: %v", err)
	}

	rdPack := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	nodes := generic.NewGenericNodeWriterWithDialect(exec, 500, search.Off)
	edges := generic.NewGenericEdgeWriter(exec, 500)

	fullEnvs := func(repoID, gen string) []facts.Envelope {
		return []facts.Envelope{
			repoFact(repoID, gen, "r-"+repoID, repoID, false, nil, nil),
			runtimeDeclFact(repoID, gen, "d1-"+repoID, repoID, ".tool-versions", 1, 0, "node", "20.11.1", "exact", map[string]any{"version_major": 20}),
			runtimeDeclFact(repoID, gen, "d2-"+repoID, repoID, ".tool-versions", 2, 0, "python", "3.12.1", "exact", map[string]any{"version_major": 3}),
			runtimeDeclFact(repoID, gen, "d3-"+repoID, repoID, ".nvmrc", 1, 0, "node", "18", "exact", map[string]any{"version_major": 18}),
		}
	}
	runRound := func(gen string, envFor func(i int, repoID string) []facts.Envelope) {
		var wg sync.WaitGroup
		for i, repoID := range ids {
			wg.Add(1)
			go func(idx int, repoID string) {
				defer wg.Done()
				h := rulepack.Handler{
					Pack:            rdPack,
					Reader:          &recordingReader{envs: envFor(idx, repoID)},
					Nodes:           nodes,
					Edges:           edges,
					AdmissionWriter: &recordingGraphWriters{},
				}
				if _, err := h.Handle(ctx, reducercontract.Intent{
					IntentID: gen + "-" + repoID, ScopeID: repoID, GenerationID: gen,
					Domain: rdPack.Domain, AttemptCount: 1,
				}); err != nil {
					t.Errorf("%s Handle(%s): %v", gen, repoID, err)
				}
			}(i, repoID)
		}
		wg.Wait()
	}

	runRound("gen-1", func(_ int, repoID string) []facts.Envelope { return fullEnvs(repoID, "gen-1") })
	runRound("gen-1-replay", func(_ int, repoID string) []facts.Envelope { return fullEnvs(repoID, "gen-1-replay") })
	for _, repoID := range ids {
		if n, e, p := liveRuntimeCounts(t, ctx, exec, repoID); n != 3 || e != 3 {
			t.Fatalf("after concurrent full rounds %s: (%d,%d,%v), want (3,3)", repoID, n, e, p)
		}
	}

	// Even repos delete .nvmrc; odd repos touch main.go.
	runRound("gen-2", func(i int, repoID string) []facts.Envelope {
		if i%2 == 0 {
			return []facts.Envelope{repoFact(repoID, "gen-2", "rd-"+repoID, repoID, true, nil, []string{".nvmrc"})}
		}
		return []facts.Envelope{repoFact(repoID, "gen-2", "rd-"+repoID, repoID, true, []string{"main.go"}, nil)}
	})
	for i, repoID := range ids {
		wantN := int64(3)
		wantPaths := []string{".nvmrc", ".tool-versions"}
		if i%2 == 0 {
			wantN = 2
			wantPaths = []string{".tool-versions"}
		}
		if n, e, p := liveRuntimeCounts(t, ctx, exec, repoID); n != wantN || e != wantN || !slices.Equal(p, wantPaths) {
			t.Fatalf("after concurrent deltas %s: (%d,%d,%v), want (%d,%d,%v)", repoID, n, e, p, wantN, wantN, wantPaths)
		}
	}
}

// TestBundledRuntimeDeclarationLiveNeo4jAdoptsLegacyOnMatch skips the retract
// (first generation, first attempt), so the seeded legacy node and edge are still
// present when the pack writes and only the ON MATCH adoption predicate can
// upgrade them. The legacy_marker properties are not pack outputs: they survive
// an in-place upgrade and are lost by a delete and re-create.
func TestBundledRuntimeDeclarationLiveNeo4jAdoptsLegacyOnMatch(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	repoID := fmt.Sprintf("repository:rp-adopt-%d", time.Now().UnixNano())
	scopeID := "scope:" + repoID
	liveCodeMetadataCleanup(t, exec, []string{repoID}, nil)
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher: `MERGE (r:Repository {id: $repo}) SET r.evidence_source = 'projector/git'
MERGE (d:RuntimeDeclaration {repo_id: $repo, relative_path: '.nvmrc', line_number: 1, runtime: 'node', order_index: 0})
SET d.raw_spec = '18', d.spec_kind = 'exact', d.version_major = 18, d.generation_id = 'gen-legacy',
    d.evidence_source = 'reducer/runtime_declaration', d.legacy_marker = 'node'
MERGE (r)-[rel:DECLARES_RUNTIME]->(d)
SET rel.raw_spec = '18', rel.spec_kind = 'exact', rel.generation_id = 'gen-legacy',
    rel.evidence_source = 'reducer/runtime_declaration', rel.legacy_marker = 'edge'`,
		Parameters: map[string]any{"repo": repoID},
	}); err != nil {
		t.Fatalf("seed legacy RuntimeDeclaration: %v", err)
	}

	rdPack := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	checked := 0
	handler := rulepack.Handler{
		Pack: rdPack, AdmissionWriter: &recordingGraphWriters{},
		Nodes: generic.NewGenericNodeWriterWithDialect(exec, 500, search.Off),
		Edges: generic.NewGenericEdgeWriter(exec, 500),
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact(scopeID, "gen-1", "r", repoID, false, nil, nil),
			runtimeDeclFact(scopeID, "gen-1", "rd", repoID, ".nvmrc", 1, 0, "node", "20", "exact", map[string]any{"version_major": 20}),
		}},
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
			checked++
			return false, nil
		},
	}
	result, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID: "live-adopt", ScopeID: scopeID, GenerationID: "gen-1", Domain: rdPack.Domain, AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if checked != 1 {
		t.Fatalf("PriorGenerationCheck calls = %d, want 1 (the retract must be skipped)", checked)
	}
	if result.CanonicalWrites != 2 {
		t.Fatalf("CanonicalWrites = %d, want 2: the post-SET count must include the adopted node and edge", result.CanonicalWrites)
	}

	rows, err := exec.Query(ctx, `MATCH (:Repository {id: $repo})-[rel:DECLARES_RUNTIME]->(d:RuntimeDeclaration {repo_id: $repo})
RETURN d.legacy_marker AS marker, d.rule_pack AS pack, d.scope_id AS scope, d.generation_id AS gen, d.raw_spec AS raw, d.version_major AS major,
       rel.legacy_marker AS rmarker, rel.rule_pack AS rpack, rel.generation_id AS rgen, rel.raw_spec AS rraw`, map[string]any{"repo": repoID})
	if err != nil || len(rows) != 1 {
		t.Fatalf("adopted rows = %v (err=%v), want exactly one node and edge", rows, err)
	}
	for key, want := range map[string]any{
		"marker": "node", "pack": "runtime_declaration_projection", "scope": scopeID, "gen": "gen-1", "raw": "20", "major": int64(20),
		"rmarker": "edge", "rpack": "runtime_declaration_projection", "rgen": "gen-1", "rraw": "20",
	} {
		if rows[0][key] != want {
			t.Errorf("%s = %#v, want %#v", key, rows[0][key], want)
		}
	}
}
