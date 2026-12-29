// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package accepted

import "context"

// RelationshipGenerationActiveLookup reports whether a relationship generation
// is currently active (published) in Postgres. It backs the repo-dependency
// graph-projection authority gate so the graph runner cannot project edges for
// a generation the Postgres relationship read models do not yet expose.
//
// A non-nil error is treated by the gate as "not active" (fail safe): a
// transient lookup failure must never let graph edges publish ahead of the
// Postgres generation swap.
type RelationshipGenerationActiveLookup func(generationID string) (bool, error)

// RelationshipGenerationsCompleteLookup reports whether every active scope's
// current relationship generation is active (published) in Postgres. It backs
// the workload and deployable-unit correlation input gates: those loaders
// merge a generation-pinned own-scope resolved read with a by-repos read over
// foreign scopes, and the own-generation check cannot see a foreign scope
// whose resolution retired or has not activated yet (#6184). Succeeding on
// that partial merged input is never reopened, so the load defers until the
// corpus-wide resolved set is complete.
//
// A non-nil error is treated by the gate as "not complete" (fail safe), same
// as RelationshipGenerationActiveLookup.
//
// The lookup takes the caller's context (#6730): fence evaluations run
// inside request-scoped handler passes, so cancellation must propagate to
// the Postgres read instead of leaking it past the request on
// context.Background. A nil lookup keeps the gate open for test wiring.
type RelationshipGenerationsCompleteLookup func(ctx context.Context) (bool, error)

// RelationshipGenerationsIncompleteScopesLookup lists the active scope IDs
// whose current relationship generation is not complete (retired-or-pending
// with live resolution work, or missing with live work). It backs the
// holding-scope IDs on fence deferrals. Best-effort: a lookup error is
// ignored by the gate and the deferral simply omits the holder list.
type RelationshipGenerationsIncompleteScopesLookup func(ctx context.Context) ([]string, error)
