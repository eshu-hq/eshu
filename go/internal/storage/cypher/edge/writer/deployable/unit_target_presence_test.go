// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployable_test

import (
	"context"
	"strings"
	"testing"

	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type targetMissProbeExecutor struct {
	executeCalls    int
	probeCalls      int
	probeStmts      []sourcecypher.Statement
	probeAllPresent bool
	probeErr        error
}

func (e *targetMissProbeExecutor) Execute(_ context.Context, _ sourcecypher.Statement) error {
	e.executeCalls++
	return nil
}

func (e *targetMissProbeExecutor) ExecuteProbe(_ context.Context, stmt sourcecypher.Statement) (bool, error) {
	e.probeCalls++
	e.probeStmts = append(e.probeStmts, stmt)
	if e.probeErr != nil {
		return false, e.probeErr
	}
	return e.probeAllPresent, nil
}

func validDeployableUnitRow() sharedintent.Row {
	return sharedintent.Row{
		IntentID:     "i-du-1",
		RepositoryID: "repo-app",
		GenerationID: "gen-1",
		Payload: map[string]any{
			"repo_id":             "repo-app",
			"deployment_repo_id":  "repo-deploy",
			"deployable_unit_key": "du-1",
			"correlation_key":     "corr-1",
			"confidence":          0.9,
			"reason":              "test",
		},
	}
}

// TestEdgeWriterWriteEdgesDeployableUnitAbsentTargetFailsClosed is the #6184
// shard-3 regression: a CORRELATES_DEPLOYABLE_UNIT batch whose deployment
// Repository node is absent from the graph must fail retryably instead of
// completing with a silent zero-edge write. The template MATCHes both
// endpoint Repositories; the deployment node is committed by another scope's
// materialization with no happens-before against this batch, so a drain that
// reaches the write first binds nothing, the worker completes the intent,
// and the edge is lost with no error and no dead letter — while the write
// path counts the row written.
func TestEdgeWriterWriteEdgesDeployableUnitAbsentTargetFailsClosed(t *testing.T) {
	t.Parallel()

	executor := &targetMissProbeExecutor{probeAllPresent: false}
	writer := edgewriter.NewEdgeWriter(executor, 0)

	_, err := writer.WriteEdges(
		context.Background(), reducercontract.DomainDeployableUnitEdges,
		[]sharedintent.Row{validDeployableUnitRow()},
		"reducer/deployable-unit-correlation",
	)
	if err == nil {
		t.Fatal("WriteEdges() with an absent deployment repo target succeeded silently, want a retryable error so the batch re-runs after materialization commits the target")
	}
	if !reducer.IsRetryable(err) {
		t.Fatalf("WriteEdges() error = %v, want a retryable error so the rows stay queued", err)
	}
	if executor.executeCalls != 0 {
		t.Fatalf("executor writes = %d, want 0: no edge statement may run when a batch target is absent", executor.executeCalls)
	}
	if executor.probeCalls == 0 {
		t.Fatal("target existence probe was never consulted")
	}
}

// TestEdgeWriterDeployableUnitProbeAnchorsBothRepos pins the probe shape the
// guard relies on: the miss-detection probes must anchor both MATCH endpoints
// of the deployable-unit template (source AND deployment repo), stay
// read-only, and carry exactly this batch's targets — one single-clause
// statement per endpoint (#8315: the old two-anchor statement answered
// present on NornicDB with the target absent).
func TestEdgeWriterDeployableUnitProbeAnchorsBothRepos(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{{
		"repo_id":            "repo-app",
		"deployment_repo_id": "repo-deploy",
	}}
	probes, ok := edgewriter.BuildTargetPresenceProbes(reducercontract.DomainDeployableUnitEdges, rows)
	if !ok {
		t.Fatal("buildTargetPresenceProbes(deployable_unit_edges) = false, want one probe per Repository endpoint")
	}
	if len(probes) != 2 {
		t.Fatalf("probe statements = %d, want 2 (source and deployment repo)", len(probes))
	}
	for _, probe := range probes {
		for _, want := range []string{"MATCH (:Repository {id: $", "RETURN 1 LIMIT 1"} {
			if !strings.Contains(probe.Cypher, want) {
				t.Fatalf("probe cypher missing %q:\n%s", want, probe.Cypher)
			}
		}
		if got := strings.Count(probe.Cypher, "MATCH "); got != 1 {
			t.Fatalf("probe has %d MATCH clauses, want exactly 1 (single-pattern #8315):\n%s", got, probe.Cypher)
		}
		for _, forbidden := range []string{"MERGE", "CREATE", "DELETE", "SET ", "OPTIONAL", "WITH", "WHERE", "COUNT", "UNWIND"} {
			if strings.Contains(probe.Cypher, forbidden) {
				t.Fatalf("probe cypher must be anchored MATCHes only, found %q:\n%s", forbidden, probe.Cypher)
			}
		}
	}
	found := map[string]bool{}
	for _, probe := range probes {
		for _, v := range probe.Parameters {
			if s, ok := v.(string); ok {
				found[s] = true
			}
		}
	}
	for _, want := range []string{"repo-app", "repo-deploy"} {
		if !found[want] {
			t.Fatalf("probe parameters missing target %q: %v", want, probes)
		}
	}
}

// distinctDeployableUnitRows builds n DU rows with a shared source repo and
// pairwise-distinct deployment repos: source dedup collapses the source side
// to one probe while each deployment repo adds one probe statement.
func distinctDeployableUnitRows(n int) []sharedintent.Row {
	rows := make([]sharedintent.Row, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, sharedintent.Row{
			IntentID:     "i-du-chunk",
			RepositoryID: "repo-src",
			GenerationID: "gen-1",
			Payload: map[string]any{
				"repo_id":             "repo-src",
				"deployment_repo_id":  "repo-deploy-chunk",
				"deployable_unit_key": "du-chunk",
				"correlation_key":     "corr-chunk",
				"confidence":          0.9,
				"reason":              "test",
			},
		})
		// Vary the deployment repo per row; the source repo stays shared
		// (one probe after dedup) while each deployment repo adds one
		// single-pattern probe statement.
		rows[i].Payload["deployment_repo_id"] = "repo-deploy-" + string(rune('a'+i))
	}
	return rows
}

// TestEdgeWriterDeployableUnitProbeChunksPerWriteBatch pins the #6730 owner
// finding: the existence probes for a chunk must cover at most one write
// batch worth of rows, so a 10k-row drain cannot build an unbounded probe
// set the backend never proved. With BatchSize 2 and 3 distinct-target rows,
// the guard must probe per chunk (3 + 2 single-pattern statements) instead
// of once.
func TestEdgeWriterDeployableUnitProbeChunksPerWriteBatch(t *testing.T) {
	t.Parallel()

	executor := &targetMissProbeExecutor{probeAllPresent: true}
	writer := edgewriter.NewEdgeWriter(executor, 2)

	rows := distinctDeployableUnitRows(3)
	if _, err := writer.WriteEdges(
		context.Background(), reducercontract.DomainDeployableUnitEdges,
		rows,
		"reducer/deployable-unit-correlation",
	); err != nil {
		t.Fatalf("WriteEdges() with all targets present error = %v", err)
	}
	if executor.probeCalls != 5 {
		t.Fatalf("probe calls = %d, want 5 (chunk 1: shared source + 2 targets, chunk 2: shared source + 1 target)", executor.probeCalls)
	}
	for i, stmt := range executor.probeStmts {
		if got := strings.Count(stmt.Cypher, "MATCH "); got != 1 {
			t.Fatalf("probe %d has %d MATCH clauses, want exactly 1 (single-pattern #8315)", i, got)
		}
	}
}
