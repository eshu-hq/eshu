// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// The markers name one dead-code statement each, in the order the scan runs
// them: the candidate read (content_reader_dead_code_candidates.go,
// DeadCodeCandidateRows), the downgraded-verdict read
// (content_reader_dead_code.go, DowngradedCodeRootKinds), and the two
// incoming-edge reads (content_reader_dead_code_candidates.go,
// DeadCodeIncomingEntityIDs: the active-run bound statement, then the
// all-generations fallback it falls through to on its NULL sentinel row).
const (
	deadCodeCandidateMarker = "ORDER BY repo_id, relative_path, entity_name, entity_id"
	deadCodeVerdictMarker   = "FROM code_root_verdicts AS verdict"
	deadCodeBoundMarker     = "WITH active_run AS MATERIALIZED"
	deadCodeIntentsMarker   = "FROM shared_projection_intents"
)

// deadCodeRootRecorder seeds the one candidate row the dead-code scan needs
// before any downstream read runs, and the bound statement's NULL sentinel
// row, so the legacy incoming read walks both of its statements. The
// candidate row is the DeadCodeCandidateRows scan shape (entity, name, type,
// repository, path, language, lines, metadata); the sentinel is the
// (NULL, NULL) row the bound statement itself returns when the active run
// cannot prove its edge set complete. Every other statement answers as an
// empty database does.
func deadCodeRootRecorder() *audit.Recorder {
	recorder := &audit.Recorder{}
	recorder.Rows = canned(
		cannedRead{deadCodeCandidateMarker, row(
			"entity:dead", "deadFn", "Function", "repository:r", "a.go", "go", 1, 5, []byte(`{}`),
		)},
		cannedRead{deadCodeBoundMarker, row(sql.NullString{}, sql.NullString{})},
	)
	return recorder
}

// TestDeadCodeSeededProbeReachesTheVerdictAndIntentReads pins the seeded
// probe: with an empty recorder the candidate scan yields no candidates, so
// the downgraded-root and incoming-edge reads never run and the registered
// dead-code probes cannot see them. The seeded candidate walks the route
// into all three statements. If this pin fails, the declaration test below
// would pass vacuously.
func TestDeadCodeSeededProbeReachesTheVerdictAndIntentReads(t *testing.T) {
	recorder := deadCodeRootRecorder()
	serve(context.Background(), wiredCodeHandler(recorder, &audit.GraphRecorder{}, ""),
		"/api/v0/code/dead-code", `{"repo_id":"repository:r","limit":5}`)

	var verdicts, bound, unbound bool
	for _, statement := range recorder.Statements() {
		switch {
		case strings.Contains(statement.SQL, deadCodeVerdictMarker):
			verdicts = true
		case strings.Contains(statement.SQL, deadCodeBoundMarker):
			bound = true
		case strings.Contains(statement.SQL, deadCodeIntentsMarker):
			unbound = true
		}
	}
	if !verdicts {
		t.Error("the seeded probe never ran the code_root_verdicts read (DowngradedCodeRootKinds)")
	}
	if !bound {
		t.Error("the seeded probe never ran the bound shared_projection_intents read (DeadCodeIncomingEntityIDs)")
	}
	if !unbound {
		t.Error("the seeded probe never fell through to the unbound shared_projection_intents read")
	}
}

// TestDeadCodeVerdictAndIntentStoresAreDeclared is the RED/GREEN pair for
// read_table:code_root_verdicts and read_table:shared_projection_intents on
// code_quality.dead_code. DowngradedCodeRootKinds projects verdict rows into
// the root policy, and DeadCodeIncomingEntityIDs projects intent payload
// columns (callee, target and parent entity ids, resolution method) into the
// incoming-edge verdict, so both tables answer the capability and the matrix
// must name them: the audit fails while the declaration omits either token
// and passes once it names both.
//
// The bound statement also touches shared_projection_acceptance and
// fact_work_items, but only as run-completeness gates (which acceptance run
// is active, whether its materialization work succeeded); no column of
// either reaches the response, the same gating shape the census lists as
// supporting for the consumer-coverage probe in codequery/deadcode. They
// stay out of the declaration, so this test confines the remaining
// undeclared set to a subset of those two gates: a new answering read on
// this route fails here until it is declared or dispositioned.
func TestDeadCodeVerdictAndIntentStoresAreDeclared(t *testing.T) {
	const capability = "code_quality.dead_code"
	recorder := deadCodeRootRecorder()
	graph := &audit.GraphRecorder{}
	serve(context.Background(), wiredCodeHandler(recorder, graph, ""),
		"/api/v0/code/dead-code", `{"repo_id":"repository:r","limit":5}`)

	used := audit.Union(
		audit.Classify(recorder.Statements()...),
		audit.ClassifyGraph(graph.Reads()...),
	)
	for _, token := range []string{
		audit.ReadTablePrefix + "code_root_verdicts",
		audit.ReadTablePrefix + "shared_projection_intents",
	} {
		if _, ok := used.Stores[token]; !ok {
			t.Fatalf("the seeded probe does not read %s; reached stores: %v", token, used.Stores)
		}
	}
	undeclared := audit.UndeclaredFor(capability, declaredStores(t)[capability], used)
	gates := map[string]bool{
		audit.ReadTablePrefix + "fact_work_items":              true,
		audit.ReadTablePrefix + "shared_projection_acceptance": true,
	}
	for _, violation := range undeclared {
		if !gates[violation.Store] {
			t.Errorf("%s reads %s but declares %v", capability, violation, declaredStores(t)[capability])
		}
	}
}
