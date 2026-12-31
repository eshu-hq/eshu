// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const priorChainFactsPresentQuery = `
SELECT g.generation_id
FROM unnest($2::text[]) AS g(generation_id)
WHERE EXISTS (
	SELECT 1
	FROM fact_records f
	WHERE f.scope_id = $1
	  AND f.generation_id = g.generation_id
)
`

// VerifyPriorChainFactsPresent checks in one short-circuiting EXISTS query
// (O(len(priorIDs)) index probes, stopping at the first matching tuple per
// generation without scanning all base rows or reading payload bytes) that
// every prior generation in priorIDs still has at least one row in
// fact_records. If a base full or intermediate link's facts were drained or
// pruned without a retention event, fast-path projection fails closed with
// DeltaBaseMissingError instead of writing a partial overlay.
func VerifyPriorChainFactsPresent(
	ctx context.Context,
	database db.Queryer,
	scopeID string,
	priorIDs []string,
) (bool, error) {
	if len(priorIDs) == 0 {
		return true, nil
	}
	rows, err := database.QueryContext(ctx, priorChainFactsPresentQuery, scopeID, priorIDs)
	if err != nil {
		return false, fmt.Errorf("verify delta chain prior facts present: %w", err)
	}
	defer func() { _ = rows.Close() }()

	present := make(map[string]struct{}, len(priorIDs))
	for rows.Next() {
		var genID string
		if scanErr := rows.Scan(&genID); scanErr != nil {
			return false, fmt.Errorf("scan delta chain prior facts present: %w", scanErr)
		}
		present[strings.TrimSpace(genID)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate delta chain prior facts present: %w", err)
	}
	for _, wantID := range priorIDs {
		if _, ok := present[wantID]; !ok {
			return false, nil
		}
	}
	return true, nil
}

// EnsureFastPathPriorFactsPresent verifies every prior link in chain still has
// facts in fact_records, recording metrics and returning DeltaBaseMissingError
// when a base full or intermediate link's rows were drained.
func EnsureFastPathPriorFactsPresent(
	ctx context.Context,
	database db.Queryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	scopeID, generationID string,
	chain []deltachain.Link,
	commits deltachain.Commits,
	deltaFactCount int,
) error {
	present, err := VerifyPriorChainFactsPresent(ctx, database, scopeID, deltachain.PriorGenerationIDs(chain))
	if err != nil {
		RecordDecision(ctx, instruments, logger, scopeID, generationID, commits, projector.DeltaUnionResolveFailed, 0, deltaFactCount, 0)
		return err
	}
	if !present {
		RecordRefused(ctx, instruments, logger, scopeID, generationID, commits, deltaFactCount)
		return deltachain.BaseMissing(scopeID, generationID, commits)
	}
	return nil
}
