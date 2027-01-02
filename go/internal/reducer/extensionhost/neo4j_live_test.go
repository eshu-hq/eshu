// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package extensionhost

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

const (
	liveForeignSource = "other/writer"
	liveForeignPack   = "other.pack"
	livePluginSource  = "reducer/plugin/" + testProducer
)

// liveBolt is a minimal Bolt executor plus read helper for the live proof.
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
		t.Fatalf("ESHU_CYPHER_BOLT_DSN or ESHU_NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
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

func (b *liveBolt) run(ctx context.Context, t *testing.T, cypher string, params map[string]any) []map[string]any {
	t.Helper()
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

// liveGraph scopes one test to a unique id prefix and removes every node it
// created on entry and exit.
type liveGraph struct {
	bolt   *liveBolt
	prefix string
}

func newLiveGraph(t *testing.T, name string) *liveGraph {
	t.Helper()
	g := &liveGraph{bolt: openLiveBolt(t), prefix: fmt.Sprintf("extlive-%s-%d-", name, time.Now().UnixNano())}
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = g.bolt.Execute(ctx, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     `MATCH (n:Workload) WHERE n.id STARTS WITH $prefix DETACH DELETE n`,
			Parameters: map[string]any{"prefix": g.prefix},
		})
	}
	cleanup()
	t.Cleanup(cleanup)
	return g
}

func (g *liveGraph) id(name string) string { return g.prefix + name }

func (g *liveGraph) seedForeignNode(ctx context.Context, t *testing.T, name string) {
	t.Helper()
	g.bolt.run(ctx, t, `CREATE (n:Workload {id: $id, tier: 'foreign-tier', scope_id: 'other-scope', evidence_source: $src, rule_pack: $pack})`,
		map[string]any{"id": g.id(name), "src": liveForeignSource, "pack": liveForeignPack})
}

func (g *liveGraph) seedForeignEdge(ctx context.Context, t *testing.T, from, to string) {
	t.Helper()
	g.bolt.run(ctx, t, `MATCH (a:Workload {id: $a}), (b:Workload {id: $b})
CREATE (a)-[:DEPENDS_ON {marker: 'foreign-edge', scope_id: 'other-scope', evidence_source: $src, rule_pack: $pack}]->(b)`,
		map[string]any{"a": g.id(from), "b": g.id(to), "src": liveForeignSource, "pack": liveForeignPack})
}

func (g *liveGraph) nodeProps(ctx context.Context, t *testing.T, name string) map[string]any {
	t.Helper()
	rows := g.bolt.run(ctx, t, `MATCH (n:Workload {id: $id}) RETURN properties(n) AS p`, map[string]any{"id": g.id(name)})
	if len(rows) > 1 {
		t.Fatalf("node %s exists %d times, want at most 1", name, len(rows))
	}
	if len(rows) == 0 {
		return nil
	}
	return rows[0]["p"].(map[string]any)
}

// edgeProps returns the property map of every DEPENDS_ON edge from -> to.
func (g *liveGraph) edgeProps(ctx context.Context, t *testing.T, from, to string) []map[string]any {
	t.Helper()
	rows := g.bolt.run(ctx, t, `MATCH (:Workload {id: $a})-[r:DEPENDS_ON]->(:Workload {id: $b}) RETURN properties(r) AS p`,
		map[string]any{"a": g.id(from), "b": g.id(to)})
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row["p"].(map[string]any))
	}
	return out
}

func (g *liveGraph) counts(ctx context.Context, t *testing.T, scope string) (nodes, edges int64) {
	t.Helper()
	n := g.bolt.run(ctx, t, `MATCH (n:Workload) WHERE n.id STARTS WITH $prefix AND n.scope_id = $scope RETURN count(n) AS c`,
		map[string]any{"prefix": g.prefix, "scope": scope})
	e := g.bolt.run(ctx, t, `MATCH (a:Workload)-[r:DEPENDS_ON]->(:Workload) WHERE a.id STARTS WITH $prefix AND r.scope_id = $scope RETURN count(r) AS c`,
		map[string]any{"prefix": g.prefix, "scope": scope})
	return n[0]["c"].(int64), e[0]["c"].(int64)
}

// liveHost wires a real Host to the real generic writers on live Neo4j. The
// plugin is a real subprocess that emits spec.
func liveHost(t *testing.T, bolt *liveBolt, spec helperSpec) *Host {
	t.Helper()
	s := hostManifest()
	host, err := NewHost(Config{
		Manifest: testManifest(testProducer, s.labels, s.edges, s.findings), Runner: helperRunner(t, "emit", spec), Grants: allGrants(),
		Nodes: generic.NewGenericNodeWriter(bolt, 0), Edges: generic.NewGenericEdgeWriter(bolt, 0),
		Clock: clock.NowFunc(func() time.Time { return testNow }), MaxExecutionDuration: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	return host
}

func liveRun(ctx context.Context, t *testing.T, host *Host, scope string) {
	t.Helper()
	in := testInput()
	in.Claim.Scope.ID = scope
	res, err := host.Run(ctx, in)
	if err != nil {
		t.Fatalf("host.Run(scope=%s): %v", scope, err)
	}
	if res.State != reducer.StateComplete {
		t.Fatalf("host.Run(scope=%s) state = %v", scope, res.State)
	}
}

func liveNode(key, id string) reducer.NodeIntent        { return workloadNode(key, id) }
func liveRetractNode(key, id string) reducer.NodeIntent { return workloadRetract(key, id) }

// splitByOwner separates relationship property maps into the foreign
// writer's and the plugin's.
func splitByOwner(edges []map[string]any) (foreign, plugin []map[string]any) {
	for _, e := range edges {
		switch e["evidence_source"] {
		case liveForeignSource:
			foreign = append(foreign, e)
		case livePluginSource:
			plugin = append(plugin, e)
		}
	}
	return foreign, plugin
}

func requireNode(t *testing.T, label string, props map[string]any, wantSource, wantTier string) {
	t.Helper()
	if props == nil {
		t.Fatalf("%s: node is missing", label)
	}
	if props["evidence_source"] != wantSource || props["tier"] != wantTier {
		t.Fatalf("%s: evidence_source=%v tier=%v, want %s / %s (props %v)", label, props["evidence_source"], props["tier"], wantSource, wantTier, props)
	}
}

// TestLiveNeo4jExtensionHostForeignOwnershipAndExactEdgeRetract proves, against
// a real Neo4j, that plugin writes and retracts never overwrite, re-own, or
// delete what another writer owns (a plugin edge on a foreign-owned pair is a
// separate relationship keyed on writer_key), that retracting one plugin edge leaves its
// plugin-owned sibling alone, and that OrphanOnly node retract keeps a node that
// still has an incident relationship.
func TestLiveNeo4jExtensionHostForeignOwnershipAndExactEdgeRetract(t *testing.T) {
	g := newLiveGraph(t, "own")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	scope := g.id("scope")
	c, d, e, ff, fx, fo := g.id("c"), g.id("d"), g.id("e"), g.id("ff"), g.id("fx"), g.id("fo")

	// Foreign writer state: a node the plugin will try to upsert, a node it
	// will try to retract, an edge it will try to upsert over, and a foreign
	// target node.
	g.seedForeignNode(ctx, t, "fx")
	g.seedForeignNode(ctx, t, "ff")
	g.seedForeignNode(ctx, t, "fo")
	g.seedForeignEdge(ctx, t, "fx", "ff")

	// Claim 1: upsert plugin nodes c, d, e and the foreign-owned fx; upsert edges
	// c->d, c->e, and fx->ff (already foreign-owned).
	liveRun(ctx, t, liveHost(t, g.bolt, helperSpec{
		Nodes: []reducer.NodeIntent{liveNode("n1", c), liveNode("n2", d), liveNode("n3", e), liveNode("n4", fx)},
		Edges: []reducer.EdgeIntent{dependsEdge("e1", c, d), dependsEdge("e2", c, e), dependsEdge("e3", fx, ff)},
	}), scope)

	requireNode(t, "foreign node fx after plugin upsert", g.nodeProps(ctx, t, "fx"), liveForeignSource, "foreign-tier")
	requireNode(t, "plugin node c", g.nodeProps(ctx, t, "c"), livePluginSource, "gold")
	// The plugin upsert MERGEs on its own writer_key, so it adds a separate
	// relationship beside the unkeyed foreign edge and never touches it.
	fxff := g.edgeProps(ctx, t, "fx", "ff")
	foreign, plugin := splitByOwner(fxff)
	if len(foreign) != 1 || foreign[0]["marker"] != "foreign-edge" || foreign[0]["rule_pack"] != liveForeignPack ||
		foreign[0]["scope_id"] != "other-scope" || foreign[0]["writer_key"] != nil {
		t.Fatalf("foreign edge fx->ff was overwritten or re-owned by a plugin upsert: %v", fxff)
	}
	if len(plugin) != 1 || plugin[0]["writer_key"] != livePluginSource || plugin[0]["marker"] != nil {
		t.Fatalf("plugin edge fx->ff = %v, want one keyed plugin relationship beside the foreign one", fxff)
	}
	for _, to := range []string{"d", "e"} {
		got := g.edgeProps(ctx, t, "c", to)
		if len(got) != 1 || got[0]["evidence_source"] != livePluginSource || got[0]["rule_pack"] != testProducer ||
			got[0]["writer_key"] != livePluginSource {
			t.Fatalf("plugin edge c->%s = %v, want one plugin-owned edge", to, got)
		}
	}
	// A foreign edge from c to a foreign target, created after the plugin wrote c.
	g.seedForeignEdge(ctx, t, "c", "ff")

	// Claim 2: retract c->d, retract the foreign edge fx->ff, and retract nodes
	// d (orphaned after the edge goes), e (still has c->e), fx and fo (foreign).
	liveRun(ctx, t, liveHost(t, g.bolt, helperSpec{
		Nodes: []reducer.NodeIntent{liveRetractNode("r1", d), liveRetractNode("r2", e), liveRetractNode("r3", fx), liveRetractNode("r4", fo)},
		Edges: []reducer.EdgeIntent{dependsRetract("r5", c, d), dependsRetract("r6", fx, ff)},
	}), scope)

	if got := g.edgeProps(ctx, t, "c", "d"); len(got) != 0 {
		t.Fatalf("retracted plugin edge c->d still exists: %v", got)
	}
	if got := g.edgeProps(ctx, t, "c", "e"); len(got) != 1 || got[0]["evidence_source"] != livePluginSource {
		t.Fatalf("sibling plugin edge c->e was lost by retracting c->d: %v", got)
	}
	if got := g.edgeProps(ctx, t, "c", "ff"); len(got) != 1 || got[0]["marker"] != "foreign-edge" || got[0]["evidence_source"] != liveForeignSource {
		t.Fatalf("foreign sibling edge c->ff was touched by a plugin retract: %v", got)
	}
	if got := g.edgeProps(ctx, t, "fx", "ff"); len(got) != 1 || got[0]["marker"] != "foreign-edge" || got[0]["evidence_source"] != liveForeignSource {
		t.Fatalf("plugin retract of fx->ff must delete only its own relationship, leaving the foreign one: %v", got)
	}
	if g.nodeProps(ctx, t, "d") != nil {
		t.Fatal("orphaned plugin node d was not removed by an OrphanOnly retract")
	}
	requireNode(t, "plugin node e with an incident edge", g.nodeProps(ctx, t, "e"), livePluginSource, "gold")
	requireNode(t, "foreign node fx after plugin retract", g.nodeProps(ctx, t, "fx"), liveForeignSource, "foreign-tier")
	requireNode(t, "foreign orphan node fo after plugin retract", g.nodeProps(ctx, t, "fo"), liveForeignSource, "foreign-tier")
	requireNode(t, "foreign node ff", g.nodeProps(ctx, t, "ff"), liveForeignSource, "foreign-tier")
}

// TestLiveNeo4jExtensionHostReplayIsIdempotent runs one claim twice and requires
// identical graph state: same counts, no duplicate edge, no property drift.
func TestLiveNeo4jExtensionHostReplayIsIdempotent(t *testing.T) {
	g := newLiveGraph(t, "replay")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	scope := g.id("scope")
	a, b, c := g.id("a"), g.id("b"), g.id("c")
	spec := helperSpec{
		Nodes: []reducer.NodeIntent{liveNode("n1", a), liveNode("n2", b), liveNode("n3", c)},
		Edges: []reducer.EdgeIntent{dependsEdge("e1", a, b), dependsEdge("e2", a, c)},
	}
	snapshot := func() (map[string]map[string]any, map[string][]map[string]any) {
		nodes := map[string]map[string]any{}
		for _, n := range []string{"a", "b", "c"} {
			nodes[n] = g.nodeProps(ctx, t, n)
		}
		edges := map[string][]map[string]any{}
		for _, to := range []string{"b", "c"} {
			edges[to] = g.edgeProps(ctx, t, "a", to)
		}
		return nodes, edges
	}

	liveRun(ctx, t, liveHost(t, g.bolt, spec), scope)
	firstNodes, firstEdges := snapshot()
	n1, e1 := g.counts(ctx, t, scope)
	liveRun(ctx, t, liveHost(t, g.bolt, spec), scope)
	secondNodes, secondEdges := snapshot()
	n2, e2 := g.counts(ctx, t, scope)

	if n1 != 3 || e1 != 2 || n2 != n1 || e2 != e1 {
		t.Fatalf("counts first=(%d nodes, %d edges) second=(%d, %d), want (3, 2) both times", n1, e1, n2, e2)
	}
	for to, edges := range secondEdges {
		if len(edges) != 1 {
			t.Fatalf("edge a->%s exists %d times after replay, want 1", to, len(edges))
		}
	}
	if !reflect.DeepEqual(firstNodes, secondNodes) || !reflect.DeepEqual(firstEdges, secondEdges) {
		t.Fatalf("replay changed graph properties:\nfirst  %v %v\nsecond %v %v", firstNodes, firstEdges, secondNodes, secondEdges)
	}
}

// TestLiveNeo4jExtensionHostDisjointScopesRunConcurrently runs plugin claims on
// disjoint scopes at once (and each twice) and requires every scope to hold
// exactly its own nodes and edges. Run with -race.
func TestLiveNeo4jExtensionHostDisjointScopesRunConcurrently(t *testing.T) {
	g := newLiveGraph(t, "conc")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	const scopes = 6
	type job struct {
		scope string
		host  *Host
	}
	jobs := make([]job, scopes)
	for i := range jobs {
		prefix := fmt.Sprintf("s%d-", i)
		jobs[i] = job{scope: g.id(fmt.Sprintf("scope%d", i)), host: liveHost(t, g.bolt, helperSpec{
			Nodes: []reducer.NodeIntent{liveNode("n1", g.id(prefix+"a")), liveNode("n2", g.id(prefix+"b")), liveNode("n3", g.id(prefix+"c"))},
			Edges: []reducer.EdgeIntent{dependsEdge("e1", g.id(prefix+"a"), g.id(prefix+"b")), dependsEdge("e2", g.id(prefix+"a"), g.id(prefix+"c"))},
		})}
	}
	var wg sync.WaitGroup
	errs := make(chan error, scopes*2)
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for pass := 0; pass < 2; pass++ {
				in := testInput()
				in.Claim.Scope.ID = j.scope
				if _, err := j.host.Run(ctx, in); err != nil {
					errs <- fmt.Errorf("scope %s pass %d: %w", j.scope, pass, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for _, j := range jobs {
		if n, e := g.counts(ctx, t, j.scope); n != 3 || e != 2 {
			t.Errorf("scope %s holds %d nodes and %d edges, want 3 and 2", j.scope, n, e)
		}
	}
}
