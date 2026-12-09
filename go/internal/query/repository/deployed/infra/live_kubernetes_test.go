// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	k8squery "github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type liveStoreStub struct {
	rows       []k8squery.ResourceRow
	err        error
	lastLookup *k8squery.LiveObjectLookup
}

func (s *liveStoreStub) ListLiveObjects(context.Context, k8squery.ResourceFilter) ([]k8squery.ResourceRow, error) {
	return nil, errors.New("not used")
}

func (s *liveStoreStub) SummarizeLiveObjects(context.Context, k8squery.ResourceSummaryFilter) (k8squery.ResourceSummary, error) {
	return k8squery.ResourceSummary{}, errors.New("not used")
}

func (s *liveStoreStub) LookupLiveObjects(_ context.Context, l k8squery.LiveObjectLookup) ([]k8squery.ResourceRow, error) {
	s.lastLookup = &l
	return s.rows, s.err
}

type liveBinderStub struct {
	keys []k8squery.ObjectKey
	repo string
}

func (b *liveBinderStub) BindRepoLiveObjects(_ context.Context, repoID string, _ k8squery.ResourceGrant, _ int) (k8squery.RepoBinding, error) {
	b.repo = repoID
	return k8squery.RepoBinding{Keys: b.keys}, nil
}

func serveDeployedInfra(t *testing.T, h *Handler, ac *auth.AuthContext) map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	if ac != nil {
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), *ac))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return querycontract.MapValue(env, "data")
}

func TestDeployedInfrastructureAttachesLiveKubernetesObjects(t *testing.T) {
	t.Parallel()
	store := &liveStoreStub{rows: []k8squery.ResourceRow{{ObjectID: "uid-deploy", ClusterID: "prod", Kind: "Deployment", Name: "payments-api"}}}
	binder := &liveBinderStub{keys: []k8squery.ObjectKey{{ClusterID: "prod", ObjectID: "uid-deploy"}}}
	data := serveDeployedInfra(t, &Handler{
		Neo4j:          newDefaultDeployedInfraGraph(),
		Profile:        querycontract.ProfileLocalAuthoritative,
		LiveKubernetes: k8squery.LiveEnricher{Store: store, Binder: binder},
	}, nil)

	if binder.repo != "repo-payments" {
		t.Fatalf("binding repo = %q, want the resolved canonical repo id", binder.repo)
	}
	live := querycontract.MapValue(data, "live_kubernetes")
	if got := querycontract.StringVal(live, "status"); got != string(k8squery.LiveSectionAttached) {
		t.Fatalf("live_kubernetes.status = %q, want attached; live=%v", got, live)
	}
	objects := querycontract.MapSliceValue(live, "objects")
	if len(objects) != 1 || querycontract.StringVal(objects[0], "object_id") != "uid-deploy" {
		t.Fatalf("live_kubernetes.objects = %v, want the bound Deployment", objects)
	}
	if got := querycontract.IntVal(querycontract.MapValue(data, "summary"), "cloud_resource_count"); got != 5 {
		t.Fatalf("graph summary changed: cloud_resource_count = %d, want 5", got)
	}
	if !store.lastLookup.Grant.AllScopes {
		t.Fatalf("unscoped caller lookup grant = %+v, want AllScopes", store.lastLookup.Grant)
	}
}

func TestDeployedInfrastructurePassesScopedGrantToLiveLookup(t *testing.T) {
	t.Parallel()
	store := &liveStoreStub{}
	binder := &liveBinderStub{keys: []k8squery.ObjectKey{{ClusterID: "prod", ObjectID: "uid-deploy"}}}
	serveDeployedInfra(t, &Handler{
		Neo4j:          newDefaultDeployedInfraGraph(),
		Profile:        querycontract.ProfileLocalAuthoritative,
		LiveKubernetes: k8squery.LiveEnricher{Store: store, Binder: binder},
	}, &auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{"repo-payments"}})

	if store.lastLookup == nil || store.lastLookup.Grant.AllScopes ||
		!slices.Contains(store.lastLookup.Grant.AllowedRepositoryIDs, "repo-payments") {
		t.Fatalf("scoped lookup grant = %+v, want the caller's repository grant", store.lastLookup)
	}
}

func TestDeployedInfrastructureKeepsServingWhenLiveReadFails(t *testing.T) {
	t.Parallel()
	store := &liveStoreStub{err: errors.New("live read model down")}
	binder := &liveBinderStub{keys: []k8squery.ObjectKey{{ClusterID: "prod", ObjectID: "uid-deploy"}}}
	data := serveDeployedInfra(t, &Handler{
		Neo4j:          newDefaultDeployedInfraGraph(),
		Profile:        querycontract.ProfileLocalAuthoritative,
		LiveKubernetes: k8squery.LiveEnricher{Store: store, Binder: binder},
	}, nil)

	live := querycontract.MapValue(data, "live_kubernetes")
	if got := querycontract.StringVal(live, "status"); got != string(k8squery.LiveSectionReadFailed) {
		t.Fatalf("live_kubernetes.status = %q, want read_failed", got)
	}
	if !slices.Contains(querycontract.StringSliceVal(data, "partial_reasons"), PartialReasonLiveKubernetesReadFailed) {
		t.Fatalf("partial_reasons = %v, want %q", data["partial_reasons"], PartialReasonLiveKubernetesReadFailed)
	}
	if len(querycontract.MapSliceValue(data, "items")) != 9 {
		t.Fatalf("graph items dropped on live read failure: %v", data["items"])
	}
}

func TestDeployedInfrastructureReportsUnwiredLiveKubernetes(t *testing.T) {
	t.Parallel()
	data := serveDeployedInfra(t, &Handler{
		Neo4j:   newDefaultDeployedInfraGraph(),
		Profile: querycontract.ProfileLocalAuthoritative,
	}, nil)
	live := querycontract.MapValue(data, "live_kubernetes")
	if got := querycontract.StringVal(live, "status"); got != string(k8squery.LiveSectionUnavailable) {
		t.Fatalf("live_kubernetes.status = %q, want unavailable", got)
	}
	if _, ok := data["partial_reasons"]; ok {
		t.Fatalf("partial_reasons = %v, want none when live enrichment is not wired", data["partial_reasons"])
	}
}
