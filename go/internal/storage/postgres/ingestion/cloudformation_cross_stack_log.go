// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"log/slog"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// logCloudFormationCrossStackStats emits one structured log line per batch
// that tallied any CloudFormation fail-closed outcome (no exporter, several
// exporters, or a false evaluated condition), so an operator can see imports
// and TemplateURL resources that produced no edge. It is a no-op for a batch
// with no CloudFormation outcomes and is called before the evidence-empty
// early return so skips tally even when the batch emits zero evidence.
func logCloudFormationCrossStackStats(
	ctx context.Context,
	scopeID, generationID string,
	stats relationships.CloudFormationCrossStackStats,
) {
	if stats == (relationships.CloudFormationCrossStackStats{}) {
		return
	}
	slog.InfoContext(ctx, "cloudformation cross-stack discovery outcomes",
		slog.String(telemetry.LogKeyScopeID, scopeID),
		slog.String(telemetry.LogKeyGenerationID, generationID),
		slog.Int("resolved", stats.Resolved),
		slog.Int("no_exporter", stats.NoExporter),
		slog.Int("multi_exporter", stats.MultiExporter),
		slog.Int("condition_skipped", stats.ConditionSkipped),
	)
}
