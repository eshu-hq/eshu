// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	k8squery "github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

type stubRepoLiveStore struct {
	rows []k8squery.ResourceRow
}

func (s *stubRepoLiveStore) ListLiveObjects(context.Context, k8squery.ResourceFilter) ([]k8squery.ResourceRow, error) {
	return nil, errors.New("not used")
}

func (s *stubRepoLiveStore) SummarizeLiveObjects(context.Context, k8squery.ResourceSummaryFilter) (k8squery.ResourceSummary, error) {
	return k8squery.ResourceSummary{}, errors.New("not used")
}

func (s *stubRepoLiveStore) LookupLiveObjects(context.Context, k8squery.LiveObjectLookup) ([]k8squery.ResourceRow, error) {
	return s.rows, nil
}

type stubRepoLiveBinder struct {
	keys []k8squery.ObjectKey
	repo string
}

func (b *stubRepoLiveBinder) BindRepoLiveObjects(_ context.Context, repoID string, _ k8squery.ResourceGrant, _ int) (k8squery.RepoBinding, error) {
	b.repo = repoID
	return k8squery.RepoBinding{Keys: b.keys}, nil
}

func TestMountForwardsLiveKubernetesToDeployedInfrastructure(t *testing.T) {
	t.Parallel()

	binder := &stubRepoLiveBinder{keys: []k8squery.ObjectKey{{ClusterID: "prod", ObjectID: "uid-deploy"}}}
	store := &stubRepoLiveStore{rows: []k8squery.ResourceRow{{
		ObjectID:  "uid-deploy",
		ClusterID: "prod",
		Kind:      "Deployment",
		Name:      "payments-api",
	}}}
	handler := &Handler{
		Neo4j: graph.FakeRepoGraphReader{
			RunSingleFn: func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
				return map[string]any{"id": "repo-payments", "name": "payments"}, nil
			},
			RunFn: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
				return nil, nil
			},
		},
		Profile:        querycontract.ProfileLocalAuthoritative,
		LiveKubernetes: k8squery.LiveEnricher{Store: store, Binder: binder},
	}

	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	if binder.repo != "repo-payments" {
		t.Fatalf("binder.repo = %q, want repo-payments", binder.repo)
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	live := querycontract.MapValue(querycontract.MapValue(env, "data"), "live_kubernetes")
	if got := querycontract.StringVal(live, "status"); got != string(k8squery.LiveSectionAttached) {
		t.Fatalf("live_kubernetes.status = %q, want attached", got)
	}
	if got := len(querycontract.MapSliceValue(live, "objects")); got != 1 {
		t.Fatalf("len(live_kubernetes.objects) = %d, want 1", got)
	}
}
