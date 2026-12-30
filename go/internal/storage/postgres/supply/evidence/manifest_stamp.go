// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// recordManifestTriggerCompletedQuery stamps the calling marker pass's own
// work item with {at, baseline_generation_id} under
// contractsupply.PayloadKeyManifestTriggerCompleted (#9874 ruling D1). It is
// fenced exactly like recordSupplyChainImpactFanOutStateQuery and the
// acknowledgement: the lease owner, a live lease, and the attempt it claimed,
// so a pass that lost its lease stamps nothing. It replaces the one key and
// keeps every other payload key, and ReopenHolder touches only the fan-out
// origin key, so a later reopen of the item keeps the stamp. $1 now, $2 work
// item id, $3 lease owner, $4 last attempt, $5 baseline generation id.
const recordManifestTriggerCompletedQuery = `
UPDATE fact_work_items
SET payload = payload || jsonb_build_object('` + contractsupply.PayloadKeyManifestTriggerCompleted + `',
                  jsonb_build_object('at', $1::timestamptz, 'baseline_generation_id', $5::text)),
    updated_at = $1
WHERE work_item_id = $2
  AND stage = 'reducer'
  AND lease_owner = $3
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $4
`

// RecordManifestTriggerCompleted implements the completion stamp of
// contractsupply.ManifestDependencyGenerationReader. It fails when the lease
// is no longer held, so the pass is retried rather than recorded as complete.
func RecordManifestTriggerCompleted(
	ctx context.Context,
	h pgshared.FanOutHandles,
	intent reducercontract.Intent,
	baselineGenerationID string,
) error {
	if h.DB == nil {
		return errors.New("supply chain impact fan-out database is required")
	}
	result, err := h.DB.ExecContext(ctx, recordManifestTriggerCompletedQuery,
		fanOutNow(h), intent.IntentID, h.LeaseOwner, pgshared.ClaimedAtValue(intent), baselineGenerationID)
	if err != nil {
		return fmt.Errorf("record supply chain impact manifest trigger completion: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record supply chain impact manifest trigger completion rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("record supply chain impact manifest trigger completion: lease on %q is no longer held", intent.IntentID)
	}
	return nil
}

// FindInFlightNonMarkerScopesQuery is findInFlightSupplyChainImpactScopesQuery
// with the in-flight manifest markers left out, derived from the shipped
// constant so the two cannot drift
// (TestFindInFlightNonMarkerScopesQueryDerivesFromTheInFlightQuery). A marker
// item carries payload trigger=manifest_dependency; it loads no evidence and
// writes no findings, so it is never a holder, and flagging it would re-pend it
// at its ack: two markers in flight would flag each other forever, and a
// findings fan-out would keep every marker running between bulk events
// (#10972). Both fan-outs, the marker's and the findings pass's, read this
// query. The predicate is a residual filter on the in-flight rows the same
// index scan already returns.
var FindInFlightNonMarkerScopesQuery = strings.Replace(pgshared.FindInFlightSupplyChainImpactScopesQuery,
	"ORDER BY work.scope_id",
	"  AND COALESCE(work.payload->>'"+contractsupply.PayloadKeyTrigger+"', '') <> '"+contractsupply.TriggerManifestDependency+"'\nORDER BY work.scope_id", 1)

// FindInFlightNonMarkerScopes implements the marker-free in-flight read of
// contractsupply.SupplyChainImpactFanOut and
// contractsupply.ManifestDependencyGenerationReader, under one bounded
// read-only transaction and timeout like the holder read.
func FindInFlightNonMarkerScopes(ctx context.Context, reader pgshared.ScopeIDReader, ownScopeID string) ([]string, error) {
	return reader.ReadScopeIDs(ctx, FindInFlightNonMarkerScopesQuery, ownScopeID)
}

// fanOutNow returns the handles' clock in UTC, or the wall clock when unset.
func fanOutNow(h pgshared.FanOutHandles) time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}
