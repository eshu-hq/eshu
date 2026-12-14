// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// trackingClaimSupersededOutcome is the eshu_dp_graph_bridge_writes_total
// outcome for tracking rows a later claim took before this write released.
// The closed outcome set has no claim-superseded value yet, so it counts as
// fence_rejected beside the rows the claim never took; the completion log
// splits the two reasons.
const trackingClaimSupersededOutcome = telemetry.SupplyChainGraphOutcomeFenceRejected

// trackingOutcome counts the tracking rows a TRACKED_BY write did not apply,
// by reason. Both stay zero when the executor reports no counted writes.
type trackingOutcome struct {
	// NotClaimed counts rows whose WorkItem was absent or carried another
	// fence at claim time.
	NotClaimed int
	// ClaimSuperseded counts claimed rows whose claim a later writer took
	// before this write's release.
	ClaimSuperseded int
}

// trackIncidents writes the TRACKED_BY sets of rows under one fresh claim:
// claim the WorkItems that carry each row's fence, read the active
// incidents only after the claim returns, rebuild each row, and write it
// under the same claim. The claim is 130 bits from crypto/rand, fresh per
// call, so a retried attempt never reuses an earlier attempt's claim.
// fenceGeneration is the fence default for a row without one: the work item
// write's generation for W, empty for R. It records the
// incident_work_item_tracking family once and returns the write's stats.
func (p *Projector) trackIncidents(ctx context.Context, scopeID, generationID string, rows []pgworkitem.CurrentItem, fenceGeneration string, built BuildStats, start time.Time) (WriteStats, error) {
	if len(rows) == 0 {
		return WriteStats{}, nil
	}
	claimRows, _ := BuildTracking(rows, fenceGeneration, nil)
	claim := rand.Text()
	claimed, err := p.Writer.ClaimIncidentTracking(ctx, claimRows, claim)
	if err != nil {
		p.Instruments.RecordGraphBridgeWrites(ctx, FamilyIncidentTracking, telemetry.SupplyChainGraphOutcomeFailed, 1)
		return WriteStats{}, fmt.Errorf("claim incident work item tracking: %w", err)
	}
	index, err := p.incidentIndex(ctx, rows)
	if err != nil {
		return WriteStats{}, err
	}
	tracking, trackStats := BuildTracking(rows, fenceGeneration, index)
	built.Edges += trackStats.Edges
	built.AmbiguousSkipped += trackStats.AmbiguousSkipped
	written, err := p.Writer.WriteIncidentTracking(ctx, tracking, claim)
	if err != nil {
		p.Instruments.RecordGraphBridgeWrites(ctx, FamilyIncidentTracking, telemetry.SupplyChainGraphOutcomeFailed, 1)
		return WriteStats{}, fmt.Errorf("write incident work item tracking: %w", err)
	}
	var outcome trackingOutcome
	if claimed.Counted {
		outcome.NotClaimed = max(len(claimRows)-claimed.Claimed, 0)
		outcome.ClaimSuperseded = max(claimed.Claimed-written.TrackingReleased, 0)
	}
	p.record(ctx, FamilyIncidentTracking, scopeID, generationID, len(tracking), 0, built, written, outcome, start)
	return written, nil
}
