// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package content is the content writer store: it persists repository
// content materializations into the Postgres content tables (files,
// entities, references, fingerprints, repository refs, and config
// artifacts), maintains ref delta bases, and counts content-policy raw
// rows. It is a clean leaf of storage/postgres with no upward or
// parent-package imports. The parent package keeps compatibility aliases
// for existing callers. Content search index lifecycle stays in the
// parent package with the schema lane.
//
// [ContentWriter] writes one materialization as upserts guarded so an
// unchanged replay (only indexed_at differs) leaves row versions
// untouched, reaps stale entities and fingerprints on full snapshots,
// and derives infra inventory plus config artifacts after the write.
// [ContentStore] is the single-row batch twin of the writer's upserts.
// [RefDeltaStore] records per-ref file deltas and delta bases used to
// skip unchanged ref scans. [ContentPolicyRawRowsStore] counts verbatim
// credential lines in stored rows for the exposure gauge.
package content
