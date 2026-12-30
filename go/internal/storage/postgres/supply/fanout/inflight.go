// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factwrite "github.com/eshu-hq/eshu/go/internal/contract/fact/write"
)

// MarkSupplyChainImpactFanOutOwedQuery sets the owed marker on the calling pass's
// own item, inside the writer's transaction, fenced exactly like an
// acknowledgement. $1 work item id, $2 lease owner, $3 last attempt. Zero rows
// means the lease is gone: the writer rolls back, so a zombie pass cannot commit.
// The marker is the constant true, so the item payload does not grow with the
// number of CVEs changed.
const MarkSupplyChainImpactFanOutOwedQuery = `
UPDATE fact_work_items
SET payload = jsonb_set(payload, '{` + contractsupply.PayloadKeyFanOutOwed + `}', 'true'::jsonb, TRUE)
WHERE work_item_id = $1
  AND stage = 'reducer'
  AND lease_owner = $2
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $3
`

// OwedRecorder returns the recorder the writer runs inside its transaction for
// the calling pass's own item.
func (s SupplyChainImpactFanOutStore) OwedRecorder(intent reducercontract.Intent) contractsupply.FanOutOwedRecorder {
	return SupplyChainImpactOwedRecorder{
		WorkItemID: intent.IntentID,
		LeaseOwner: s.LeaseOwner,
		ClaimedAt:  pgshared.ClaimedAtValue(intent),
	}
}

// SupplyChainImpactOwedRecorder carries the claimed item identity the owed marker stamps.
type SupplyChainImpactOwedRecorder struct {
	WorkItemID string
	LeaseOwner string
	ClaimedAt  time.Time
}

// RecordFanOutOwed marks the item inside the writer's transaction. A lost lease
// is a retryable failure: the rows roll back with it and the queue retries.
func (r SupplyChainImpactOwedRecorder) RecordFanOutOwed(ctx context.Context, exec factwrite.Execer) error {
	result, err := exec.ExecContext(ctx, MarkSupplyChainImpactFanOutOwedQuery, r.WorkItemID, r.LeaseOwner, r.ClaimedAt)
	if err != nil {
		return fmt.Errorf("mark supply chain impact fan-out owed: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark supply chain impact fan-out owed rows affected: %w", err)
	}
	if affected == 0 {
		return contractsupply.RetryableFanOutError(fmt.Errorf(
			"mark supply chain impact fan-out owed: lease on %q is no longer held", r.WorkItemID))
	}
	return nil
}
