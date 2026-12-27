// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

type mockReader struct {
	root           string
	freshness      localgraph.FreshnessReport
	freshnessErr   error
	status         localgraph.IndexStatus
	statusErr      error
	symbols        []localgraph.SymbolRecord
	symbolsTotal   int
	symbolsErr     error
	byFileRanges   map[string][]localgraph.SymbolRecord
	byFileErr      error
	callersByUID   map[string][]localgraph.TraversalHit
	callersTotal   map[string]int
	callersErr     error
	calleesByUID   map[string][]localgraph.TraversalHit
	calleesTotal   map[string]int
	calleesErr     error
	chains         []localgraph.CallChain
	chainsTotal    int
	chainsErr      error
	deadCode       []localgraph.SymbolRecord
	deadCodeTotal  int
	deadCodeErr    error
	hubs           []localgraph.HubRecord
	hubsErr        error
	clusters       []localgraph.ModuleCluster
	clustersErr    error
	lastSymbolReq  localgraph.SymbolQuery
	lastDeadReq    localgraph.DeadCodeQuery
	lastRangeCalls map[string][]localgraph.LineRange
}

func newDefaultMockReader() *mockReader {
	return &mockReader{
		root: "/repo/eshu",
		freshness: localgraph.FreshnessReport{
			State:          "fresh",
			IndexedHeadSHA: "abc123",
			CurrentHeadSHA: "abc123",
		},
		status: localgraph.IndexStatus{
			Store:         "sqlite",
			SchemaVersion: localgraph.SchemaVersion,
			WorktreeID:    "wt-1234567890",
			WorktreeRoot:  "/repo/eshu",
			HeadSHA:       "abc123",
			IndexedAt:     "2026-12-26T12:00:00Z",
			FileCount:     42,
			NodeCount:     310,
			EdgeCount:     640,
			Languages:     []string{"go"},
			Extractors:    []string{localgraph.ExtractorGoAST},
		},
		byFileRanges:   map[string][]localgraph.SymbolRecord{},
		callersByUID:   map[string][]localgraph.TraversalHit{},
		callersTotal:   map[string]int{},
		calleesByUID:   map[string][]localgraph.TraversalHit{},
		calleesTotal:   map[string]int{},
		lastRangeCalls: map[string][]localgraph.LineRange{},
	}
}

func (m *mockReader) WorktreeRoot() string {
	return m.root
}

func (m *mockReader) CheckFreshness(_ context.Context, _ string) (localgraph.FreshnessReport, error) {
	if m.freshnessErr != nil {
		return localgraph.FreshnessReport{}, m.freshnessErr
	}
	return m.freshness, nil
}

func (m *mockReader) FindSymbols(_ context.Context, req localgraph.SymbolQuery) ([]localgraph.SymbolRecord, int, error) {
	m.lastSymbolReq = req
	if m.symbolsErr != nil {
		return nil, 0, m.symbolsErr
	}
	var matched []localgraph.SymbolRecord
	for _, s := range m.symbols {
		if req.MatchMode == "fuzzy" {
			if !strings.Contains(strings.ToLower(s.Name), strings.ToLower(req.Symbol)) {
				continue
			}
		} else if req.Symbol != "" && s.Name != req.Symbol && s.Qualified != req.Symbol {
			continue
		}
		if req.Language != "" && s.Language != req.Language {
			continue
		}
		matched = append(matched, s)
	}
	total := len(matched)
	if m.symbolsTotal > total {
		total = m.symbolsTotal
	}
	start := req.Offset
	if start > len(matched) {
		return []localgraph.SymbolRecord{}, total, nil
	}
	end := start + req.Limit
	if end > len(matched) {
		end = len(matched)
	}
	return matched[start:end], total, nil
}

func (m *mockReader) SymbolsByFileRanges(_ context.Context, relPath string, ranges []localgraph.LineRange) ([]localgraph.SymbolRecord, error) {
	if m.byFileErr != nil {
		return nil, m.byFileErr
	}
	if m.lastRangeCalls != nil {
		m.lastRangeCalls[relPath] = append([]localgraph.LineRange(nil), ranges...)
	}
	return m.byFileRanges[relPath], nil
}

func (m *mockReader) GetCallers(_ context.Context, uid string, _, limit, offset int) ([]localgraph.TraversalHit, int, error) {
	if m.callersErr != nil {
		return nil, 0, m.callersErr
	}
	hits := m.callersByUID[uid]
	total := len(hits)
	if custom, ok := m.callersTotal[uid]; ok {
		total = custom
	}
	if offset >= len(hits) {
		return []localgraph.TraversalHit{}, total, nil
	}
	end := offset + limit
	if end > len(hits) {
		end = len(hits)
	}
	return hits[offset:end], total, nil
}

func (m *mockReader) GetCallees(_ context.Context, uid string, _, limit, offset int) ([]localgraph.TraversalHit, int, error) {
	if m.calleesErr != nil {
		return nil, 0, m.calleesErr
	}
	hits := m.calleesByUID[uid]
	total := len(hits)
	if custom, ok := m.calleesTotal[uid]; ok {
		total = custom
	}
	if offset >= len(hits) {
		return []localgraph.TraversalHit{}, total, nil
	}
	end := offset + limit
	if end > len(hits) {
		end = len(hits)
	}
	return hits[offset:end], total, nil
}

func (m *mockReader) FindCallChains(_ context.Context, _, _ string, _, limit, offset int) ([]localgraph.CallChain, int, error) {
	if m.chainsErr != nil {
		return nil, 0, m.chainsErr
	}
	total := len(m.chains)
	if m.chainsTotal > total {
		total = m.chainsTotal
	}
	if offset >= len(m.chains) {
		return []localgraph.CallChain{}, total, nil
	}
	end := offset + limit
	if end > len(m.chains) {
		end = len(m.chains)
	}
	return m.chains[offset:end], total, nil
}

func (m *mockReader) FindDeadCode(_ context.Context, req localgraph.DeadCodeQuery) ([]localgraph.SymbolRecord, int, error) {
	m.lastDeadReq = req
	if m.deadCodeErr != nil {
		return nil, 0, m.deadCodeErr
	}
	total := len(m.deadCode)
	if m.deadCodeTotal > total {
		total = m.deadCodeTotal
	}
	if req.Offset >= len(m.deadCode) {
		return []localgraph.SymbolRecord{}, total, nil
	}
	end := req.Offset + req.Limit
	if end > len(m.deadCode) {
		end = len(m.deadCode)
	}
	return m.deadCode[req.Offset:end], total, nil
}

func (m *mockReader) TopHubs(_ context.Context, limit int) ([]localgraph.HubRecord, error) {
	if m.hubsErr != nil {
		return nil, m.hubsErr
	}
	if limit < len(m.hubs) {
		return m.hubs[:limit], nil
	}
	return m.hubs, nil
}

func (m *mockReader) ModuleClusters(_ context.Context, limit int) ([]localgraph.ModuleCluster, error) {
	if m.clustersErr != nil {
		return nil, m.clustersErr
	}
	if limit < len(m.clusters) {
		return m.clusters[:limit], nil
	}
	return m.clusters, nil
}

func (m *mockReader) Status(_ context.Context) (localgraph.IndexStatus, error) {
	if m.statusErr != nil {
		return localgraph.IndexStatus{}, m.statusErr
	}
	return m.status, nil
}

func fixedClock() func() time.Time {
	t := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	return func() time.Time { return t }
}

func assertTruthInvariants(t *testing.T, env apicontract.ResponseEnvelope, toolName string) {
	t.Helper()
	if env.Error != nil {
		t.Fatalf("unexpected envelope error: %+v", env.Error)
	}
	if env.Truth == nil {
		t.Fatalf("expected non-nil truth envelope for %s", toolName)
	}
	if env.Truth.Backend != "" {
		t.Errorf("truth.backend must be omitted, got %q", env.Truth.Backend)
	}
	if env.Truth.Profile != apicontract.ProfileLocalLightweight {
		t.Errorf("truth.profile = %q, want %q", env.Truth.Profile, apicontract.ProfileLocalLightweight)
	}
	wantCap := "localgraph." + toolName
	if env.Truth.Capability != wantCap {
		t.Errorf("truth.capability = %q, want %q", env.Truth.Capability, wantCap)
	}
	if env.Truth.Basis == apicontract.TruthBasisAuthoritativeGraph {
		t.Errorf("truth.basis must never be authoritative_graph")
	}

	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	truthMap, _ := wire["truth"].(map[string]any)
	if _, hasBackend := truthMap["backend"]; hasBackend {
		t.Errorf("wire JSON truth must omit backend key, got %v", truthMap["backend"])
	}
	dataMap, _ := wire["data"].(map[string]any)
	if dataMap["store"] != StoreKindSQLite {
		t.Errorf("wire JSON data.store = %v, want %q", dataMap["store"], StoreKindSQLite)
	}
}
