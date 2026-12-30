// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ClassifyFanOutReadError wraps a statement-timeout failure (SQLSTATE 57014) or
// a context deadline in contractsupply.ErrFanOutReadTimeout.
func ClassifyFanOutReadError(err error) error {
	var pgErr *pgconn.PgError
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &pgErr) && pgErr.Code == "57014") {
		return fmt.Errorf("%w: %w", contractsupply.ErrFanOutReadTimeout, err)
	}
	return fmt.Errorf("find supply chain impact holders: %w", err)
}

// ClaimedAtValue returns the intent's claim time in UTC, or the zero time
// when the intent was never claimed.
func ClaimedAtValue(intent reducercontract.Intent) time.Time {
	if intent.ClaimedAt == nil {
		return time.Time{}
	}
	return intent.ClaimedAt.UTC()
}

// UniqueNonEmptyStrings trims and deduplicates values, dropping blanks and
// keeping first-seen order.
func UniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// FindInFlightSupplyChainImpactScopesQuery returns the scopes, other than
// the asking one ($1), whose supply_chain_impact item at the scope's active
// generation is claimed or running. The shipped marker-free read derives
// from this statement so the two cannot drift.
const FindInFlightSupplyChainImpactScopesQuery = `
SELECT DISTINCT work.scope_id
FROM fact_work_items AS work
JOIN ingestion_scopes AS scope
  ON scope.scope_id = work.scope_id
 AND scope.active_generation_id = work.generation_id
WHERE work.stage = 'reducer'
  AND work.domain = 'supply_chain_impact'
  AND work.status IN ('claimed', 'running')
  AND work.scope_id <> $1
ORDER BY work.scope_id
`

// GenerationFreshnessSQL reads the scope's active generation and the
// intent generation's status and activation order. The root package aliases
// this statement instead of keeping a second copy.
const GenerationFreshnessSQL = `
SELECT scope.active_generation_id,
       intent_generation.status,
       COALESCE(
           (intent_generation.ingested_at, intent_generation.generation_id)
               > (active_generation.ingested_at, active_generation.generation_id),
           false
       ) AS intent_is_newer
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS intent_generation
       ON intent_generation.generation_id = $2
      AND intent_generation.scope_id = scope.scope_id
LEFT JOIN scope_generations AS active_generation
       ON active_generation.generation_id = scope.active_generation_id
      AND active_generation.scope_id = scope.scope_id
WHERE scope.scope_id = $1
`

// NewGenerationFreshnessCheck returns the generation freshness check over
// database: true when the generation is the scope's active one (or the
// scope is unknown), a GenerationNotYetActiveError when it is still
// pending, and false for superseded, failed, or pruned generations.
func NewGenerationFreshnessCheck(database db.ExecQueryer) reducercontract.GenerationFreshnessCheck {
	return func(ctx context.Context, scopeID, generationID string) (bool, error) {
		rows, err := database.QueryContext(ctx, GenerationFreshnessSQL, scopeID, generationID)
		if err != nil {
			return false, fmt.Errorf("query active generation for scope %s: %w", scopeID, err)
		}
		defer func() { _ = rows.Close() }()

		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return false, fmt.Errorf("query active generation for scope %s: %w", scopeID, err)
			}
			return true, nil
		}

		var (
			activeGenID   sql.NullString
			intentStatus  sql.NullString
			intentIsNewer bool
		)
		if err := rows.Scan(&activeGenID, &intentStatus, &intentIsNewer); err != nil {
			return false, fmt.Errorf("scan active generation for scope %s: %w", scopeID, err)
		}

		if !activeGenID.Valid {
			if intentStatus.Valid && intentStatus.String == string(scope.GenerationStatusPending) {
				return false, reducercontract.GenerationNotYetActiveError{
					ScopeID:      scopeID,
					GenerationID: generationID,
				}
			}
			if !intentStatus.Valid || intentStatus.String == string(scope.GenerationStatusFailed) ||
				intentStatus.String == string(scope.GenerationStatusSuperseded) {
				return false, nil
			}
			return true, nil
		}
		if activeGenID.String == generationID {
			return true, nil
		}
		if intentStatus.Valid && intentStatus.String == string(scope.GenerationStatusPending) && intentIsNewer {
			return false, reducercontract.GenerationNotYetActiveError{
				ScopeID:            scopeID,
				GenerationID:       generationID,
				ActiveGenerationID: activeGenID.String,
			}
		}
		return false, nil
	}
}
