// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

// Reducer content search index finalizer (#9964). The reducer builds the
// deferred content substring (pg_trgm) indexes after the queue drains when no
// bootstrap-index run is there to finalize them.
const (
	// SpanContentSearchIndexFinalize wraps one build attempt: the non-waiting
	// claim, the index build, ANALYZE, and the ready publication. It is opened
	// only after the trigger holds and the maintenance gate admits the pass, so
	// ready and waiting polls emit no span. Attributes carry the closed outcome
	// and reason only.
	SpanContentSearchIndexFinalize = "content_search_index.finalize"
)
