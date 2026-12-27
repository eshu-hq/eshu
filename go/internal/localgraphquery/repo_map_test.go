// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

func populateLargeRepoMapReader(reader *mockReader, hubCount, clusterCount int) {
	reader.hubs = make([]localgraph.HubRecord, 0, hubCount)
	for i := 0; i < hubCount; i++ {
		reader.hubs = append(reader.hubs, localgraph.HubRecord{
			Symbol: localgraph.SymbolRecord{
				UID:       fmt.Sprintf("sym:pkg/mod%02d/HubFunc%02d", i%10, i),
				Path:      fmt.Sprintf("go/internal/service/module_%02d/handler_%02d.go", i%10, i),
				Name:      fmt.Sprintf("HubFunc%02d", i),
				Qualified: fmt.Sprintf("github.com/eshu-hq/eshu/go/internal/service/module_%02d.HubFunc%02d", i%10, i),
				Kind:      "function",
				Language:  "go",
				Extractor: localgraph.ExtractorGoAST,
				StartLine: 10 + i,
				EndLine:   40 + i,
			},
			InDegree: hubCount - i,
			OutCount: 3,
		})
	}
	reader.clusters = make([]localgraph.ModuleCluster, 0, clusterCount)
	for i := 0; i < clusterCount; i++ {
		reader.clusters = append(reader.clusters, localgraph.ModuleCluster{
			ModulePath:   fmt.Sprintf("go/internal/domain/cluster_%02d", i),
			FileCount:    12 + i,
			SymbolCount:  80 + i,
			Languages:    []string{"go"},
			TopSymbols:   []string{"NewService", "Execute", "Validate", "Reconcile"},
			ImportsOut:   []string{"go/internal/apicontract", "go/internal/storage/localgraph"},
			IncomingRefs: clusterCount - i,
		})
	}
}

func TestGetRepoMapCompactAndByteBudget(t *testing.T) {
	reader := newDefaultMockReader()
	populateLargeRepoMapReader(reader, 50, 40)

	svc := NewService(reader, WithClock(fixedClock()))
	env, err := svc.GetRepoMap(context.Background(), RepoMapRequest{
		MaxHubs:     50,
		MaxClusters: 40,
	})
	if err != nil {
		t.Fatalf("GetRepoMap: %v", err)
	}
	assertTruthInvariants(t, env, ToolGetRepoMap)
	if env.Truth.Level != apicontract.TruthLevelPartial {
		t.Errorf("truth.level = %q, want partial when budget-trimmed", env.Truth.Level)
	}
	if !env.Truth.Truncated || len(env.Truth.Omissions) == 0 {
		t.Fatalf("expected truth.truncated=true and truth.omissions when trimmed, got truncated=%v omissions=%+v", env.Truth.Truncated, env.Truth.Omissions)
	}
	for _, om := range env.Truth.Omissions {
		if om.Detail != "response_byte_budget" {
			t.Errorf("omission detail = %q, want response_byte_budget", om.Detail)
		}
	}

	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal env: %v", err)
	}
	if len(raw) > DefaultRepoMapMaxBytes {
		t.Fatalf("marshaled envelope bytes = %d, exceeds hard cap %d", len(raw), DefaultRepoMapMaxBytes)
	}

	data, ok := env.Data.(RepoMapData)
	if !ok {
		t.Fatalf("data type = %T, want RepoMapData", env.Data)
	}
	if data.ByteSize != len(raw) {
		t.Errorf("data.byte_size = %d, want exact marshaled len %d", data.ByteSize, len(raw))
	}
	if data.EstimatedTokens != len(raw)/4 {
		t.Errorf("data.estimated_tokens = %d, want %d", data.EstimatedTokens, len(raw)/4)
	}
	if data.TokenEstimateMethod != TokenEstimateMethod {
		t.Errorf("token_estimate_method = %q, want %q", data.TokenEstimateMethod, TokenEstimateMethod)
	}

	metrics := svc.MetricsSnapshot()
	if metrics.TotalBudgetCuts != 1 || metrics.ByTool[ToolGetRepoMap].BudgetCuts != 1 {
		t.Errorf("expected budget_cuts=1 in metrics, got %+v", metrics)
	}
}

func TestGetRepoMapSmallerMaxBytesAndFields(t *testing.T) {
	reader := newDefaultMockReader()
	populateLargeRepoMapReader(reader, 20, 15)

	svc := NewService(reader, WithClock(fixedClock()))
	env, err := svc.Execute(context.Background(), ToolGetRepoMap, map[string]any{
		"max_bytes": 1400,
		"fields":    []any{"name", "in_degree"},
	})
	if err != nil {
		t.Fatalf("Execute get_repo_map: %v", err)
	}
	assertTruthInvariants(t, env, ToolGetRepoMap)

	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if len(raw) > 1400 {
		t.Fatalf("marshaled bytes = %d, exceeds requested max_bytes=1400", len(raw))
	}
	if env.Truth == nil || !env.Truth.Truncated || env.Truth.Level != apicontract.TruthLevelPartial {
		t.Fatalf("budget-trimmed get_repo_map must emit truth.level=partial and truncated=true, got %+v", env.Truth)
	}
}

func TestGetRepoMapRejectsInvalidMaxBytes(t *testing.T) {
	reader := newDefaultMockReader()
	svc := NewService(reader)

	for _, bad := range []int{100, 6001} {
		env, err := svc.GetRepoMap(context.Background(), RepoMapRequest{MaxBytes: bad})
		if err != nil {
			t.Fatalf("unexpected Go err for max_bytes=%d: %v", bad, err)
		}
		if env.Error == nil || env.Error.Code != apicontract.ErrorCodeInvalidArgument {
			t.Errorf("max_bytes=%d: want invalid_argument, got %+v", bad, env.Error)
		}
	}
}
