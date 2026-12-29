// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

var heartbeatDerivedScannerClaimQuery = strings.Replace(
	heartbeatWorkflowClaimQuery, scannerDerivedClaimAuthority,
	scannerDerivedHeartbeatAuthority, 1,
)

// heartbeatDerivedScannerClaim locks the canonical source and authority
// vector before the existing workflow claim. A caller already in a transaction
// keeps those locks through its own commit; a standalone heartbeat owns one
// short transaction for the same ordering.
func (s *WorkflowControlStore) heartbeatDerivedScannerClaim(
	ctx context.Context, mutation workflow.ClaimMutation, leaseTTL time.Duration,
) error {
	if s.beginner != nil {
		tx, err := s.beginner.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin derived scanner heartbeat: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()
		if err := heartbeatDerivedScannerClaimInTx(ctx, tx, mutation, leaseTTL); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit derived scanner heartbeat: %w", err)
		}
		committed = true
		return nil
	}
	tx, ok := s.database.(db.Transaction)
	if !ok {
		return fmt.Errorf("derived scanner heartbeat requires a transaction")
	}
	return heartbeatDerivedScannerClaimInTx(ctx, tx, mutation, leaseTTL)
}

func heartbeatDerivedScannerClaimInTx(ctx context.Context, tx db.Transaction,
	mutation workflow.ClaimMutation, leaseTTL time.Duration,
) error {
	if _, err := lockScannerAttemptAuthority(ctx, tx, mutation.WorkItemID,
		mutation.ClaimID, mutation.FencingToken, mutation.OwnerID); err != nil {
		return err
	}
	return NewWorkflowControlStore(tx).execClaimMutation(ctx, claimOpHeartbeat, mutation,
		heartbeatDerivedScannerClaimQuery,
		mutation.ObservedAt.UTC().Add(leaseTTL))
}

// Folded from control_scanner_claim_guard_sql.go (Wave 1A file-count consolidation).
// scannerDerivedClaimAuthority is shared by generic heartbeat and completion.
// A generic heartbeat cannot advance derived work before its result receipt;
// DerivedScannerImage routes heartbeat through the source-first protected path.
// Completion accepts only the exact same-transaction protected scan receipt.
const scannerDerivedClaimAuthority = `
      AND (
        (item.authorization_scope_id = ''
         AND item.scope_id NOT LIKE 'image://derived/%')
        OR EXISTS (
          SELECT 1 FROM scanner_image_scan_results AS result
          JOIN scanner_image_target_attempts AS attempt
            ON attempt.work_item_id = result.work_item_id
           AND attempt.binding_id = result.binding_id
           AND attempt.scan_scope_id = result.scan_scope_id
          WHERE result.work_item_id = item.work_item_id
            AND item.authorization_scope_id <> ''
            AND item.scope_id LIKE 'image://derived/%'
            AND result.scan_scope_id = item.scope_id
            AND result.scan_generation_id = item.generation_id
            AND result.claim_id = $5
            AND result.claim_fencing_token = $3
            AND result.claim_owner_id = $4
        )
      )
`

// scannerDerivedHeartbeatAuthority is substituted only after the protected
// source-first authorization function has locked every current witness in the
// same transaction. It never grants generic derived completion.
const scannerDerivedHeartbeatAuthority = `
      AND item.authorization_scope_id <> ''
      AND item.scope_id LIKE 'image://derived/%'
`
