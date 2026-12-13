// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package supplychain

import (
	"context"
	"fmt"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// ExecuteCountedWrite mirrors the production Bolt seam
// (cmd/reducer RunCypherCountedWrite): it reads exactly one
// MatchedCountColumn row and reports the statement's counters, so every live
// proof exercises the writer's counted fence-rejection path.
func (e *liveExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return 0, err
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return 0, err
	}
	if len(records) != 1 {
		return 0, fmt.Errorf("counted write returned %d rows, want 1", len(records))
	}
	value, ok := records[0].Get(sourcecypher.MatchedCountColumn)
	if !ok {
		return 0, fmt.Errorf("counted write did not return %q", sourcecypher.MatchedCountColumn)
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		return 0, err
	}
	c := summary.Counters()
	sourcecypher.WriteCountsCollectorFromContext(ctx).Add(sourcecypher.WriteCountEntry{
		Cypher: stmt.Cypher, Parameters: stmt.Parameters,
		Counters: sourcecypher.WriteCounters{
			NodesCreated: int64(c.NodesCreated()), NodesDeleted: int64(c.NodesDeleted()),
			RelationshipsCreated: int64(c.RelationshipsCreated()), RelationshipsDeleted: int64(c.RelationshipsDeleted()),
			PropertiesSet: int64(c.PropertiesSet()),
		},
	})
	return value.(int64), nil
}

// The #12769 generation-aware fence proofs against Neo4j. The fencing token
// is a per-work-item lease token that restarts at 1 every generation, so an
// older generation that retried once (token 2) must never freeze a newer
// generation that succeeded on its first lease (token 1).

var (
	liveGenT  = time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	liveGenT1 = liveGenT.Add(time.Hour)
)

func (f liveFixture) alertWrite(gen string, token int64, observed time.Time, severity string, edges ...graphmodel.Edge) graphmodel.Write {
	return graphmodel.Write{Family: graphmodel.FamilySecurityAlert, ScopeID: "scope-" + f.suffix, GenerationID: gen, Nodes: []graphmodel.Node{{
		Label: graphmodel.LabelSecurityAlert, ID: "alert-" + f.suffix, Fence: graphmodel.Fence{Token: token, ObservedAt: observed},
		Properties: map[string]any{"alert_kind": "dependency", "severity": severity}, Edges: edges,
	}}}
}

func (f liveFixture) alertDeletion(gen string, token int64, observed time.Time) graphmodel.Write {
	return graphmodel.Write{Family: graphmodel.FamilySecurityAlert, ScopeID: "scope-" + f.suffix, GenerationID: gen, Deletions: []graphmodel.Deletion{{
		Label: graphmodel.LabelSecurityAlert, ID: "alert-" + f.suffix, Fence: graphmodel.Fence{Token: token, ObservedAt: observed},
	}}}
}

func (f liveFixture) alertState(t *testing.T) (severity, generation string, edges int64) {
	t.Helper()
	rows := f.exec.read(t, `MATCH (a:SecurityAlert {id: $id}) OPTIONAL MATCH (a)-[e:FLAGS_REPOSITORY]->() RETURN a.severity AS s, a.generation_id AS g, count(e) AS c`,
		map[string]any{"id": "alert-" + f.suffix})
	if len(rows) != 1 {
		t.Fatalf("alert rows = %d, want 1", len(rows))
	}
	severity, _ = rows[0]["s"].(string)
	generation, _ = rows[0]["g"].(string)
	return severity, generation, rows[0]["c"].(int64)
}

func (f liveFixture) alertCount(t *testing.T) int64 {
	t.Helper()
	return f.count(t, `MATCH (a:SecurityAlert) WHERE a.id = 'alert-' + $s RETURN count(a) AS c`)
}

func (f liveFixture) flagsRepo() graphmodel.Edge {
	return graphmodel.Edge{Type: graphmodel.RelFlagsRepository, TargetLabel: graphmodel.AnchorRepository, TargetKey: f.repo}
}

// TestLiveSupplyChainNewerGenerationBeatsOlderRetriedToken is the
// cross-generation SecurityAlert freeze: gen-b (token 1, an hour newer) must
// update the node gen-a (token 2) wrote, retract gen-a's edges, and converge
// on replay.
func TestLiveSupplyChainNewerGenerationBeatsOlderRetriedToken(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	if _, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-a", 2, liveGenT, "high", f.flagsRepo())); err != nil {
		t.Fatalf("gen-a: %v", err)
	}
	genB := f.alertWrite("gen-b", 1, liveGenT1, "low")
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, genB); err != nil || got.FenceRejected != 0 || got.PropertiesSet == 0 {
		t.Fatalf("gen-b = %#v, %v, want an accepted update", got, err)
	}
	if severity, gen, edges := f.alertState(t); severity != "low" || gen != "gen-b" || edges != 0 {
		t.Fatalf("after gen-b token 1: severity=%q generation=%q edges=%d, want low, gen-b, 0 (gen-b must win)", severity, gen, edges)
	}
	replay, err := f.writer.WriteSecurityAlertGraph(ctx, genB)
	if err != nil || replay != (graphmodel.WriteStats{}) {
		t.Fatalf("gen-b replay = %#v, %v, want zero stats", replay, err)
	}

	// A first-lease gen-d tombstone deletes the node a retried gen-c wrote.
	if _, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-c", 3, liveGenT1.Add(time.Hour), "high")); err != nil {
		t.Fatalf("gen-c: %v", err)
	}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertDeletion("gen-d", 1, liveGenT1.Add(2*time.Hour))); err != nil || got.NodesDeleted != 1 || got.FenceRejected != 0 {
		t.Fatalf("gen-d tombstone = %#v, %v, want one node deleted", got, err)
	}
	if n := f.alertCount(t); n != 0 {
		t.Fatalf("alert nodes after gen-d tombstone = %d, want 0", n)
	}
}

// TestLiveSupplyChainOlderGenerationRetryNeverRegresses proves a late retry
// of the older gen-a (token 2) never overwrites, re-edges, or deletes the
// node newer gen-b (token 1) wrote.
func TestLiveSupplyChainOlderGenerationRetryNeverRegresses(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	if _, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-b", 1, liveGenT1, "low")); err != nil {
		t.Fatalf("gen-b: %v", err)
	}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-a", 2, liveGenT, "high", f.flagsRepo())); err != nil || got.FenceRejected != 1 || got.PropertiesSet != 0 || got.EdgesCreated != 0 {
		t.Fatalf("gen-a late retry = %#v, %v, want fence_rejected=1 and nothing written", got, err)
	}
	if severity, gen, edges := f.alertState(t); severity != "low" || gen != "gen-b" || edges != 0 {
		t.Fatalf("after gen-a late retry: severity=%q generation=%q edges=%d, want low, gen-b, 0", severity, gen, edges)
	}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertDeletion("gen-a", 2, liveGenT)); err != nil || got.FenceRejected != 1 || got.NodesDeleted != 0 {
		t.Fatalf("gen-a late tombstone = %#v, %v, want fence_rejected=1", got, err)
	}
	if n := f.alertCount(t); n != 1 {
		t.Fatalf("alert nodes after gen-a late tombstone = %d, want 1", n)
	}
}

// TestLiveSupplyChainSameGenerationLeaseOrder proves a generation's own
// retry (token 2) outranks its stale first lease (token 1) even when the
// stale lease observed a later clock reading.
func TestLiveSupplyChainSameGenerationLeaseOrder(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	if _, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-a", 2, liveGenT, "low")); err != nil {
		t.Fatalf("lease 2: %v", err)
	}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-a", 1, liveGenT.Add(5*time.Second), "high", f.flagsRepo())); err != nil || got.FenceRejected != 1 || got.PropertiesSet != 0 {
		t.Fatalf("stale lease 1 = %#v, %v, want fence_rejected=1", got, err)
	}
	if severity, _, edges := f.alertState(t); severity != "low" || edges != 0 {
		t.Fatalf("after stale lease 1: severity=%q edges=%d, want low and 0", severity, edges)
	}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertDeletion("gen-a", 1, liveGenT.Add(5*time.Second))); err != nil || got.FenceRejected != 1 {
		t.Fatalf("stale lease 1 tombstone = %#v, %v, want fence_rejected=1", got, err)
	}
	if n := f.alertCount(t); n != 1 {
		t.Fatalf("alert nodes after stale lease 1 tombstone = %d, want 1", n)
	}
}

// TestLiveSupplyChainSBOMAndCICDNewerGenerationWins covers the SBOM
// component retract and the CI/CD node update across generations.
func TestLiveSupplyChainSBOMAndCICDNewerGenerationWins(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	doc := func(gen string, token int64, observed time.Time, edges ...graphmodel.Edge) graphmodel.Write {
		all := append([]graphmodel.Edge{{Type: graphmodel.RelHasSBOM, TargetLabel: graphmodel.AnchorContainerImage, TargetKey: f.digestA}}, edges...)
		return graphmodel.Write{Family: graphmodel.FamilySBOMAttestation, ScopeID: "scope-" + f.suffix, GenerationID: gen, Nodes: []graphmodel.Node{{
			Label: graphmodel.LabelSBOMDocument, ID: "doc-" + f.suffix, ComponentsComplete: true,
			Fence:      graphmodel.Fence{Token: token, ObservedAt: observed},
			Properties: map[string]any{"subject_digest": f.digestA, "format": "cyclonedx"}, Edges: all,
		}}}
	}
	if _, err := f.writer.WriteSBOMAttestationGraph(ctx, doc("gen-a", 2, liveGenT, f.component(graphmodel.AnchorPackage, f.pkg, "", f.digestA))); err != nil {
		t.Fatalf("sbom gen-a: %v", err)
	}
	if n := f.count(t, countComponents); n != 1 {
		t.Fatalf("components after gen-a = %d, want 1", n)
	}
	if _, err := f.writer.WriteSBOMAttestationGraph(ctx, doc("gen-b", 1, liveGenT1)); err != nil {
		t.Fatalf("sbom gen-b: %v", err)
	}
	if n := f.count(t, countComponents); n != 0 {
		t.Fatalf("components after gen-b (token 1, lists none) = %d, want 0", n)
	}

	run := func(gen string, token int64, observed time.Time, status string) graphmodel.Write {
		return graphmodel.Write{Family: graphmodel.FamilyCICD, ScopeID: "scope-" + f.suffix, GenerationID: gen, Nodes: []graphmodel.Node{{
			Label: graphmodel.LabelCIRun, ID: "run-" + f.suffix, Fence: graphmodel.Fence{Token: token, ObservedAt: observed},
			Properties: map[string]any{"provider": "github_actions", "status": status},
		}}}
	}
	if _, err := f.writer.WriteCICDGraph(ctx, run("gen-a", 2, liveGenT, "in_progress")); err != nil {
		t.Fatalf("cicd gen-a: %v", err)
	}
	if _, err := f.writer.WriteCICDGraph(ctx, run("gen-b", 1, liveGenT1, "completed")); err != nil {
		t.Fatalf("cicd gen-b: %v", err)
	}
	rows := f.exec.read(t, `MATCH (r:CIRun {id: $id}) RETURN r.status AS s`, map[string]any{"id": "run-" + f.suffix})
	if len(rows) != 1 || rows[0]["s"] != "completed" {
		t.Fatalf("CIRun after gen-b = %v, want status completed", rows)
	}
}

// TestLiveSupplyChainCrossGenerationTieIsAntisymmetric proves two
// generations with the same (observed_at, fencing_token) never both win:
// the greater generation_id (gen-b) holds the node whichever generation
// writes first, and the lesser one's update and tombstone are fence-rejected.
func TestLiveSupplyChainCrossGenerationTieIsAntisymmetric(t *testing.T) {
	ctx := context.Background()
	f := openLive(t)
	if _, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-a", 1, liveGenT, "high", f.flagsRepo())); err != nil {
		t.Fatalf("gen-a: %v", err)
	}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-b", 1, liveGenT, "low")); err != nil || got.FenceRejected != 0 || got.PropertiesSet == 0 {
		t.Fatalf("gen-b over gen-a at a tie = %#v, %v, want an accepted update", got, err)
	}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, f.alertWrite("gen-a", 1, liveGenT, "high", f.flagsRepo())); err != nil || got.FenceRejected != 1 || got.PropertiesSet != 0 || got.EdgesCreated != 0 {
		t.Fatalf("gen-a replay over gen-b at a tie = %#v, %v, want fence_rejected=1", got, err)
	}
	if severity, gen, edges := f.alertState(t); severity != "low" || gen != "gen-b" || edges != 0 {
		t.Fatalf("after gen-a replay: severity=%q generation=%q edges=%d, want low, gen-b, 0", severity, gen, edges)
	}

	r := openLive(t)
	if _, err := r.writer.WriteSecurityAlertGraph(ctx, r.alertWrite("gen-b", 1, liveGenT, "low")); err != nil {
		t.Fatalf("reverse gen-b: %v", err)
	}
	if got, err := r.writer.WriteSecurityAlertGraph(ctx, r.alertWrite("gen-a", 1, liveGenT, "high", r.flagsRepo())); err != nil || got.FenceRejected != 1 || got.PropertiesSet != 0 {
		t.Fatalf("gen-a over gen-b at a tie = %#v, %v, want fence_rejected=1", got, err)
	}
	if got, err := r.writer.WriteSecurityAlertGraph(ctx, r.alertDeletion("gen-a", 1, liveGenT)); err != nil || got.FenceRejected != 1 || got.NodesDeleted != 0 {
		t.Fatalf("gen-a tombstone over gen-b at a tie = %#v, %v, want fence_rejected=1", got, err)
	}
	if severity, gen, _ := r.alertState(t); severity != "low" || gen != "gen-b" {
		t.Fatalf("reverse order: severity=%q generation=%q, want low, gen-b in either arrival order", severity, gen)
	}
}
