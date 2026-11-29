// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rollup owns the reducer side runner (Maintainer) that keeps the
// precomputed advisory_catalog_rollup read model current (#11492).
//
// Maintainer acquires a cluster-wide single-owner partition lease
// (Domain = "advisory_catalog_rollup", partition 0 of 1) via IntentStore,
// always releases the lease on tick exit, runs initial backfill and periodic
// full-resweep backstops, drains advisory_catalog_dirty_scopes incrementally,
// and logs/retries transient errors with bounded backoff without ever failing
// reducer.Service.Run.
package rollup
