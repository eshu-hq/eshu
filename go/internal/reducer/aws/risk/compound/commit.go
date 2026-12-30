// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compound

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// CommitToxicCombinations executes Phase 3 compound host risk detection inside
// DomainAWSRelationshipMaterialization after Phase 1 and Phase 2 writes commit.
//
// For cross-generation commits (sameGenRefresh=false), current findings are
// written before prior generations are retracted (when skipRetract=false) so
// visibility stays gap-free. For same-generation refreshes (sameGenRefresh=true),
// scoped findings are retracted before rewriting so resolved risks vanish.
func CommitToxicCombinations(
	ctx context.Context,
	writer Writer,
	scopeID string,
	generationID string,
	skipRetract bool,
	sameGenRefresh bool,
	hostUIDs []string,
	now time.Time,
) error {
	if writer == nil {
		return nil
	}
	if sameGenRefresh && !skipRetract {
		if err := writer.RetractScopeToxicCombinationFindings(ctx, []string{scopeID}, EvidenceSource); err != nil {
			return fmt.Errorf("retract scope toxic combination findings before refresh: %w", err)
		}
	}

	var (
		evaluatedHosts int
		rows           []map[string]any
		criticalCount  int
		highCount      int
	)
	if len(hostUIDs) > 0 {
		signals, err := writer.ReadHostRiskSignals(ctx, hostUIDs)
		if err != nil {
			return fmt.Errorf("read host risk signals: %w", err)
		}
		evaluatedHosts = len(signals)
		for _, sig := range signals {
			sig.ScopeID = scopeID
			findings := EvaluateHostSignals(sig, now)
			for _, f := range findings {
				row, err := f.ToRow()
				if err != nil {
					return err
				}
				rows = append(rows, row)
				switch f.Severity {
				case SeverityCritical:
					criticalCount++
				case SeverityHigh:
					highCount++
				}
			}
		}
		if len(rows) > 0 {
			if err := writer.WriteToxicCombinationFindings(ctx, rows, scopeID, generationID, EvidenceSource); err != nil {
				return fmt.Errorf("write toxic combination findings: %w", err)
			}
		}
	}

	if !sameGenRefresh && !skipRetract {
		if err := writer.RetractToxicCombinationFindings(ctx, []string{scopeID}, generationID, EvidenceSource); err != nil {
			return fmt.Errorf("retract prior toxic combination findings: %w", err)
		}
	}

	slog.InfoContext(
		ctx,
		"toxic combination phase 3 completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.Int("host_count", len(hostUIDs)),
		slog.Int("evaluated_host_count", evaluatedHosts),
		slog.Int("finding_count", len(rows)),
		slog.Int("critical_count", criticalCount),
		slog.Int("high_count", highCount),
		slog.Bool("skip_retract", skipRetract),
		slog.Bool("same_gen_refresh", sameGenRefresh),
	)
	return nil
}
