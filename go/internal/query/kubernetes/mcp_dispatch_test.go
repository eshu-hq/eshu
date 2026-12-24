// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/toolcatalog"
)

// dispatchStore serves one live row and one summary bucket to any filter.
type dispatchStore struct{}

func (dispatchStore) ListLiveObjects(context.Context, kubernetes.ResourceFilter) ([]kubernetes.ResourceRow, error) {
	return []kubernetes.ResourceRow{{
		ObjectID: "o1", ClusterID: "c1", Namespace: "n", Kind: "Deployment", Name: "api",
		Labels: map[string]string{}, Images: []string{}, Hostnames: []string{}, LBHostnames: []string{},
		ObservedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), ScopeID: "scope-a",
	}}, nil
}

func (dispatchStore) SummarizeLiveObjects(context.Context, kubernetes.ResourceSummaryFilter) (kubernetes.ResourceSummary, error) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	return kubernetes.ResourceSummary{
		Buckets:      []kubernetes.ResourceSummaryBucket{{Value: "Deployment", Count: 1, LatestObservedAt: at, EarliestObservedAt: at}},
		TotalBuckets: 1, TotalObjects: 1, MaxObservedAt: at,
	}, nil
}

func (dispatchStore) LookupLiveObjects(context.Context, kubernetes.LiveObjectLookup) ([]kubernetes.ResourceRow, error) {
	return nil, nil
}

// TestMCPLiveResourceToolsServeWithoutOptionalFilters dispatches the live
// resource tools through the MCP read-only dispatcher into the real handler
// with the golden snapshot's arguments (testdata/golden/e2e-20repo-snapshot.json
// list_kubernetes_resources and count_kubernetes_resources), which name no
// label. An omitted filter must not reach the route as an empty value: the
// handler rejects an empty label= with 400.
func TestMCPLiveResourceToolsServeWithoutOptionalFilters(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	(&kubernetes.Handler{LiveObjects: dispatchStore{}}).Mount(mux)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for tool, args := range map[string]map[string]any{
		"list_kubernetes_resources":  {"limit": float64(5)},
		"count_kubernetes_resources": {"group_by": "kind", "limit": float64(5)},
	} {
		envelope, _, isError, err := toolcatalog.RunReadOnlyTool(context.Background(), mux, tool, args, "", logger)
		if err != nil {
			t.Fatalf("%s dispatch error = %v", tool, err)
		}
		if isError || envelope == nil || envelope.Error != nil {
			t.Fatalf("%s isError=%v envelope=%+v, want a successful envelope", tool, isError, envelope)
		}
	}
}
