// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/e2e/corpus"
	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
	"github.com/eshu-hq/eshu/go/tools/internal/reporoot"
)

type fakeDrainQuerier struct {
	counts []gg.DrainCounts
	rows   []ResidualRow
	idx    int
}

func (f *fakeDrainQuerier) Counts(context.Context) (gg.DrainCounts, error) {
	if f.idx >= len(f.counts) {
		return f.counts[len(f.counts)-1], nil
	}
	c := f.counts[f.idx]
	f.idx++
	return c, nil
}

func (f *fakeDrainQuerier) ResidualBreakdown(context.Context) ([]ResidualRow, error) {
	return f.rows, nil
}

type fakeGraphCounter struct {
	nodes          map[string]int64
	edges          map[string]int64
	correlations   map[string]int64
	nodeProperties map[string][]string
	edgeProperties map[string][]string
	selfLoops      map[string]int64
}

func (f *fakeGraphCounter) CountNodes(_ context.Context, label string) (int64, error) {
	return f.nodes[label], nil
}

func (f *fakeGraphCounter) CountEdges(_ context.Context, rel string) (int64, error) {
	return f.edges[rel], nil
}

func (f *fakeGraphCounter) CountCorrelation(_ context.Context, from, rel, to string) (int64, error) {
	return f.correlations[from+"->"+rel+"->"+to], nil
}

func (f *fakeGraphCounter) CountCorrelationWithEvidence(_ context.Context, from, rel, to string, evidenceKinds []string) (int64, error) {
	return f.correlations[from+"->"+rel+"->"+to+"|"+strings.Join(evidenceKinds, ",")], nil
}

func (f *fakeGraphCounter) ListCorrelationEdgeProperty(_ context.Context, from, rel, to string, _ []string, prop string) ([]string, error) {
	return f.edgeProperties[from+"->"+rel+"->"+to+"."+prop], nil
}

func (f *fakeGraphCounter) ListNodeProperty(_ context.Context, label, prop string) ([]string, error) {
	return f.nodeProperties[label+"."+prop], nil
}

func (f *fakeGraphCounter) CountSelfLoopEdges(_ context.Context, label, rel, prop, val string) (int64, error) {
	return f.selfLoops[label+"."+prop+"="+val+"->"+rel], nil
}

type fakeCLIRunner struct {
	responses map[string][]byte
	errByKey  map[string]error
}

func (f *fakeCLIRunner) Run(_ context.Context, args []string) ([]byte, error) {
	key := strings.Join(args, " ")
	if err, ok := f.errByKey[key]; ok {
		return nil, err
	}
	return f.responses[key], nil
}

func TestMissingSnapshotFailsClosed(t *testing.T) {
	_, err := gg.LoadSnapshot(filepath.Join(t.TempDir(), "missing-snapshot.json"))
	if err == nil {
		t.Fatal("expected error loading missing snapshot")
	}
}

func TestCommittedExpectedSnapshotMatchesFixtureManifest(t *testing.T) {
	repoRoot, err := reporoot.Root()
	if err != nil {
		t.Fatalf("reporoot.Root: %v", err)
	}
	snapPath := filepath.Join(repoRoot, "testdata", "e2e", "expected-snapshot.json")
	snap, err := gg.LoadSnapshot(snapPath)
	if err != nil {
		t.Fatalf("LoadSnapshot(%s): %v", snapPath, err)
	}
	manifestPath := filepath.Join(repoRoot, "testdata", "e2e", "fixture-manifest.json")
	manifest, err := corpus.LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest(%s): %v", manifestPath, err)
	}

	if snap.CorpusID != "curated-e2e-integration" {
		t.Errorf("snap.CorpusID = %q, want curated-e2e-integration", snap.CorpusID)
	}
	if len(snap.Graph.NodeCounts) == 0 || len(snap.Graph.EdgeCounts) == 0 {
		t.Fatalf("expected non-empty graph count expectations, got nodes=%d edges=%d", len(snap.Graph.NodeCounts), len(snap.Graph.EdgeCounts))
	}
	if len(snap.Graph.RequiredCorrelations) == 0 || len(snap.Graph.RequiredNodes) == 0 {
		t.Fatalf("expected non-empty required graph expectations, got correlations=%d nodes=%d", len(snap.Graph.RequiredCorrelations), len(snap.Graph.RequiredNodes))
	}
	for label, bounds := range snap.Graph.NodeCounts {
		if bounds.Min < 0 || bounds.Max < bounds.Min {
			t.Errorf("node count range for %q invalid: [%d,%d]", label, bounds.Min, bounds.Max)
		}
	}
	for rel, bounds := range snap.Graph.EdgeCounts {
		if bounds.Min < 0 || bounds.Max < bounds.Min {
			t.Errorf("edge count range for %q invalid: [%d,%d]", rel, bounds.Min, bounds.Max)
		}
	}

	repoCount := len(manifest.GitRepositories)
	if repoCount == 0 {
		t.Fatal("fixture manifest contains zero repositories")
	}
	repoRange, ok := snap.Graph.NodeCounts["Repository"]
	if !ok {
		t.Fatal("expected-snapshot.json missing Repository node_counts entry")
	}
	if int64(repoCount) < repoRange.Min || int64(repoCount) > repoRange.Max {
		t.Errorf("manifest repo count %d outside snapshot Repository range [%d,%d]", repoCount, repoRange.Min, repoRange.Max)
	}

	if shape, ok := snap.QueryShapes.HTTP["GET /api/v0/repositories"]; !ok || shape.MinimumResults != repoCount {
		t.Errorf("HTTP GET /api/v0/repositories minimum_results = %d (present=%v), want %d", shape.MinimumResults, ok, repoCount)
	}
	if shape, ok := snap.QueryShapes.MCP["list_indexed_repositories"]; !ok || shape.MinimumResults != repoCount {
		t.Errorf("MCP list_indexed_repositories minimum_results = %d (present=%v), want %d", shape.MinimumResults, ok, repoCount)
	}
	if shape, ok := snap.QueryShapes.CLI["eshu list"]; !ok || shape.MinimumResults != repoCount {
		t.Errorf("CLI eshu list minimum_results = %d (present=%v), want %d", shape.MinimumResults, ok, repoCount)
	}

	groupNames := map[string]bool{}
	for _, g := range manifest.FixturePackGroups {
		groupNames[g.Name] = true
	}
	for _, requiredGroup := range []string{"aws", "azure", "kubernetes"} {
		if !groupNames[requiredGroup] {
			t.Errorf("fixture manifest missing expected group %q required by snapshot query shapes", requiredGroup)
		}
	}
	if manifest.SyntheticGCP.FactCount <= 0 {
		t.Errorf("fixture manifest synthetic_gcp.fact_count = %d, want > 0", manifest.SyntheticGCP.FactCount)
	}
	for _, httpKey := range []string{
		"GET /api/v0/cloud/inventory?provider=aws",
		"GET /api/v0/cloud/inventory?provider=azure",
		"GET /api/v0/cloud/inventory?provider=gcp&limit=200",
	} {
		if _, ok := snap.QueryShapes.HTTP[httpKey]; !ok {
			t.Errorf("expected-snapshot.json missing HTTP query shape %q", httpKey)
		}
	}
	if _, ok := snap.QueryShapes.MCP["count_kubernetes_resources"]; !ok {
		t.Error("expected-snapshot.json missing MCP query shape count_kubernetes_resources")
	}
}

func TestDrainsPopulatedGuardAndResidualFailure(t *testing.T) {
	zero := int64(0)
	snap := gg.Snapshot{
		DrainAssertions: gg.DrainAssertions{
			FactWorkItems:           gg.DrainBound{ResidualMax: &zero},
			SharedProjectionIntents: gg.DrainBound{NonterminalMax: &zero},
		},
	}

	// Negative: unpopulated DB (0/0) must NOT pass when 1 populated domain is required.
	unpopulated := &fakeDrainQuerier{
		counts: []gg.DrainCounts{{PopulatedDomainsPresent: 0}},
	}
	_, ok, err := PollUntilDrained(context.Background(), unpopulated, snap.DrainAssertions, 1, 50*time.Millisecond, 10*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Fatal("expected unpopulated DB not to satisfy populated-then-drained guard")
	}

	// Negative: non-zero residual + dead_letter fails CheckDrains.
	dirty := &fakeDrainQuerier{
		counts: []gg.DrainCounts{{FactWorkItemsResidual: 2, FactWorkItemsDeadLetter: 1, PopulatedDomainsPresent: 1}},
		rows:   []ResidualRow{{Domain: "code_calls", Status: "dead_letter", FailureClass: "projection_bug", Count: 1}},
	}
	var failReport gg.Report
	CheckDrains(context.Background(), dirty, dirty.counts[0], snap, 1, &failReport)
	if !failReport.Failed() {
		t.Fatal("expected CheckDrains to fail on non-zero residual")
	}

	// Positive: populated and drained passes cleanly.
	clean := &fakeDrainQuerier{
		counts: []gg.DrainCounts{
			{FactWorkItemsResidual: 3, PopulatedDomainsPresent: 1},
			{FactWorkItemsResidual: 0, PopulatedDomainsPresent: 1},
		},
	}
	finalCounts, ok, err := PollUntilDrained(context.Background(), clean, snap.DrainAssertions, 1, time.Second, 5*time.Millisecond, nil)
	if err != nil || !ok {
		t.Fatalf("expected clean drain, got ok=%v err=%v", ok, err)
	}
	var passReport gg.Report
	CheckDrains(context.Background(), clean, finalCounts, snap, 1, &passReport)
	if passReport.Failed() {
		t.Fatalf("expected passing drain report, got findings: %+v", passReport.Findings)
	}
}

func TestCheckGraphPositiveAndNegative(t *testing.T) {
	snap := gg.Snapshot{
		Graph: gg.GraphSnapshot{
			NodeCounts: map[string]gg.CountRange{
				"Repository": {Min: 2, Max: 10},
			},
			EdgeCounts: map[string]gg.CountRange{
				"REPO_CONTAINS": {Min: 1, Max: 100},
			},
			RequiredCorrelations: []gg.RequiredCorrelation{
				{
					ID:           "rc-1",
					Relationship: "CORRELATES_DEPLOYABLE_UNIT",
					FromLabel:    "Repository",
					ToLabel:      "Repository",
					MinimumCount: 1,
				},
			},
			RequiredNodes: []gg.RequiredNode{
				{
					ID:                     "rn-files",
					Label:                  "File",
					MinimumCount:           1,
					RequiredNodeProperties: []string{"language"},
				},
			},
		},
	}

	// Negative: missing required correlation and missing node property fail.
	badCounter := &fakeGraphCounter{
		nodes:          map[string]int64{"Repository": 3, "File": 5},
		edges:          map[string]int64{"REPO_CONTAINS": 5},
		correlations:   map[string]int64{},
		nodeProperties: map[string][]string{"File.language": {"", ""}},
	}
	var failReport gg.Report
	if err := CheckGraph(context.Background(), badCounter, snap, &failReport); err != nil {
		t.Fatalf("CheckGraph unexpected error: %v", err)
	}
	if !failReport.Failed() {
		t.Fatal("expected CheckGraph to fail on missing correlation and node property")
	}

	// Positive: all graph assertions pass.
	goodCounter := &fakeGraphCounter{
		nodes:          map[string]int64{"Repository": 3, "File": 5},
		edges:          map[string]int64{"REPO_CONTAINS": 5},
		correlations:   map[string]int64{"Repository->CORRELATES_DEPLOYABLE_UNIT->Repository": 1},
		nodeProperties: map[string][]string{"File.language": {"go", "python"}},
	}
	var passReport gg.Report
	if err := CheckGraph(context.Background(), goodCounter, snap, &passReport); err != nil {
		t.Fatalf("CheckGraph unexpected error: %v", err)
	}
	if passReport.Failed() {
		t.Fatalf("expected passing graph report, got: %+v", passReport.Findings)
	}
}

func TestCheckHTTPMCPAndCLIPositiveAndNegative(t *testing.T) {
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v0/repositories" {
			_, _ = w.Write([]byte(`{"repositories":[{"id":"r1"},{"id":"r2"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer apiSrv.Close()

	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"list_indexed_repositories"}]}}`))
		case "tools/call":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"structuredContent":{"data":{"repositories":[{"id":"r1"},{"id":"r2"}]},"truth":{"class":"deterministic"},"error":null}}}`))
		}
	}))
	defer mcpSrv.Close()

	snap := gg.Snapshot{
		CorpusID: "e2e-curated",
		QueryShapes: gg.QueryShapes{
			HTTP: map[string]gg.QueryShape{
				"GET /api/v0/repositories": {
					RequiredResponseFields: []string{"repositories"},
					ResultsField:           "repositories",
					MinimumResults:         2,
					TruthClass:             "deterministic",
				},
			},
			MCP: map[string]gg.QueryShape{
				"list_indexed_repositories": {
					RequiredResponseFields: []string{"repositories"},
					ResultsField:           "repositories",
					MinimumResults:         2,
					TruthClass:             "deterministic",
				},
			},
			CLI: map[string]gg.QueryShape{
				"eshu list": {
					Command:                []string{"list"},
					TruthClass:             "deterministic",
					ParityWith:             []string{"http:GET /api/v0/repositories", "mcp:list_indexed_repositories"},
					RequiredResponseFields: []string{"repositories"},
					ResultsField:           "repositories",
					MinimumResults:         2,
				},
			},
		},
	}

	// Positive path across HTTP, MCP, CLI, and JSON report rendering.
	var okReport gg.Report
	httpBodies, err := CheckHTTP(context.Background(), NewHTTPClient(apiSrv.URL, "test-key"), snap, &okReport)
	if err != nil {
		t.Fatalf("CheckHTTP error: %v", err)
	}
	if err := CheckMCP(context.Background(), NewMCPClient(mcpSrv.URL, "test-key"), snap, &okReport); err != nil {
		t.Fatalf("CheckMCP error: %v", err)
	}
	goodCLI := &fakeCLIRunner{
		responses: map[string][]byte{"list": []byte(`{"repositories":[{"id":"r1"},{"id":"r2"}]}`)},
	}
	if err := CheckCLI(context.Background(), goodCLI, snap, httpBodies, &okReport); err != nil {
		t.Fatalf("CheckCLI error: %v", err)
	}
	if okReport.Failed() {
		t.Fatalf("expected all query checks to pass, got: %+v", okReport.Findings)
	}
	var jsonBuf bytes.Buffer
	if err := WriteReport(&jsonBuf, snap.CorpusID, 5*time.Second, &okReport, true); err != nil {
		t.Fatalf("WriteReport JSON failed: %v", err)
	}
	if !strings.Contains(jsonBuf.String(), `"passed": true`) {
		t.Fatalf("expected passed:true in JSON report, got: %s", jsonBuf.String())
	}

	// Negative HTTP: bad API key produces 401 and fails.
	var badHTTPReport gg.Report
	_, _ = CheckHTTP(context.Background(), NewHTTPClient(apiSrv.URL, "wrong-key"), snap, &badHTTPReport)
	if !badHTTPReport.Failed() {
		t.Fatal("expected HTTP 401 to fail CheckHTTP")
	}

	// Negative CLI: count mismatch vs HTTP peer fails parity check.
	var badCLIReport gg.Report
	mismatchCLI := &fakeCLIRunner{
		responses: map[string][]byte{"list": []byte(`{"repositories":[{"id":"r1"},{"id":"r2"},{"id":"r3"}]}`)},
	}
	_ = CheckCLI(context.Background(), mismatchCLI, snap, httpBodies, &badCLIReport)
	if !badCLIReport.Failed() {
		t.Fatal("expected CLI vs HTTP count mismatch to fail CheckCLI")
	}

	// Negative CLI: command error fails CheckCLI.
	var errCLIReport gg.Report
	failingCLI := &fakeCLIRunner{
		errByKey: map[string]error{"list": errors.New("exit status 1")},
	}
	_ = CheckCLI(context.Background(), failingCLI, snap, httpBodies, &errCLIReport)
	if !errCLIReport.Failed() {
		t.Fatal("expected CLI execution error to fail CheckCLI")
	}

	// Negative MCP: missing tool in tools/list fails CheckMCP.
	emptyMCPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`))
	}))
	defer emptyMCPSrv.Close()
	var badMCPReport gg.Report
	_ = CheckMCP(context.Background(), NewMCPClient(emptyMCPSrv.URL, "test-key"), snap, &badMCPReport)
	if !badMCPReport.Failed() {
		t.Fatal("expected empty MCP tools/list to fail CheckMCP")
	}
}
