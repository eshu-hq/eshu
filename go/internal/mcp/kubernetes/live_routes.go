// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetestools

import (
	"net/url"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// liveFilterKeys are the filter query keys GET /api/v0/kubernetes/resources
// and its summary route read. Dropping one returns 200 over a wider set than
// the caller named, so the route tests pin each key.
var liveFilterKeys = []string{
	"cluster_id", "environment", "image_ref", "kind", "label", "namespace",
	"node_name", "q", "repo_id", "service_account", "workload_id",
}

// liveFilterQuery carries only the filters the caller named. An omitted
// filter must not reach the route as key=: the handler validates a present
// label strictly, so an empty one is a 400, and every other filter treats
// empty as absent anyway.
func liveFilterQuery(args routecontract.Arguments) map[string]string {
	q := make(map[string]string, len(liveFilterKeys)+3)
	for _, key := range liveFilterKeys {
		setNonEmpty(q, key, args.String(key))
	}
	q["limit"] = strconv.Itoa(args.IntOr("limit", 50))
	return q
}

// setNonEmpty sets q[key] only for a non-empty value.
func setNonEmpty(q map[string]string, key, value string) {
	if value != "" {
		q[key] = value
	}
}

// setOptionalInt sets q[key] when the caller supplied a numeric argument.
func setOptionalInt(q map[string]string, args routecontract.Arguments, key string) {
	if v, ok := args.OptionalFloat(key); ok {
		q[key] = strconv.Itoa(int(v))
	}
}

// resourcesRequest maps list_kubernetes_resources to
// GET /api/v0/kubernetes/resources. The handler owns the 1..200 limit bound
// and the filter validation; the cursor is opaque and bound to the filters.
func resourcesRequest(args routecontract.Arguments) routecontract.Request {
	q := liveFilterQuery(args)
	setNonEmpty(q, "cursor", args.String("cursor"))
	return routecontract.Request{Method: "GET", Path: "/api/v0/kubernetes/resources", Query: q}
}

// resourceSummaryRequest maps count_kubernetes_resources to
// GET /api/v0/kubernetes/resources/summary; the handler rejects a group_by
// outside its allowlist with 400.
func resourceSummaryRequest(args routecontract.Arguments) routecontract.Request {
	q := liveFilterQuery(args)
	setNonEmpty(q, "group_by", args.String("group_by"))
	setOptionalInt(q, args, "offset")
	return routecontract.Request{Method: "GET", Path: "/api/v0/kubernetes/resources/summary", Query: q}
}

// topologyRequest maps get_kubernetes_topology to
// GET /api/v0/kubernetes/topology/{object_id}. object_id is path-escaped
// because live object IDs may contain '/'.
func topologyRequest(args routecontract.Arguments) routecontract.Request {
	q := map[string]string{}
	setNonEmpty(q, "cluster_id", args.String("cluster_id"))
	setOptionalInt(q, args, "limit")
	setOptionalInt(q, args, "offset")
	return routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/kubernetes/topology/" + url.PathEscape(args.String("object_id")),
		Query:  q,
	}
}
