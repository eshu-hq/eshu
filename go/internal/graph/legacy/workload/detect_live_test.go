// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package workload_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	legacyworkload "github.com/eshu-hq/eshu/go/internal/graph/legacy/workload"
)

// TestLiveDetectClassifiesSeededCases is the #8795 positive/negative/ambiguous
// proof of the shared detection path on the Neo4j the DSN points at.
// It seeds one fixture per retirement case (nonce-scoped, so it is safe on a
// shared backend) and asserts the verdict of each through the same Detect call
// the readiness check, the dry run and the execute verification use.
func TestLiveDetectClassifiesSeededCases(t *testing.T) {
	db := openLiveDB(t)
	f := seedFixture(t, db)

	report, err := legacyworkload.Detect(context.Background(), db, legacyworkload.Options{
		IDs: append(f.legacyIDs(), f.extraIDs()...), // none of the extras may become a candidate
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]legacyworkload.Verdict{}
	for _, v := range report.Verdicts {
		got[v.ID] = v
	}
	for _, id := range f.extraIDs() {
		if _, found := got[id]; found {
			t.Fatalf("%s: a node whose id is not the legacy handle must never be a candidate", id)
		}
	}
	want := map[string]struct {
		reason string
		rels   map[string]int
	}{
		"p1":  {legacyworkload.BlockedNone, map[string]int{}},
		"n2":  {legacyworkload.BlockedHasInstances, map[string]int{}},
		"n2b": {legacyworkload.BlockedHasInstances, map[string]int{}},
		"n3":  {legacyworkload.BlockedNoTwin, map[string]int{}},
		"n4":  {legacyworkload.BlockedNoTwin, map[string]int{}},
		"n5":  {legacyworkload.BlockedRelationships, map[string]int{"DOCUMENTS": 1}},
		"n5b": {legacyworkload.BlockedRelationships, map[string]int{"DEPENDS_ON": 1}},
		"n6":  {legacyworkload.BlockedNoTwin, map[string]int{}},
		"n7":  {legacyworkload.BlockedNoTwin, map[string]int{}},
		"n8":  {legacyworkload.BlockedRelationships, map[string]int{"DEFINES": 1}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d verdicts, want %d: %+v", len(got), len(want), got)
	}
	for name, w := range want {
		v, ok := got[f.legacy(name)]
		if !ok {
			t.Errorf("%s: no verdict", name)
			continue
		}
		if v.BlockedReason != w.reason || v.Eligible != (w.reason == legacyworkload.BlockedNone) {
			t.Errorf("%s: eligible=%v reason=%q, want reason %q", name, v.Eligible, v.BlockedReason, w.reason)
		}
		for typ, n := range w.rels {
			if v.Relationships[typ] != n {
				t.Errorf("%s: relationships[%s] = %d, want %d (all: %v)", name, typ, v.Relationships[typ], n, v.Relationships)
			}
		}
		if len(v.Relationships) != len(w.rels) {
			t.Errorf("%s: relationships = %v, want %v", name, v.Relationships, w.rels)
		}
	}

	// The unscoped scan must find the same set (plus anything else on a shared
	// backend), so the label-wide read agrees with the id-anchored one.
	full, err := legacyworkload.Detect(context.Background(), db, legacyworkload.Options{MaxExamined: 5000, PageSize: 7})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, v := range full.Verdicts {
		seen[v.ID] = true
	}
	for _, name := range caseNames {
		if !seen[f.legacy(name)] {
			t.Errorf("full scan missed %s", name)
		}
	}
	for _, id := range f.extraIDs() {
		if seen[id] {
			t.Errorf("full scan returned %s, which is not legacy-shaped", id)
		}
	}
}

// TestLiveDetectTwoScopedNodesSameNameIsNotACandidate is the A1 ambiguous
// case: two scoped nodes with one name in different repositories are
// legitimately ambiguous to the resolver and are never a leftover.
func TestLiveDetectTwoScopedNodesSameNameIsNotACandidate(t *testing.T) {
	db := openLiveDB(t)
	f := seedFixture(t, db)
	for _, r := range []string{"a1", "a2"} {
		db.mustWrite(t, `CREATE (:Repository {id: $id})`, map[string]any{"id": f.repo(r)})
		db.mustWrite(t, `CREATE (:Workload {id: $id, name: $name, repo_id: $repo, generation_id: 'g1'})`,
			map[string]any{"id": f.scoped(r, "dup"), "name": "dup-" + f.nonce, "repo": f.repo(r)})
	}
	report, err := legacyworkload.Detect(context.Background(), db, legacyworkload.Options{
		IDs: []string{f.scoped("a1", "dup"), f.scoped("a2", "dup"), "workload:dup-" + f.nonce},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Verdicts) != 0 {
		t.Fatalf("verdicts = %+v, want none: two scoped same-name nodes are not leftovers", report.Verdicts)
	}
}

// TestLiveDeleteNeo4jCoRetiresSupersededInstances proves live Neo4j execution,
// Detect-vs-delete gate parity, canonical preservation, rerun idempotency, and
// concurrent-writer lock-wait recheck on locked superseded legacy
// WorkloadInstance nodes (x IN insts).
func TestLiveDeleteNeo4jCoRetiresSupersededInstances(t *testing.T) {
	db := openLiveDB(t)
	ctx := context.Background()
	applyProductionSchema(t, db, "workload_id", "repository_id", "workload_instance_id", "workload_instance_workload_id")

	nonce := fmt.Sprintf("p13462-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, err := db.write(context.Background(),
			`MATCH (n) WHERE n.id CONTAINS $nonce OR n.workload_id CONTAINS $nonce DETACH DELETE n`,
			map[string]any{"nonce": nonce})
		if err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	repoA := "repository:" + nonce + ":a"
	repoB := "repository:" + nonce + ":b"
	platform := "platform:" + nonce + ":eks"
	cloudRes := "cloud:" + nonce + ":rds"
	db.mustWrite(t, `CREATE (:Repository {id: $id})`, map[string]any{"id": repoA})
	db.mustWrite(t, `CREATE (:Repository {id: $id})`, map[string]any{"id": repoB})
	db.mustWrite(t, `CREATE (:Platform {id: $id})`, map[string]any{"id": platform})
	db.mustWrite(t, `CREATE (:CloudResource {id: $id})`, map[string]any{"id": cloudRes})

	seedPair := func(stem, repo string) (legacyW, twinW, name string) {
		name = stem + "-" + nonce
		legacyW = "workload:" + name
		twinW = "workload:" + repo + ":" + name
		db.mustWrite(t, `CREATE (:Workload {id: $id, name: $name, repo_id: $repo})`,
			map[string]any{"id": legacyW, "name": name, "repo": repo})
		db.mustWrite(t, `CREATE (:Workload {id: $id, name: $name, repo_id: $repo, generation_id: 'g1'})`,
			map[string]any{"id": twinW, "name": name, "repo": repo})
		db.mustWrite(t, `MATCH (r:Repository {id: $r}), (w:Workload {id: $w}) CREATE (r)-[:DEFINES]->(w)`,
			map[string]any{"r": repo, "w": legacyW})
		db.mustWrite(t, `MATCH (r:Repository {id: $r}), (w:Workload {id: $w}) CREATE (r)-[:DEFINES]->(w)`,
			map[string]any{"r": repo, "w": twinW})
		return legacyW, twinW, name
	}
	seedCanonicalInst := func(twinW, repo, name, env string) string {
		ciID := "workload-instance:" + repo + ":" + name + ":" + env
		db.mustWrite(t, `CREATE (:WorkloadInstance {id: $id, name: $name, repo_id: $repo, environment: $env, workload_id: $w, generation_id: 'g1'})`,
			map[string]any{"id": ciID, "name": name, "repo": repo, "env": env, "w": twinW})
		db.mustWrite(t, `MATCH (i:WorkloadInstance {id: $i}), (w:Workload {id: $w}) CREATE (i)-[:INSTANCE_OF]->(w)`,
			map[string]any{"i": ciID, "w": twinW})
		return ciID
	}
	seedLegacyInst := func(legacyW, repo, name, env, workloadProp string, hasEdge, stamped bool) string {
		liID := "workload-instance:" + name + ":" + env
		params := map[string]any{"id": liID, "name": name, "repo": repo, "env": env, "w": workloadProp}
		if stamped {
			db.mustWrite(t, `CREATE (:WorkloadInstance {id: $id, name: $name, repo_id: $repo, environment: $env, workload_id: $w, generation_id: 'g1'})`, params)
		} else {
			db.mustWrite(t, `CREATE (:WorkloadInstance {id: $id, name: $name, repo_id: $repo, environment: $env, workload_id: $w})`, params)
		}
		if hasEdge {
			db.mustWrite(t, `MATCH (i:WorkloadInstance {id: $i}), (w:Workload {id: $w}) CREATE (i)-[:INSTANCE_OF]->(w)`,
				map[string]any{"i": liID, "w": legacyW})
		}
		return liID
	}

	okW, okTwin, okName := seedPair("ok", repoA)
	okCIProd := seedCanonicalInst(okTwin, repoA, okName, "prod")
	okCIStage := seedCanonicalInst(okTwin, repoA, okName, "staging")
	okLIProd := seedLegacyInst(okW, repoA, okName, "prod", okW, true, false)
	okLIStage := seedLegacyInst(okW, repoA, okName, "staging", okW, false, false)
	db.mustWrite(t, `MATCH (i:WorkloadInstance {id: $i}), (r:Repository {id: $r}) CREATE (i)-[:DEPLOYMENT_SOURCE]->(r)`,
		map[string]any{"i": okLIProd, "r": repoB})
	db.mustWrite(t, `MATCH (i:WorkloadInstance {id: $i}), (p:Platform {id: $p}) CREATE (i)-[:RUNS_ON]->(p)`,
		map[string]any{"i": okLIProd, "p": platform})

	mixW, mixTwin, mixName := seedPair("mix", repoA)
	seedCanonicalInst(mixTwin, repoA, mixName, "prod")
	seedLegacyInst(mixW, repoA, mixName, "prod", mixW, true, false)
	seedLegacyInst(mixW, repoA, mixName, "dev", mixW, true, false)

	xrepoW, xrepoTwin, xrepoName := seedPair("xrepo", repoA)
	seedCanonicalInst(xrepoTwin, repoA, xrepoName, "prod")
	seedLegacyInst(xrepoW, repoB, xrepoName, "prod", xrepoW, true, false)

	stampW, stampTwin, stampName := seedPair("stamp", repoA)
	seedCanonicalInst(stampTwin, repoA, stampName, "prod")
	seedLegacyInst(stampW, repoA, stampName, "prod", stampW, true, true)

	usesW, usesTwin, usesName := seedPair("uses", repoA)
	seedCanonicalInst(usesTwin, repoA, usesName, "prod")
	usesLI := seedLegacyInst(usesW, repoA, usesName, "prod", usesW, true, false)
	db.mustWrite(t, `MATCH (i:WorkloadInstance {id: $i}), (c:CloudResource {id: $c}) CREATE (i)-[:USES]->(c)`,
		map[string]any{"i": usesLI, "c": cloudRes})

	allIDs := []string{okW, mixW, xrepoW, stampW, usesW}

	t.Run("detect and delete gate agree before deletion", func(t *testing.T) {
		report, err := legacyworkload.Detect(ctx, db, legacyworkload.Options{IDs: allIDs})
		if err != nil {
			t.Fatalf("Detect: %v", err)
		}
		if report.Eligible() != 1 {
			t.Fatalf("Eligible() = %d, want 1; verdicts=%+v", report.Eligible(), report.Verdicts)
		}
		rows, err := db.Run(ctx, gateReadForm(t), map[string]any{"ids": allIDs})
		if err != nil {
			t.Fatalf("gateReadForm: %v", err)
		}
		if len(rows) != 1 || rows[0]["id"] != okW {
			t.Fatalf("gateReadForm rows = %v, want [%s]", rows, okW)
		}
	})

	t.Run("delete co-retires legacy workload and its 2 superseded instances atomically", func(t *testing.T) {
		counters, err := db.write(ctx, legacyworkload.DeleteNeo4jCypher, map[string]any{"ids": allIDs})
		if err != nil {
			t.Fatalf("DeleteNeo4jCypher: %v", err)
		}
		if counters.NodesDeleted() != 3 {
			t.Fatalf("NodesDeleted = %d, want 3 (1 legacy workload + 2 superseded instances)", counters.NodesDeleted())
		}
		db.settledCount(t, `MATCH (w:Workload {id: $id}) RETURN count(w) AS c`, map[string]any{"id": okW}, 0, "okW retired")
		db.settledCount(t, `MATCH (i:WorkloadInstance {id: $id}) RETURN count(i) AS c`, map[string]any{"id": okLIProd}, 0, "okLIProd retired")
		db.settledCount(t, `MATCH (i:WorkloadInstance {id: $id}) RETURN count(i) AS c`, map[string]any{"id": okLIStage}, 0, "okLIStage retired")
		db.settledCount(t, `MATCH (w:Workload {id: $id}) RETURN count(w) AS c`, map[string]any{"id": okTwin}, 1, "canonical twin kept")
		db.settledCount(t, `MATCH (i:WorkloadInstance {id: $id}) RETURN count(i) AS c`, map[string]any{"id": okCIProd}, 1, "canonical prod instance kept")
		db.settledCount(t, `MATCH (i:WorkloadInstance {id: $id}) RETURN count(i) AS c`, map[string]any{"id": okCIStage}, 1, "canonical staging instance kept")
		db.settledCount(t, `MATCH (r:Repository {id: $id}) RETURN count(r) AS c`, map[string]any{"id": repoB}, 1, "deployment source repo kept")
		db.settledCount(t, `MATCH (p:Platform {id: $id}) RETURN count(p) AS c`, map[string]any{"id": platform}, 1, "platform kept")
		for _, blocked := range []string{mixW, xrepoW, stampW, usesW} {
			db.settledCount(t, `MATCH (w:Workload {id: $id}) RETURN count(w) AS c`, map[string]any{"id": blocked}, 1, blocked+" must survive")
		}
		again, err := db.write(ctx, legacyworkload.DeleteNeo4jCypher, map[string]any{"ids": allIDs})
		if err != nil || again.NodesDeleted() != 0 {
			t.Fatalf("second run deleted %d (err %v), want 0", again.NodesDeleted(), err)
		}
	})

	t.Run("lock-wait recheck on locked x IN insts prevents race deletion", func(t *testing.T) {
		raceW, raceTwin, raceName := seedPair("raceinst", repoA)
		seedCanonicalInst(raceTwin, repoA, raceName, "prod")
		raceLI := seedLegacyInst(raceW, repoA, raceName, "prod", raceW, true, false)

		session := db.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: db.database})
		defer func() { _ = session.Close(ctx) }()
		tx, err := session.BeginTransaction(ctx)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tx.Run(ctx, `MATCH (i:WorkloadInstance {id: $i}) SET i.generation_id = 'g-late'`, map[string]any{"i": raceLI})
		if err == nil {
			_, err = res.Consume(ctx)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("T1 write on x: %v", err)
		}
		type outcome struct {
			nodes int
			err   error
		}
		done := make(chan outcome, 1)
		go func() {
			counters, err := db.write(ctx, legacyworkload.DeleteNeo4jCypher, map[string]any{"ids": []string{raceW}})
			if err != nil {
				done <- outcome{err: err}
				return
			}
			done <- outcome{nodes: counters.NodesDeleted()}
		}()
		select {
		case o := <-done:
			_ = tx.Rollback(ctx)
			t.Fatalf("delete finished while T1 held lock on x (nodes=%d err=%v)", o.nodes, o.err)
		case <-time.After(time.Second):
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("T1 commit: %v", err)
		}
		o := <-done
		if o.err != nil && !strings.Contains(o.err.Error(), "DeadlockDetected") {
			t.Fatalf("delete err = %v", o.err)
		}
		if o.nodes != 0 {
			t.Fatalf("deleted %d nodes, want 0 after x gained generation_id", o.nodes)
		}
		db.settledCount(t, `MATCH (w:Workload {id: $id}) RETURN count(w) AS c`, map[string]any{"id": raceW}, 1, "raceW kept")
		db.settledCount(t, `MATCH (i:WorkloadInstance {id: $id}) RETURN count(i) AS c`, map[string]any{"id": raceLI}, 1, "raceLI kept")
	})
}
