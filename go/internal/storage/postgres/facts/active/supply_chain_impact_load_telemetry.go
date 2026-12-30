// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/metric"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// recordLoad emits the per-statement instruments and, when
// the foreign-key guard returned rows, a WARN line naming the drifted kinds.
func recordLoad(
	ctx context.Context,
	env Env,
	filter contractsupply.SupplyChainImpactFactFilter,
	stats contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) {
	if env.Instruments != nil {
		for _, branch := range stats.Branches {
			attrs := metric.WithAttributes(telemetry.AttrBranch(branch.Branch))
			if env.Instruments.SupplyChainImpactActiveEvidenceBranchDuration != nil {
				env.Instruments.SupplyChainImpactActiveEvidenceBranchDuration.Record(ctx, branch.Duration.Seconds(), attrs)
			}
			if env.Instruments.SupplyChainImpactActiveEvidenceBranchRows != nil {
				env.Instruments.SupplyChainImpactActiveEvidenceBranchRows.Add(ctx, int64(branch.Rows), attrs)
			}
			if branch.PayloadBytes > 0 && env.Instruments.SupplyChainImpactActiveEvidencePayloadBytes != nil {
				env.Instruments.SupplyChainImpactActiveEvidencePayloadBytes.Record(ctx, branch.PayloadBytes, attrs)
			}
		}
		if stats.GuardRows > 0 && env.Instruments.SupplyChainImpactActiveEvidenceGuardRows != nil {
			env.Instruments.SupplyChainImpactActiveEvidenceGuardRows.Add(ctx, int64(stats.GuardRows))
		}
	}
	if stats.GuardRows == 0 {
		return
	}
	logger := env.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "supply chain impact foreign-key guard returned rows; a payload contract carries an identity key its branch does not probe",
		slog.Int("guard_rows", stats.GuardRows),
		slog.Any("guard_kinds", stats.GuardKinds),
		slog.Int("resolved_fact_ids", stats.ResolvedFactIDs),
		slog.Int("file_repository_ids", len(filter.FileRepositoryIDs)),
		slog.String("guard_index", factimpact.IndexSupplyChainImpactKeyGuard),
	)
}
