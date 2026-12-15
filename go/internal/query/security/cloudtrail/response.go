// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgct "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/cloudtrail"
)

const (
	// MaxResponseBytes is the strict serialized envelope ceiling (256 KiB),
	// mirroring sibling security handlers in internal/query/security.
	MaxResponseBytes = 256 * 1024

	responseBudgetHeadroom = 2048
)

func buildListResponse(
	ctx context.Context,
	deps Deps,
	profile querycontract.QueryProfile,
	access querycontract.RepositoryAccessFilter,
	pq parsedQuery,
	filter pgct.Filter,
	page pgct.ActiveSummaryPage,
	items []ActivitySummaryItem,
	decodeErrors int,
) (ListResponse, *querycontract.TruthEnvelope) {
	total := len(items)
	paged, _ := slicePage(items, pq.Offset, pq.Limit)
	readTruncated := page.ScopesTruncated || page.RowsTruncated

	status := StatusObserved
	reason := ""
	var baseOmissions []querycontract.TruthOmission
	if total == 0 {
		status = StatusNotObserved
		reason, baseOmissions = resolveNotObservedState(ctx, deps, filter)
	}
	if decodeErrors > 0 {
		baseOmissions = append(baseOmissions, querycontract.TruthOmission{
			Section: "cloudtrail_activity.decode_errors",
			Detail:  fmt.Sprintf("%d stored aws_cloudtrail_activity_summary fact payload(s) failed schema decode and were omitted", decodeErrors),
			Total:   decodeErrors,
		})
	}
	if page.ScopesTruncated {
		baseOmissions = append(baseOmissions, querycontract.TruthOmission{
			Section: "cloudtrail_activity.scopes_truncated",
			Detail:  fmt.Sprintf("active AWS scope inspection reached the %d-scope cap", pgct.MaxScopes),
		})
	}
	if page.RowsTruncated {
		baseOmissions = append(baseOmissions, querycontract.TruthOmission{
			Section: "cloudtrail_activity.rows_truncated",
			Detail:  fmt.Sprintf("per-scope active CloudTrail activity summary inspection reached the %d-row cap", pgct.MaxRowsPerScope),
		})
	}

	resp := ListResponse{
		Status:    status,
		Reason:    reason,
		Summaries: paged,
		Count:     len(paged),
		Limit:     pq.Limit,
		Offset:    pq.Offset,
		Filters:   pq.Filters,
		Scoped:    access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(
		profile,
		CapabilitySecurityCloudTrailActivity,
		querycontract.TruthBasisSemanticFacts,
		"served from active-generation aws_cloudtrail_activity_summary facts in PostgreSQL",
	)
	return fitActivityResponseBudget(resp, truth, total, readTruncated, baseOmissions)
}

func fitActivityResponseBudget(
	resp ListResponse,
	truth *querycontract.TruthEnvelope,
	total int,
	readTruncated bool,
	baseOmissions []querycontract.TruthOmission,
) (ListResponse, *querycontract.TruthEnvelope) {
	budgetTrimmed := false
	syncTruth := func() {
		resp.Count = len(resp.Summaries)
		resp.HasMore = resp.Offset+resp.Count < total
		resp.Truncated = resp.HasMore || readTruncated || budgetTrimmed
		resp.NextOffset = nextActivityOffset(resp.Offset, resp.Count, resp.HasMore, maxOffset)
		if readTruncated {
			pg := pagination.OffsetLowerBound(resp.Count, resp.Limit, resp.Offset, resp.HasMore, "").WithMinTotalCount(total)
			pg.TotalCountAccuracy = pagination.AccuracyLowerBound
			resp.Pagination = pg
		} else {
			resp.Pagination = pagination.OffsetExact(resp.Count, resp.Limit, resp.Offset, total, resp.HasMore, "")
		}
		if resp.NextOffset == nil {
			resp.Pagination.NextArgs = nil
		}
		truth.Truncated = resp.Truncated
		omissions := slices.Clone(baseOmissions)
		if budgetTrimmed {
			omissions = append(omissions, querycontract.TruthOmission{
				Section: "summaries",
				Detail:  "cloudtrail activity summaries truncated to 256 KiB response budget",
				Total:   total,
			})
		}
		if len(omissions) > 0 {
			truth.Omissions = omissions
		} else {
			truth.Omissions = nil
		}
	}

	syncTruth()
	if estimatedActivityEnvelopeBytes(resp, truth) <= MaxResponseBytes-responseBudgetHeadroom {
		return resp, truth
	}

	budgetTrimmed = true
	syncTruth()
	for len(resp.Summaries) > 1 && estimatedActivityEnvelopeBytes(resp, truth) > MaxResponseBytes-responseBudgetHeadroom {
		resp.Summaries = resp.Summaries[:len(resp.Summaries)-1]
		syncTruth()
	}
	return resp, truth
}

func nextActivityOffset(offset, returned int, hasMore bool, maxOff int) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	if maxOff > 0 && next > maxOff {
		return nil
	}
	return &next
}

func estimatedActivityEnvelopeBytes(resp ListResponse, truth *querycontract.TruthEnvelope) int {
	b, err := json.Marshal(querycontract.ResponseEnvelope{
		Data:  resp,
		Truth: truth,
	})
	if err != nil {
		return MaxResponseBytes
	}
	return len(b)
}

func resolveNotObservedState(
	ctx context.Context,
	deps Deps,
	filter pgct.Filter,
) (string, []querycontract.TruthOmission) {
	denied, denyErr := deps.Store.HasLookupPermissionDenied(ctx, filter)
	if denyErr != nil {
		if deps.Logger != nil {
			deps.Logger.WarnContext(ctx, "cloudtrail lookup permission_denied probe failed", "error", denyErr)
		}
		return ReasonUncollected, []querycontract.TruthOmission{{
			Section: "cloudtrail_activity",
			Detail:  "NOT_OBSERVED: reason=uncollected (permission_denied warning probe failed)",
		}}
	}
	if denied {
		return ReasonPermissionDenied, []querycontract.TruthOmission{{
			Section: "cloudtrail_activity",
			Detail:  "NOT_OBSERVED: reason=permission_denied (collector recorded aws_warning warning_kind=permission_denied for operation=LookupEvents)",
		}}
	}
	return ReasonUncollected, []querycontract.TruthOmission{{
		Section: "cloudtrail_activity",
		Detail:  "NOT_OBSERVED: reason=uncollected (no active-generation aws_cloudtrail_activity_summary facts observed for query filters)",
	}}
}

func decodeAndFilterSummaries(
	rows []pgct.RawSummaryRow,
	filters Filters,
	logger *slog.Logger,
	ctx context.Context,
) ([]ActivitySummaryItem, int) {
	items := make([]ActivitySummaryItem, 0, len(rows))
	decodeErrors := 0
	for _, row := range rows {
		summary, err := decodeAWSCloudTrailActivitySummary(row.Payload)
		if err != nil {
			decodeErrors++
			if logger != nil {
				logger.WarnContext(ctx, "skipping invalid aws_cloudtrail_activity_summary row", "fact_id", row.FactID, "error", err)
			}
			continue
		}
		if !matchesFilters(summary, filters) {
			continue
		}
		events := summary.Events
		if events == nil {
			events = []awsv1.CloudTrailActivityEvent{}
		}
		sourceService := ""
		if summary.SourceService != nil {
			sourceService = *summary.SourceService
		}
		items = append(items, ActivitySummaryItem{
			ScopeID:                row.ScopeID,
			GenerationID:           row.GenerationID,
			FactID:                 row.FactID,
			ObservedAt:             row.ObservedAt.UTC().Format(time.RFC3339),
			AccountID:              summary.AccountID,
			Region:                 summary.Region,
			AnchorFindingUID:       summary.AnchorFindingUID,
			AnchorFindingUpdatedAt: summary.AnchorFindingUpdatedAt,
			AnchorKind:             summary.AnchorKind,
			AnchorValue:            summary.AnchorValue,
			WindowStart:            summary.WindowStart,
			WindowEnd:              summary.WindowEnd,
			Events:                 events,
			EventCount:             len(events),
			Truncated:              summary.Truncated,
			SourceService:          sourceService,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ObservedAt != items[j].ObservedAt {
			return items[i].ObservedAt > items[j].ObservedAt
		}
		if items[i].AnchorFindingUID != items[j].AnchorFindingUID {
			return items[i].AnchorFindingUID < items[j].AnchorFindingUID
		}
		return items[i].FactID < items[j].FactID
	})
	return items, decodeErrors
}

func matchesFilters(summary awsv1.CloudTrailActivitySummary, f Filters) bool {
	if f.FindingUID != "" && summary.AnchorFindingUID != f.FindingUID {
		return false
	}
	if f.AccountID != "" && summary.AccountID != f.AccountID {
		return false
	}
	if f.Region != "" && summary.Region != f.Region {
		return false
	}
	if f.AnchorKind != "" && summary.AnchorKind != f.AnchorKind {
		return false
	}
	if f.AnchorValue != "" && summary.AnchorValue != f.AnchorValue {
		return false
	}
	return true
}

func slicePage(items []ActivitySummaryItem, offset, limit int) ([]ActivitySummaryItem, bool) {
	if offset >= len(items) {
		return []ActivitySummaryItem{}, false
	}
	end := offset + limit
	truncated := false
	if end < len(items) {
		truncated = true
	} else {
		end = len(items)
	}
	return items[offset:end], truncated
}
