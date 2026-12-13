// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package kubernetestools defines pure route selection and the tool
// definitions for the MCP Kubernetes family: the correlation listing and the
// live object tools.
//
// Route decides whether this package owns a tool and maps decoded arguments to
// a dependency-neutral internal request without executing it, and Tools
// returns the four tool definitions this package owns, the correlation
// listing first. The parent mcp package
// owns registration order (it splices Tools into ReadOnlyTools at the
// long-standing position via the kubernetesTools wrapper), global route
// fanout, the private adapter, HTTP dispatch, authorization, timeouts,
// response budgets, envelopes, summaries, and telemetry. The query package owns the bounded read
// behind the path, which lists the reducer's Kubernetes workload ownership and
// drift correlations -- exact, derived, ambiguous, unresolved, stale, and
// rejected outcomes -- anchored by cluster, workload object, namespace, image
// reference, source digest, or scope. This package runs no query and must keep
// the tool name, request path, and query keys stable.
//
// The listing carries ten query keys: six anchors (scope_id, cluster_id,
// workload_object_id, namespace, image_ref, and source_digest), of which the
// handler requires at least one; outcome and drift_kind, optional equality
// filters; after_correlation_id, the keyset cursor a truncated page hands
// back; and limit, which defaults to 50 here and which the handler requires
// and bounds to 1..200 -- a limit of 0, -1, or 500 is a 400, not a clamp.
// Dropping one is not uniformly loud: losing limit 400s every request, losing
// an anchor 400s only the caller whose sole anchor it was and silently widens
// everyone else's page, losing outcome or drift_kind returns 200 over every
// outcome or drift kind, and losing after_correlation_id returns 200 from the
// first page again.
//
// limit honours only a Go number. The string "25" falls back to 50, so a
// client that stringifies the number gets a 50-row page rather than an error.
//
// The live object tools (live_tools.go, live_routes.go) map
// list_kubernetes_resources to GET /api/v0/kubernetes/resources,
// count_kubernetes_resources to GET /api/v0/kubernetes/resources/summary, and
// get_kubernetes_topology to GET /api/v0/kubernetes/topology/{object_id}.
// The list and count tools send every shared filter key (cluster_id,
// environment, image_ref, kind, label, namespace, node_name, q, repo_id,
// service_account, workload_id) and limit, defaulting limit to 50; the list
// adds the opaque cursor and the count adds group_by plus optional offset. The
// topology tool path-escapes object_id, because live object ids can contain
// '/', and sends cluster_id plus optional limit (1-100, default 25) and offset
// (0-1000, default 0).
package kubernetestools
