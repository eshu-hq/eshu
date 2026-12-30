// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package assets projects committed observability.* scope generations into the
// indexed Postgres observability_assets_current read model (migration 474,
// #12235).
//
// [Projector.Project] decodes every observability fact through the typed
// [schemadecode] seams, quarantines malformed payloads as input_invalid without
// dropping valid assets, extracts allowlisted structural metadata (never raw
// log bodies, trace spans, credentials, or webhook secrets), and delegates
// transactional batched upsert, tombstone delete, and complete-generation
// stale-row pruning to [observabilityassets.Store]. [Projector.ProbeScope]
// passes the #12436 zero-refresh probe (prior rows and superseded
// generation) through to the store.
package assets
