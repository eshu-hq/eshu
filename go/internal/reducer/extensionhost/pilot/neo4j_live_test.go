// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package pilot

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu-sdk/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/extensionhost"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// packEvidenceSource is the bundled manifest's evidence_source for the
// iam_can_assume pack.
const packEvidenceSource = "reducer/iam-can-assume"

type liveBolt struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openLiveBolt(t *testing.T) *liveBolt {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatal("ESHU_CYPHER_BOLT_DSN or ESHU_NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE"))
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_NEO4J_DATABASE"))
	}
	if database == "" {
		database = "neo4j"
	}
	auth := neo4jdriver.NoAuth()
	if user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); user != "" {
		auth = neo4jdriver.BasicAuth(user, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, auth)
	if err != nil {
		t.Fatalf("open bolt driver: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return &liveBolt{driver: driver, database: database}
}

func (b *liveBolt) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	session := b.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: b.database})
	defer func() { _ = session.Close(ctx) }()
	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		res, err := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
		if err != nil {
			return nil, err
		}
		_, err = res.Consume(ctx)
		return nil, err
	})
	return err
}

func (b *liveBolt) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := b.Execute(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (b *liveBolt) run(t *testing.T, cypher string, params map[string]any) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	session := b.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: b.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("cypher %q: %v", cypher, err)
	}
	recs, err := res.Collect(ctx)
	if err != nil {
		t.Fatalf("collect %q: %v", cypher, err)
	}
	out := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		out = append(out, rec.AsMap())
	}
	return out
}

// liveWriters is the real generic node and edge writer pair on one executor.
type liveWriters struct {
	*generic.GenericNodeWriter
	*generic.GenericEdgeWriter
}

// liveGraph owns a fixed set of CloudResource uids: it deletes them, with
// their relationships, on entry and exit, and seeds them as bare nodes the
// way core's AWS materialization would.
type liveGraph struct {
	bolt *liveBolt
	uids []string
	w    liveWriters
}

func newLiveGraph(t *testing.T, uids []string) *liveGraph {
	t.Helper()
	bolt := openLiveBolt(t)
	g := &liveGraph{bolt: bolt, uids: uids, w: liveWriters{
		GenericNodeWriter: generic.NewGenericNodeWriter(bolt, 0),
		GenericEdgeWriter: generic.NewGenericEdgeWriter(bolt, 0),
	}}
	cleanup := func() {
		bolt.run(t, `MATCH (n:CloudResource) WHERE n.uid IN $uids DETACH DELETE n`, map[string]any{"uids": uids})
	}
	cleanup()
	t.Cleanup(cleanup)
	bolt.run(t, `UNWIND $uids AS uid CREATE (:CloudResource {uid: uid, scope_id: $scope})`,
		map[string]any{"uids": uids, "scope": pilotScopeID})
	return g
}

// edges reads every CAN_ASSUME relationship between the owned uids.
func (g *liveGraph) edges(t *testing.T) []memEdge {
	t.Helper()
	rows := g.bolt.run(t, `MATCH (a:CloudResource)-[r:CAN_ASSUME]->(b:CloudResource)
WHERE a.uid IN $uids AND b.uid IN $uids
RETURN a.uid AS src, b.uid AS dst, properties(r) AS p`, map[string]any{"uids": g.uids})
	out := make([]memEdge, 0, len(rows))
	for _, row := range rows {
		out = append(out, memEdge{Type: "CAN_ASSUME", Source: row["src"].(string), Target: row["dst"].(string), Props: row["p"].(map[string]any)})
	}
	return out
}

func (g *liveGraph) pluginDigest(t *testing.T) goldenSet {
	t.Helper()
	var own []memEdge
	for _, e := range g.edges(t) {
		if e.Props["evidence_source"] == pilotSource {
			own = append(own, e)
		}
	}
	lines, err := canonicalEdgeLines(own)
	if err != nil {
		t.Fatal(err)
	}
	return digest(lines)
}

func (g *liveGraph) byWriter(t *testing.T, src, dst string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, e := range g.edges(t) {
		if e.Source == src && e.Target == dst {
			key, _ := e.Props["writer_key"].(string)
			out[key]++
		}
	}
	return out
}

func (g *liveGraph) host(t *testing.T) *extensionhost.Host {
	t.Helper()
	return newPilotHost(t, extensionhost.ProcessRunner{Command: pilotBinary(t)}, staticGrants(pilotGrants(t)), g.w)
}

// TestLiveNeo4jPilotMatchesGoldenUnderConcurrentRetries runs the real pilot
// through the host into Neo4j 5.26 with the real generic writers: gen-1, then
// four concurrent retries of gen-2. The graph must equal the golden digests,
// which also proves no retry duplicated a relationship.
func TestLiveNeo4jPilotMatchesGoldenUnderConcurrentRetries(t *testing.T) {
	gen1, gen2 := corpus(t)
	want := pilotGolden(t)
	g := newLiveGraph(t, resourceUIDs(gen1))
	host := g.host(t)

	runGeneration(t, host, "gen-1", 1, gen1)
	if got := g.pluginDigest(t); got != want.Gen1Upserts {
		t.Fatalf("Neo4j after gen-1 = %+v, golden %+v", got, want.Gen1Upserts)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for attempt := 1; attempt <= 4; attempt++ {
		wg.Add(1)
		go func(attempt int) {
			defer wg.Done()
			_, err := host.Run(context.Background(), extensionhost.Input{
				Claim: pilotClaim("gen-2", attempt, time.Now().Add(5*time.Minute)), Facts: gen2,
			})
			errs <- err
		}(attempt)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent gen-2 retry: %v", err)
		}
	}
	if got := g.pluginDigest(t); got != want.Gen2Upserts {
		t.Fatalf("Neo4j after concurrent gen-2 retries = %+v, golden %+v", got, want.Gen2Upserts)
	}
}

// TestLiveNeo4jPackAndPluginCoexistOnOnePair repeats the in-memory
// coexistence proof on real Cypher: both writers hold CAN_ASSUME a>c at once,
// in either order, and each retract deletes only its own relationship.
func TestLiveNeo4jPackAndPluginCoexistOnOnePair(t *testing.T) {
	gen1 := []reducer.Fact{
		coexistRole("a"), coexistRole("b"), coexistRole("c"),
		coexistTrust("b", "a"), coexistTrust("c", "b"),
	}
	gen2 := append(append([]reducer.Fact{}, gen1...), coexistTrust("c", "a"))
	a, c := coexistUID("a"), coexistUID("c")
	for _, packFirst := range []bool{true, false} {
		g := newLiveGraph(t, []string{a, coexistUID("b"), c})
		host := g.host(t)
		runPack(t, g.w, "gen-1", gen1)
		runGeneration(t, host, "gen-1", 1, gen1)
		if got := g.byWriter(t, a, c); got[pilotSource] != 1 || len(got) != 1 {
			t.Fatalf("packFirst=%v: after gen-1 a>c = %v, want the plugin chain alone", packFirst, got)
		}
		if packFirst {
			runPack(t, g.w, "gen-2", gen2)
			if got := g.byWriter(t, a, c); got[pilotSource] != 1 || got[packWriterKey] != 1 || len(got) != 2 {
				t.Fatalf("pack gen-2 on a>c = %v, want both writers' relationships", got)
			}
			runGeneration(t, host, "gen-2", 1, gen2)
		} else {
			runGeneration(t, host, "gen-2", 1, gen2)
			if got := g.byWriter(t, a, c); len(got) != 0 {
				t.Fatalf("plugin gen-2 on a>c = %v, want its chain retracted and no pack edge yet", got)
			}
			runPack(t, g.w, "gen-2", gen2)
		}
		if got := g.byWriter(t, a, c); got[packWriterKey] != 1 || len(got) != 1 {
			t.Fatalf("packFirst=%v: after gen-2 a>c = %v, want only the pack's one-hop edge", packFirst, got)
		}
	}
}

// TestLiveNeo4jPackUpgradesLegacyUnkeyedEdge covers an upgrade: a graph
// written before the pack keyed CAN_ASSUME holds unkeyed pack edges, with and
// without rule_pack. One pack run must leave exactly one keyed edge per pair,
// not the legacy edge plus a new one, and must not touch another writer's
// CAN_ASSUME edges.
//
// It runs both retract paths production can take. "prior generation" retracts
// as any later generation does. "first generation attempt 1" wires a
// PriorGenerationCheck that reports no older generation, which is the path
// where Handler.shouldSkipRetract used to skip the retract; the keyed MERGE
// then missed the unkeyed legacy edge and left two CAN_ASSUME edges per pair.
func TestLiveNeo4jPackUpgradesLegacyUnkeyedEdge(t *testing.T) {
	facts := []reducer.Fact{
		coexistRole("a"), coexistRole("b"), coexistRole("c"),
		coexistTrust("b", "a"), coexistTrust("c", "a"),
	}
	a, b, c := coexistUID("a"), coexistUID("b"), coexistUID("c")
	for _, tc := range []struct {
		name  string
		prior reducercontract.PriorGenerationCheck
	}{
		{"prior generation", func(context.Context, string, string) (bool, error) { return true, nil }},
		{"first generation attempt 1", func(context.Context, string, string) (bool, error) { return false, nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newLiveGraph(t, []string{a, b, c})
			g.bolt.run(t, `MATCH (a:CloudResource {uid: $a}), (b:CloudResource {uid: $b}), (c:CloudResource {uid: $c})
CREATE (a)-[:CAN_ASSUME {scope_id: $scope, evidence_source: $src, rule_pack: 'iam_can_assume', principal_kind: 'role'}]->(b)
CREATE (a)-[:CAN_ASSUME {scope_id: $scope, evidence_source: $src, principal_kind: 'role'}]->(c)
CREATE (a)-[:CAN_ASSUME {scope_id: $scope, evidence_source: $foreign, principal_kind: 'role'}]->(b)
CREATE (a)-[:CAN_ASSUME {scope_id: $scope, evidence_source: $foreign, writer_key: 'foreign', principal_kind: 'role'}]->(c)`,
				map[string]any{"a": a, "b": b, "c": c, "scope": pilotScopeID, "src": packEvidenceSource, "foreign": foreignEvidenceSource})

			runPackWithPrior(t, g.w, "gen-1", facts, tc.prior)
			for name, dst := range map[string]string{"legacy with rule_pack": b, "legacy without rule_pack": c} {
				got := g.byOwner(t, a, dst, packEvidenceSource)
				if got[packWriterKey] != 1 || len(got) != 1 {
					t.Fatalf("%s: after one pack run pack-owned a>%s = %v, want exactly one keyed %q edge and no unkeyed edge",
						name, dst, got, packWriterKey)
				}
			}
			if got := g.byOwner(t, a, b, foreignEvidenceSource); got[""] != 1 || len(got) != 1 {
				t.Fatalf("foreign unkeyed a>b = %v, want it untouched", got)
			}
			if got := g.byOwner(t, a, c, foreignEvidenceSource); got["foreign"] != 1 || len(got) != 1 {
				t.Fatalf("foreign keyed a>c = %v, want it untouched", got)
			}
		})
	}
}

// foreignEvidenceSource owns CAN_ASSUME edges the pack must never retract.
const foreignEvidenceSource = "reducer/foreign-can-assume"

// byOwner counts CAN_ASSUME src>dst edges owned by evidenceSource, keyed by
// writer_key ("" for an unkeyed edge).
func (g *liveGraph) byOwner(t *testing.T, src, dst, evidenceSource string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, e := range g.edges(t) {
		if e.Source == src && e.Target == dst && e.Props["evidence_source"] == evidenceSource {
			key, _ := e.Props["writer_key"].(string)
			out[key]++
		}
	}
	return out
}
