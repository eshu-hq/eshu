// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceintelhttp

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// supplyChainImpactAggregateCapability is the query capability whose truth
// contract governs the report's supply_chain section. It mirrors
// get_supply_chain_impact_inventory so the section carries supply-chain-impact
// truth, not the service-story platform truth.
const supplyChainImpactAggregateCapability = "supply_chain.impact_findings.aggregate"

// SupplyChainEvidenceSource loads durable, service-scoped supply-chain impact
// inventory for a workload. Implementations must stay bounded and return nil
// when no inventory exists, so callers leave the section unsupported rather than
// fabricating an empty supported section.
type SupplyChainEvidenceSource interface {
	// SupplyChainInventoryForWorkload returns a bounded inventory map compatible
	// with serviceintel.FromSupplyChainInventory, or nil when the workload has no
	// supply-chain impact inventory. It returns an error only for infrastructure
	// failures, never to signal "no findings".
	SupplyChainInventoryForWorkload(ctx context.Context, workloadID string) (map[string]any, error)
}

// SupplyChainFindingsLister reads bounded workload-scoped findings for
// surfacing lifecycle EOL exposure inside the service intelligence report.
type SupplyChainFindingsLister interface {
	ListSupplyChainImpactFindings(ctx context.Context, filter impact.FindingFilter) ([]impact.FindingRow, error)
}

// DurableSupplyChainEvidenceSource is the production SupplyChainEvidenceSource:
// it reads the reducer-owned supply-chain impact inventory aggregate scoped to
// the resolved workload id.
type DurableSupplyChainEvidenceSource struct {
	store    impact.AggregateStore
	findings SupplyChainFindingsLister
	logger   *slog.Logger
}

// NewDurableSupplyChainEvidenceSource constructs the durable supply-chain source
// over a supply-chain impact aggregate store. A nil logger is tolerated.
func NewDurableSupplyChainEvidenceSource(
	store impact.AggregateStore,
	logger *slog.Logger,
) DurableSupplyChainEvidenceSource {
	return DurableSupplyChainEvidenceSource{store: store, logger: logger}
}

// WithFindingsStore configures optional bounded impact findings lookup so the
// inventory carries lifecycle EOL risks alongside aggregate bucket counts.
func (s DurableSupplyChainEvidenceSource) WithFindingsStore(findings SupplyChainFindingsLister) DurableSupplyChainEvidenceSource {
	s.findings = findings
	return s
}

// SupplyChainInventoryForWorkload loads one bounded impact-status inventory page
// for the resolved workload. Empty inventory yields nil with no error; store
// failures propagate after an operator-facing log.
func (s DurableSupplyChainEvidenceSource) SupplyChainInventoryForWorkload(
	ctx context.Context,
	workloadID string,
) (map[string]any, error) {
	if s.store == nil {
		return nil, nil
	}
	filter := impact.AggregateFilter{
		WorkloadID:       workloadID,
		DetectionProfile: impact.ProfilePrecise,
	}
	limit := impact.AggregateMaxLimit
	page, err := s.store.SupplyChainImpactInventory(
		ctx,
		filter,
		impact.InventoryByStatus,
		limit+1,
		0,
	)
	if err != nil {
		s.warn(ctx, workloadID)
		return nil, fmt.Errorf("load supply-chain impact inventory: %w", err)
	}
	eolRisks, eolTruncated, eolErr := s.loadWorkloadEOLRisks(ctx, workloadID)
	if eolErr != nil {
		s.warn(ctx, workloadID)
		return nil, fmt.Errorf("load supply-chain eol findings: %w", eolErr)
	}
	rows := page.Rows
	if len(rows) == 0 && len(eolRisks) == 0 {
		return nil, nil
	}
	truncated := len(rows) > limit || eolTruncated
	if len(rows) > limit {
		rows = rows[:limit]
	}
	count := 0
	for _, row := range rows {
		count += row.Count
	}
	if count == 0 && len(eolRisks) == 0 {
		return nil, nil
	}
	out := map[string]any{
		"buckets":           rows,
		"count":             count,
		"limit":             limit,
		"offset":            0,
		"group_by":          string(impact.InventoryByStatus),
		"detection_profile": impact.ProfilePrecise,
		"truncated":         truncated,
		"next_offset":       nil,
		"scope":             map[string]string{"workload_id": workloadID, "profile": impact.ProfilePrecise},
	}
	if len(eolRisks) > 0 {
		out["eol_risks"] = eolRisks
	}
	return out, nil
}

const (
	serviceIntelEOLFindingsPageSize = 200
	serviceIntelEOLFindingsMaxPages = 10
)

func (s DurableSupplyChainEvidenceSource) loadWorkloadEOLRisks(ctx context.Context, workloadID string) ([]packet.EOLRisk, bool, error) {
	if s.findings == nil {
		return nil, false, nil
	}
	seen := make(map[string]struct{})
	var out []packet.EOLRisk
	afterFindingID := ""
	truncated := false
	for page := 0; page < serviceIntelEOLFindingsMaxPages; page++ {
		rows, err := s.findings.ListSupplyChainImpactFindings(ctx, impact.FindingFilter{
			WorkloadID:     workloadID,
			AfterFindingID: afterFindingID,
			Limit:          serviceIntelEOLFindingsPageSize,
			OnlyEOL:        true,
		})
		if err != nil {
			return nil, false, fmt.Errorf("list workload findings for eol risks: %w", err)
		}
		for _, row := range rows {
			if row.EOLRisk == nil || row.EOLRisk.Status == "" {
				continue
			}
			key := row.EOLRisk.Product + "|" + row.EOLRisk.Vendor + "|" + row.EOLRisk.Cycle + "|" + row.EOLRisk.Status + "|" + row.EOLRisk.EOLDate
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, *row.EOLRisk)
		}
		if len(rows) < serviceIntelEOLFindingsPageSize {
			break
		}
		nextCursor := rows[len(rows)-1].FindingID
		if nextCursor == "" || nextCursor == afterFindingID {
			break
		}
		if page == serviceIntelEOLFindingsMaxPages-1 {
			truncated = true
			break
		}
		afterFindingID = nextCursor
	}
	return out, truncated, nil
}

func (s DurableSupplyChainEvidenceSource) warn(ctx context.Context, workloadID string) {
	if s.logger == nil {
		return
	}
	s.logger.WarnContext(
		ctx,
		"service intelligence report supply-chain impact inventory load failed",
		slog.String("event", "serviceintel.supply_chain_load_error"),
		slog.String("workload_id", workloadID),
	)
}
