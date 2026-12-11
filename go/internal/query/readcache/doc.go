// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readcache provides scope-safe singleflight request coalescing and
// bounded short-TTL in-memory HTTP read caching for allowlisted query API
// route families (security, cloud_resources, supply_chain, and status).
//
// Eligibility is fail-closed: only GET requests matching a registered ServeMux
// pattern in the four allowlisted families and not negotiating
// text/event-stream enter the cache. Cache keys are length-prefixed SHA-256
// digests over the full authorization context (mode, tenant, workspace,
// subject class, policy revision hash, scope/repository grants, and
// permission-catalog enforcement), the matched route pattern, escaped path,
// canonicalized query parameters, and response envelope negotiation.
//
// Responses are cached only when the downstream handler returns HTTP 200 OK
// with a JSON media type (application/json or *+json), no Set-Cookie header,
// no downstream Cache-Control: no-store, no request Cache-Control: no-store,
// no panic or hijack, and a payload within MaxEntryBytes and MaxBytes.
//
// Concurrent identical misses coalesce onto a single refcounted backend fetch
// whose context detaches individual caller cancellations (bounded by
// BackendFetchTimeout) so one client disconnecting receives 499 without
// aborting sibling waiters, while all waiters disconnecting cancels the
// backend fetch cleanly.
//
// Successful 2xx POST /api/v0/supply-chain/impact/suppressions mutations purge
// the supply_chain family and advance its purge epoch so in-flight pre-purge
// fetches cannot repopulate stale payloads.
package readcache
