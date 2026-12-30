// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// enqueueMissingHolder creates the holder's supply_chain_impact item when its
// active generation has none (the projector enqueues one only when the
// generation's own facts name a trigger). A holder with no active generation is
// reported as no_active_generation. An insert that conflicts means an item
// appeared after the reopen's read (a concurrent enqueue, so it is queued) or
// sits in a state the reopen does not read (failed or superseded); both are
// reported as a no-op. The enqueued item stamps the origin without its CVE set:
// this may be the generation's establishing pass, which must derive the whole
// finding set, so it always runs full.
func (s SupplyChainImpactFanOutStore) enqueueMissingHolder(
	ctx context.Context,
	holderScopeID string,
	origin contractsupply.FanOutOrigin,
	now time.Time,
) (contractsupply.FanOutOutcome, error) {
	rows, err := s.DB.QueryContext(ctx, activeGenerationSupplyChainImpactQuery, holderScopeID)
	if err != nil {
		return "", fmt.Errorf("read supply chain impact holder generation: %w", err)
	}
	var generationID string
	if rows.Next() {
		if err := rows.Scan(&generationID); err != nil {
			_ = rows.Close()
			return "", fmt.Errorf("scan supply chain impact holder generation: %w", err)
		}
	}
	closeErr := rows.Close()
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate supply chain impact holder generation: %w", err)
	}
	if closeErr != nil {
		return "", fmt.Errorf("close supply chain impact holder generation: %w", closeErr)
	}
	if strings.TrimSpace(generationID) == "" {
		return contractsupply.FanOutNoActiveGeneration, nil
	}
	withoutCVEs := origin
	withoutCVEs.CVEIDs = nil
	encoded, err := contractsupply.FanOutStampJSON(withoutCVEs)
	if err != nil {
		return "", fmt.Errorf("marshal supply chain impact fan-out stamp: %w", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return "", fmt.Errorf("decode supply chain impact fan-out stamp: %w", err)
	}
	itemPayload := map[string]any{contractsupply.PayloadKeyFanOutOrigin: payload}
	if origin.Stage2B1Backfill {
		itemPayload[stage2b1BackfillPayloadKey] = true
	}
	inserted, err := pgshared.EnqueueReducerBatch(ctx, s.DB, s.LeaseOwner, []projectorcontract.ReducerIntent[reducercontract.Domain]{{
		ScopeID:      holderScopeID,
		GenerationID: generationID,
		Domain:       reducercontract.DomainSupplyChainImpact,
		EntityKey:    "supply_chain_impact:" + holderScopeID,
		Reason:       "supply chain impact holder re-derivation after " + origin.SourceScopeID + " changed a finding",
		SourceSystem: "reducer",
		Payload:      itemPayload,
	}}, now)
	if err != nil {
		return "", fmt.Errorf("enqueue supply chain impact holder: %w", err)
	}
	if inserted > 0 {
		return contractsupply.FanOutEnqueued, nil
	}
	if origin.Stage2B1Backfill {
		// Concurrent enqueue may have won the unique index before Stage2B1Backfill
		// was stamped; re-stamp via ReopenSupplyChainImpactHolderQuery so IsCutoverReady cannot bypass it.
		if _, _, stampErr := s.reopenExistingHolderStage2B1(ctx, holderScopeID, origin, now); stampErr != nil {
			return "", stampErr
		}
	}
	return contractsupply.FanOutPendingNoop, nil
}

func (s SupplyChainImpactFanOutStore) reopenExistingHolderStage2B1(
	ctx context.Context, holderScopeID string, origin contractsupply.FanOutOrigin, now time.Time,
) (int, int64, error) {
	stamp, err := contractsupply.FanOutStampJSON(origin)
	if err != nil {
		return 0, 0, fmt.Errorf("marshal stage2b1 fan-out stamp: %w", err)
	}
	cves, bounded, err := FanOutChangeArgs(origin.CVEIDs)
	if err != nil {
		return 0, 0, err
	}
	rows, err := s.DB.QueryContext(ctx, ReopenSupplyChainImpactHolderQuery(),
		holderScopeID, now, string(stamp), recovery.UnsafeReplayFailureClasses(), cves, bounded, true)
	if err != nil {
		return 0, 0, fmt.Errorf("stamp stage2b1 backfill holder: %w", err)
	}
	_ = rows.Close()
	return 0, 0, rows.Err()
}
