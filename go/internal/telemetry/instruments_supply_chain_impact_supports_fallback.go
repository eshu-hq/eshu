// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// Pause reasons returned by StableKeyFillLimits.PauseReason (#12921). The
// fill loops that counted them are deleted; the values stay because the
// shared pause contract and the live retraction sweep still log them.
const (
	// SupplyChainImpactStableKeyFillPauseReplayLag is a pause for replica lag.
	SupplyChainImpactStableKeyFillPauseReplayLag = "replay_lag"
	// SupplyChainImpactStableKeyFillPauseFreeDisk is a pause for low disk.
	SupplyChainImpactStableKeyFillPauseFreeDisk = "free_disk"
	// SupplyChainImpactStableKeyFillPauseDiskUnreadable is a pause for an unreadable disk reading.
	SupplyChainImpactStableKeyFillPauseDiskUnreadable = "disk_unreadable"
	// SupplyChainImpactStableKeyFillPauseIndexBuild is a pause for a running index build.
	SupplyChainImpactStableKeyFillPauseIndexBuild = "index_build"
)

// SupplyChainImpactStableKeyFillPauseProbeError is a pause because a pause
// condition could not be read.
const SupplyChainImpactStableKeyFillPauseProbeError = "probe_error"

// registerSupplyChainImpactStoredKeyFallbackInstrument registers
// eshu_dp_supply_chain_impact_stored_key_fallback_total (#11415): the stored
// findings the impact writer read through the fact_records primary-key fallback
// because the support's own stable_fact_key was NULL, counted at commit. It is the
// meter for the cold pre-350 reads accepted instead of a one-shot fill: a support
// written before migration 350 pays one fact_records probe per read until a real
// change rewrites it. No label carries a scope, repository, canonical key or CVE.
func registerSupplyChainImpactStoredKeyFallbackInstrument(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactStoredKeyFallback, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_stored_key_fallback_total",
		metric.WithDescription("Stored supply-chain impact findings the writer read through the fact_records primary-key fallback because the support's stable_fact_key was NULL (a support written before migration 350 that no change has rewritten). Each row costs one fact_records probe whether or not the fact row supplied a key; rows with no key anywhere also count in eshu_dp_supply_chain_impact_stored_key_missing_total. Counted when the writer transaction commits. No labels. It falls toward 0 as real changes rewrite the supports; a steady rate means cold reads are being accepted, not that findings are wrong."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactStoredKeyFallback counter: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactStoredKeyFallback counts stored findings read through the
// fact_records fallback. It carries no label, ignores a zero or negative count,
// and is safe on a nil receiver and on an Instruments that did not register the
// counter.
func (i *Instruments) RecordSupplyChainImpactStoredKeyFallback(ctx context.Context, rows int64) {
	if i == nil || i.SupplyChainImpactStoredKeyFallback == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactStoredKeyFallback.Add(ctx, rows)
}
