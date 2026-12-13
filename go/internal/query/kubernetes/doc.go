// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package kubernetes serves GET /api/v0/kubernetes/correlations, the bounded
// read of reducer-owned Kubernetes workload correlations, and owns the
// Postgres store the supply-chain runtime probe uses to find current
// Kubernetes workloads for an image digest.
//
// Handler requires a limit of 1-200 (a value outside that range is a 400,
// not a clamp) and at least one anchor: scope_id, cluster_id,
// workload_object_id, namespace, image_ref or source_digest. It reads active
// reducer_kubernetes_correlation facts through a WorkloadCorrelationStore;
// PostgresCorrelationStore is the production implementation, and pages with an
// after_correlation_id keyset cursor. A scoped caller's grant binds
// fact.scope_id, and an empty grant returns an empty page without a store
// read. A profile without the capability answers 501, and a handler with no
// store answers 503; neither returns an empty page.
//
// PostgresRuntimeWorkloadStore implements the supply-chain
// KubernetesWorkloadCurrentInventoryFilter port. BuildRuntimeWorkloadQuery
// returns the exact SQL it issues, so root's live performance test can
// EXPLAIN it.
//
// Live Kubernetes objects. GET /api/v0/kubernetes/resources lists
// rows of kubernetes_live_objects_current through a LiveObjectStore
// (PostgresLiveObjectStore in production) with a required limit of 1-200, an
// opaque versioned cursor bound to the filter, and the listed filters.
// repo_id is a two-phase read: RepoLiveObjectBinder resolves the repository
// to exact (cluster_id, object_id) pairs through the graph, then the store
// reads those pairs. GET /api/v0/kubernetes/resources/summary counts the same
// rows grouped by an allowlisted column with bounded limit/offset continuation
// and reports freshness from MAX(observed_at). GET /api/v0/kubernetes/topology/{object_id}
// anchors on the graph node whose uid equals the live object_id and reads six bounded
// neighbor sections through a TopologyReader with configurable section limit
// (1-100, default 25) and offset (0-1000, default 0); each section is capped and
// reports truncation as an omission. Every list, summary, and topology response
// emits canonical pagination.Metadata under pagination. The grant runs inside each hop statement
// before its LIMIT, one ownership rule per neighbor label, and grant_filtered
// is the exact count of distinct neighbors it withheld. The repo and target
// bindings bind the grant the same way, and a grant without the repository
// runs no binding read. Live-object SQL runs
// with pgx.QueryExecModeCacheDescribe so every execution plans with bound
// values and can use the trigram and GIN indexes from migration 471.
//
// LiveEnricher.ForRepository is the cross-domain seam other answers use to
// attach the live objects a repository deploys: one RepoLiveObjectBinder read
// and at most one keyed LookupLiveObjects, bounded to LiveEnrichmentMaxObjects
// and filtered by the GrantFromAccess grant. It returns a LiveSection whose
// status explains an empty result; a read failure returns a read_failed
// section with the wrapped cause, and callers keep serving their own answer.
// LiveEnricher.ForGraphTarget does the same for a resolved CloudResource or
// DNSRecord through a TargetLiveObjectBinder: TargetBindingCypherFor reverses
// the #12231 BACKED_BY, EXPOSED_VIA and READS_REMOTE_SECRET bridges, one
// uid-anchored statement per bridge.
//
// Capability and Support declare the route's capability row once:
// internal/query/contract registers Support() for production and
// main_test.go registers it for this package's own tests.
//
// The package moved out of the root query package for #6642. Root keeps
// KubernetesHandler, PostgresKubernetesRuntimeWorkloadStore and both store
// constructors in kubernetes_alias.go for cmd/api, cmd/mcp-server and the
// supply-chain port assertion until the #6642 alias sweep.
//
// A failed store read never echoes the backend error: a stale or timed-out
// reader answers the retryable 503, a client cancel 499, and anything else a
// fixed 500 with the error recorded on the handler span (#7674).
package kubernetes
