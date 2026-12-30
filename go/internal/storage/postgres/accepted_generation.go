// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	crossrepo "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

// resolutionProducerStateSQL reads the scope's active generation, the
// generation's relationship_generations status, and the newest
// deployment_mapping work item of one scope generation (#7597). It runs only
// when an own-gate consumer already defers, and every read is an index scan:
// ingestion_scopes_pkey, relationship_generations_pkey, and
// fact_work_items_scope_generation_idx (scope_id, generation_id, ...),
// filtering the generation's few reducer rows on stage and domain. Evidence:
// (#7597).
const resolutionProducerStateSQL = `
SELECT COALESCE(s.active_generation_id, ''),
       COALESCE(w.work_item_id, ''), COALESCE(w.status, ''), COALESCE(w.failure_class, ''),
       COALESCE(rg.status, '')
FROM ingestion_scopes AS s
LEFT JOIN relationship_generations AS rg
  ON rg.generation_id = $2
 AND rg.scope = s.scope_id
LEFT JOIN LATERAL (
    SELECT d.work_item_id, d.status, d.failure_class
    FROM fact_work_items AS d
    WHERE d.scope_id = s.scope_id
      AND d.generation_id = $2
      AND d.stage = 'reducer'
      AND d.domain = 'deployment_mapping'
    ORDER BY d.updated_at DESC, d.work_item_id DESC
    LIMIT 1
) AS w ON TRUE
WHERE s.scope_id = $1
`

// NewResolutionProducerLookup reads the own-gate producer state the
// deployable-unit and workload consumers consult when their own relationship
// generation is inactive (crossrepo.EvaluateOwnGate). A missing scope row
// reads as an empty state, which the gate treats as "scope moved on" and
// defers. A query error is returned for the gate to classify.
func NewResolutionProducerLookup(database db.Queryer) crossrepo.ProducerLookup {
	return func(ctx context.Context, scopeID, generationID string) (crossrepo.ProducerState, error) {
		rows, err := database.QueryContext(ctx, resolutionProducerStateSQL, scopeID, generationID)
		if err != nil {
			return crossrepo.ProducerState{}, fmt.Errorf("query resolution producer state: %w", err)
		}
		defer func() { _ = rows.Close() }()
		var state crossrepo.ProducerState
		if rows.Next() {
			if err := rows.Scan(
				&state.ScopeActiveGenerationID, &state.WorkItemID, &state.Status, &state.FailureClass,
				&state.RelationshipGenerationStatus,
			); err != nil {
				return crossrepo.ProducerState{}, fmt.Errorf("scan resolution producer state: %w", err)
			}
		}
		if err := rows.Err(); err != nil {
			return crossrepo.ProducerState{}, fmt.Errorf("iterate resolution producer state: %w", err)
		}
		return state, nil
	}
}

// NewAcceptedGenerationLookup creates an exact bounded-unit acceptance lookup
// backed by shared_projection_acceptance.
//
// Like NewRelationshipGenerationActiveLookup above, the lookup type is
// synchronous by design — per-row acceptance checks run where no request
// context is in scope — so the adapter uses context.Background() for the
// single indexed key read. A lookup error fails safe as not-found, and
// request-scoped cancellation is enforced by the fence and queue layers
// above (#6730).
func NewAcceptedGenerationLookup(database db.ExecQueryer) sharedintent.AcceptedGenerationLookup {
	store := intentsstore.NewSharedProjectionAcceptanceStore(database)
	return func(key sharedintent.AcceptanceKey) (string, bool) {
		generationID, found, err := store.Lookup(
			context.Background(),
			key.ScopeID,
			key.AcceptanceUnitID,
			key.SourceRunID,
		)
		if err != nil {
			return "", false
		}
		return generationID, found
	}
}

// NewAcceptedGenerationPrefetch batches acceptance lookups for a current
// partition slice and returns an in-memory lookup closure for the reducer hot
// path. This keeps the shared runner collector-agnostic while avoiding repeated
// store calls for duplicate bounded-unit keys.
//
// The batch resolves through SharedProjectionAcceptanceStore.LookupBatch:
// one UNNEST/JOIN query per 1000 distinct keys (#7724 1A), replacing the
// former one-Lookup-per-key loop. Per-key found/not-found semantics,
// TrimSpace normalization, and the batch-error-fails-selection contract
// are unchanged.
func NewAcceptedGenerationPrefetch(database db.ExecQueryer) sharedintent.AcceptedGenerationPrefetch {
	store := intentsstore.NewSharedProjectionAcceptanceStore(database)

	return func(ctx context.Context, intents []sharedintent.Row) (sharedintent.AcceptedGenerationLookup, error) {
		keys := make([]sharedintent.AcceptanceKey, 0, len(intents))
		for _, intent := range intents {
			key, ok := intent.AcceptanceKey()
			if !ok {
				continue
			}
			keys = append(keys, key)
		}

		acceptedByKey, err := store.LookupBatch(ctx, keys)
		if err != nil {
			return nil, err
		}

		return func(key sharedintent.AcceptanceKey) (string, bool) {
			key.ScopeID = strings.TrimSpace(key.ScopeID)
			key.AcceptanceUnitID = strings.TrimSpace(key.AcceptanceUnitID)
			key.SourceRunID = strings.TrimSpace(key.SourceRunID)
			generationID, ok := acceptedByKey[key]
			return generationID, ok
		}, nil
	}
}
