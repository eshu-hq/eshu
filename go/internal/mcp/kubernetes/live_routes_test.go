// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetestools

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func liveArguments() routecontract.Arguments {
	return routecontract.Arguments{
		"cluster_id": "c1", "environment": "prod", "image_ref": "img", "kind": "Pod",
		"label": "app=web", "namespace": "ns", "node_name": "n1", "q": "web",
		"repo_id": "repo-1", "service_account": "sa", "workload_id": "w1",
		"limit": float64(7), "cursor": "tok", "group_by": "kind", "decoy": "x",
	}
}

func wantLiveFilters() map[string]string {
	return map[string]string{
		"cluster_id": "c1", "environment": "prod", "image_ref": "img", "kind": "Pod",
		"label": "app=web", "namespace": "ns", "node_name": "n1", "q": "web",
		"repo_id": "repo-1", "service_account": "sa", "workload_id": "w1", "limit": "7",
	}
}

func TestRouteListKubernetesResourcesSendsEveryFilter(t *testing.T) {
	t.Parallel()
	got, ok := Route("list_kubernetes_resources", liveArguments())
	if !ok {
		t.Fatal("list_kubernetes_resources not handled")
	}
	wantQuery := wantLiveFilters()
	wantQuery["cursor"] = "tok"
	want := routecontract.Request{Method: "GET", Path: "/api/v0/kubernetes/resources", Query: wantQuery}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Route() = %#v, want %#v", got, want)
	}
}

func TestRouteCountKubernetesResourcesSendsGroupBy(t *testing.T) {
	t.Parallel()
	got, ok := Route("count_kubernetes_resources", liveArguments())
	if !ok {
		t.Fatal("count_kubernetes_resources not handled")
	}
	wantQuery := wantLiveFilters()
	wantQuery["group_by"] = "kind"
	want := routecontract.Request{Method: "GET", Path: "/api/v0/kubernetes/resources/summary", Query: wantQuery}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Route() = %#v, want %#v", got, want)
	}
}

func TestRouteLiveResourcesDefaultsLimit(t *testing.T) {
	t.Parallel()
	got, _ := Route("list_kubernetes_resources", routecontract.Arguments{})
	if got.Query["limit"] != "50" {
		t.Fatalf("limit = %q, want 50", got.Query["limit"])
	}
}

func TestRouteGetKubernetesTopologyEscapesObjectID(t *testing.T) {
	t.Parallel()
	got, ok := Route("get_kubernetes_topology", routecontract.Arguments{
		"object_id": "apps/v1/Deployment/ns/web", "cluster_id": "c1",
		"limit": float64(15), "offset": float64(30),
	})
	if !ok {
		t.Fatal("get_kubernetes_topology not handled")
	}
	want := routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/kubernetes/topology/apps%2Fv1%2FDeployment%2Fns%2Fweb",
		Query:  map[string]string{"cluster_id": "c1", "limit": "15", "offset": "30"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Route() = %#v, want %#v", got, want)
	}
}

func TestRouteCountKubernetesResourcesForwardsOffset(t *testing.T) {
	t.Parallel()
	args := liveArguments()
	args["offset"] = float64(25)
	got, ok := Route("count_kubernetes_resources", args)
	if !ok {
		t.Fatal("count_kubernetes_resources not handled")
	}
	if got.Query["offset"] != "25" {
		t.Fatalf("offset = %q, want 25", got.Query["offset"])
	}
}

// TestRouteLiveToolsOmitUnsetFilters pins that a filter the caller did not
// name is absent from the query, not present as an empty value; the
// resources handler rejects an empty label= with 400.
func TestRouteLiveToolsOmitUnsetFilters(t *testing.T) {
	t.Parallel()
	for tool, want := range map[string]map[string]string{
		"list_kubernetes_resources":  {"limit": "50"},
		"count_kubernetes_resources": {"limit": "50"},
		"get_kubernetes_topology":    {},
	} {
		got, ok := Route(tool, routecontract.Arguments{"object_id": "o1"})
		if !ok {
			t.Fatalf("%s not handled", tool)
		}
		if !reflect.DeepEqual(got.Query, want) {
			t.Errorf("%s query = %#v, want %#v", tool, got.Query, want)
		}
	}
}
