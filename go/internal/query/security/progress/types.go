// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
)

const (
	// DefaultMaxDeltas bounds returned finding delta rows when max_deltas is omitted.
	DefaultMaxDeltas = 100
	// DefaultMaxTickets bounds returned ticket verdict and unticketed exposure rows.
	DefaultMaxTickets = 100
	// DefaultMaxScanLapseWarnings bounds returned scan-lapse warning rows.
	DefaultMaxScanLapseWarnings = 100
	// DefaultMaxAccounts bounds returned per-account longitudinal rollup rows.
	DefaultMaxAccounts = 100
	// MaxBoundLimit caps max_deltas and max_tickets.
	MaxBoundLimit = 500
	// MaxOffset caps offset-based pagination depth for remediation progress slices.
	MaxOffset = 10000

	// SectionAll returns every remediation progress section.
	SectionAll = "all"
	// SectionDeltas targets only the longitudinal delta rows.
	SectionDeltas = "deltas"
	// SectionTicketVerdicts targets only ticket verdict rows.
	SectionTicketVerdicts = "ticket_verdicts"
	// SectionUnticketedExposures targets only unticketed exposure rows.
	SectionUnticketedExposures = "unticketed_exposures"
	// SectionScanLapseWarnings targets only scan-lapse warning rows.
	SectionScanLapseWarnings = "scan_lapse_warnings"
	// SectionByAccount targets only per-account rollup rows.
	SectionByAccount = "by_account"
	// MaxBaselineWindowDays caps baseline_window_days.
	MaxBaselineWindowDays = 365
	// MaxResponseBytes enforces the canonical 256 KiB response byte ceiling.
	MaxResponseBytes = 256 * 1024

	// mcpResourceFramingReserve leaves headroom for the enclosing MCP
	// mcpToolResult wrapper (bounded text summary + resource URI/mimeType
	// framing) when budgeting the JSON-string-escaped ResourceOnly payload.
	mcpResourceFramingReserve = 2048

	routeRemediationProgress = "GET /api/v0/security/remediation/progress"
)

// Evaluator is satisfied by *remediation.ProgressService.
type Evaluator interface {
	Evaluate(ctx context.Context, req remediation.ProgressRequest) (remediation.ProgressReport, error)
}

var _ Evaluator = (*remediation.ProgressService)(nil)

// FilterSummary echoes validated request parameters on Response.
type FilterSummary struct {
	AccountID          string `json:"account_id,omitempty"`
	Region             string `json:"region,omitempty"`
	ResourceType       string `json:"resource_type,omitempty"`
	CVEID              string `json:"cve_id,omitempty"`
	ProjectKey         string `json:"project_key,omitempty"`
	BaselineDate       string `json:"baseline_date,omitempty"`
	BaselineWindowDays int    `json:"baseline_window_days,omitempty"`
	CurrentDate        string `json:"current_date,omitempty"`
	Section            string `json:"section,omitempty"`
	Limit              int    `json:"limit,omitempty"`
	MaxDeltas          int    `json:"max_deltas"`
	MaxTickets         int    `json:"max_tickets"`
	Offset             int    `json:"offset,omitempty"`
}

// DeltaBuckets provides direct named counts for all four mutually exclusive
// longitudinal diff buckets alongside Totals.
type DeltaBuckets struct {
	PatchedOnActiveResource         int `json:"patched_on_active_resource"`
	ClosedResourceReplacedOrRetired int `json:"closed_resource_replaced_or_retired"`
	ClosedScanStoppedUnverified     int `json:"closed_scan_stopped_unverified"`
	NewlyIntroduced                 int `json:"newly_introduced"`
}

// SectionPage carries independent pagination state for one bounded remediation
// progress slice (deltas, ticket_verdicts, unticketed_exposures,
// scan_lapse_warnings, or by_account).
type SectionPage struct {
	Count      int                 `json:"count"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	NextOffset *int                `json:"next_offset"`
	Truncated  bool                `json:"truncated"`
	Pagination pagination.Metadata `json:"pagination"`
}

// Response is the canonical payload returned by
// GET /api/v0/security/remediation/progress.
type Response struct {
	BaselineDate               *time.Time                       `json:"baseline_date,omitempty"`
	CurrentDate                *time.Time                       `json:"current_date,omitempty"`
	Totals                     remediation.DiffCounts           `json:"totals"`
	DeltaBuckets               DeltaBuckets                     `json:"delta_buckets"`
	ByAccount                  []remediation.AccountRollup      `json:"by_account"`
	ByResourceType             []remediation.ResourceTypeRollup `json:"by_resource_type"`
	BySeverity                 []remediation.SeverityRollup     `json:"by_severity"`
	Deltas                     []remediation.FindingDelta       `json:"deltas"`
	ScanLapseWarnings          []remediation.ScanLapseWarning   `json:"scan_lapse_warnings"`
	TotalScanLapseWarnings     int                              `json:"total_scan_lapse_warnings,omitempty"`
	ScanLapseWarningsTruncated bool                             `json:"scan_lapse_warnings_truncated,omitempty"`
	CorrelationSummary         remediation.CorrelationSummary   `json:"correlation_summary"`
	VerdictSummary             remediation.VerdictSummary       `json:"verdict_summary"`
	TicketVerdicts             []remediation.TicketVerification `json:"ticket_verdicts"`
	UnticketedExposures        []remediation.UnticketedExposure `json:"unticketed_exposures"`
	Offset                     int                              `json:"offset"`
	NextOffset                 *int                             `json:"next_offset"`
	Truncated                  bool                             `json:"truncated"`
	Pagination                 pagination.Metadata              `json:"pagination"`
	SectionPagination          map[string]SectionPage           `json:"section_pagination,omitempty"`
	ReportTruth                remediation.TruthMetadata        `json:"report_truth"`
	Filters                    FilterSummary                    `json:"filters"`
	Scoped                     bool                             `json:"scoped,omitempty"`

	totalDeltas     int
	totalTickets    int
	totalUnticketed int
	totalAccounts   int
	lowerBoundTotal bool
}

func (r *Response) bindReportTotals(report remediation.ProgressReport) {
	reasons := report.Truth.TruncationReasons
	hasReason := func(target string) bool { return slices.Contains(reasons, target) }

	r.totalDeltas = max(report.TotalDeltas, r.Offset+len(r.Deltas))
	if hasReason("deltas_limit_reached") && r.totalDeltas <= r.Offset+len(r.Deltas) {
		r.totalDeltas = r.Offset + len(r.Deltas) + 1
		r.lowerBoundTotal = true
	}
	r.totalTickets = max(report.TotalTicketVerdicts, r.Offset+len(r.TicketVerdicts))
	if hasReason("tickets_limit_reached") && r.totalTickets <= r.Offset+len(r.TicketVerdicts) {
		r.totalTickets = r.Offset + len(r.TicketVerdicts) + 1
		r.lowerBoundTotal = true
	}
	r.totalUnticketed = max(report.TotalUnticketedExposures, r.Offset+len(r.UnticketedExposures))
	if hasReason("unticketed_exposures_limit_reached") && r.totalUnticketed <= r.Offset+len(r.UnticketedExposures) {
		r.totalUnticketed = r.Offset + len(r.UnticketedExposures) + 1
		r.lowerBoundTotal = true
	}
	r.totalAccounts = max(report.TotalByAccount, r.Offset+len(r.ByAccount))
	if hasReason("by_account_limit_reached") && r.totalAccounts <= r.Offset+len(r.ByAccount) {
		r.totalAccounts = r.Offset + len(r.ByAccount) + 1
		r.lowerBoundTotal = true
	}
	for _, reason := range reasons {
		switch reason {
		case "deltas_limit_reached", "tickets_limit_reached", "unticketed_exposures_limit_reached", "scan_lapse_warnings_limit_reached", "by_account_limit_reached":
		default:
			r.lowerBoundTotal = true
		}
	}
	r.recomputePagination()
}

func (r *Response) seedTotalsFloor() {
	r.totalDeltas = max(r.totalDeltas, r.Offset+len(r.Deltas))
	r.totalTickets = max(r.totalTickets, r.Offset+len(r.TicketVerdicts))
	r.totalUnticketed = max(r.totalUnticketed, r.Offset+len(r.UnticketedExposures))
	r.totalAccounts = max(r.totalAccounts, r.Offset+len(r.ByAccount))
}

func (r *Response) recomputePagination() {
	deltasLim := r.Filters.MaxDeltas
	if deltasLim <= 0 {
		deltasLim = DefaultMaxDeltas
	}
	ticketsLim := r.Filters.MaxTickets
	if ticketsLim <= 0 {
		ticketsLim = DefaultMaxTickets
	}
	warningsLim := DefaultMaxScanLapseWarnings
	accountsLim := DefaultMaxAccounts
	if r.Filters.Limit > 0 {
		warningsLim = r.Filters.Limit
		accountsLim = r.Filters.Limit
	}

	totalWarnings := max(r.TotalScanLapseWarnings, r.Offset+len(r.ScanLapseWarnings))
	if r.ScanLapseWarningsTruncated && totalWarnings <= r.Offset+len(r.ScanLapseWarnings) {
		totalWarnings = r.Offset + len(r.ScanLapseWarnings) + 1
		r.lowerBoundTotal = true
	}

	sections := []struct {
		key   string
		ret   int
		lim   int
		total int
	}{
		{SectionDeltas, len(r.Deltas), deltasLim, max(r.totalDeltas, r.Offset+len(r.Deltas))},
		{SectionTicketVerdicts, len(r.TicketVerdicts), ticketsLim, max(r.totalTickets, r.Offset+len(r.TicketVerdicts))},
		{SectionUnticketedExposures, len(r.UnticketedExposures), ticketsLim, max(r.totalUnticketed, r.Offset+len(r.UnticketedExposures))},
		{SectionScanLapseWarnings, len(r.ScanLapseWarnings), warningsLim, totalWarnings},
		{SectionByAccount, len(r.ByAccount), accountsLim, max(r.totalAccounts, r.Offset+len(r.ByAccount))},
	}

	targetSection := r.Filters.Section
	targeted := targetSection != "" && targetSection != SectionAll
	includesSection := func(key string) bool {
		return !targeted || targetSection == key
	}

	secPages := make(map[string]SectionPage, len(sections))
	hasMore := false
	advStep := 0
	leadKey := ""
	leadTotal := -1
	for _, sec := range sections {
		if !includesSection(sec.key) {
			continue
		}
		secHasMore := r.Offset+sec.ret < sec.total
		var secNext *int
		if secHasMore && sec.ret > 0 && r.Offset+sec.ret <= MaxOffset {
			next := r.Offset + sec.ret
			secNext = &next
		}
		var secMeta pagination.Metadata
		if r.lowerBoundTotal {
			secMeta = pagination.OffsetLowerBound(sec.ret, sec.lim, r.Offset, secHasMore, "").WithMinTotalCount(sec.total)
			secMeta.TotalCountAccuracy = pagination.AccuracyLowerBound
		} else {
			secMeta = pagination.OffsetExact(sec.ret, sec.lim, r.Offset, sec.total, secHasMore, "")
		}
		if secNext == nil {
			secMeta.NextArgs = nil
		} else {
			secMeta.NextArgs = map[string]any{"section": sec.key, "offset": *secNext}
		}
		secPages[sec.key] = SectionPage{
			Count:      sec.ret,
			Limit:      sec.lim,
			Offset:     r.Offset,
			NextOffset: secNext,
			Truncated:  secHasMore,
			Pagination: secMeta,
		}
		if leadKey == "" {
			leadKey = sec.key
			leadTotal = sec.total
		}
		if secHasMore {
			if !hasMore {
				hasMore = true
				leadKey = sec.key
				leadTotal = sec.total
			}
			if sec.ret > 0 && (advStep == 0 || sec.ret < advStep) {
				advStep = sec.ret
				leadKey = sec.key
				leadTotal = sec.total
			}
		} else if !hasMore && sec.total > leadTotal {
			leadKey = sec.key
			leadTotal = sec.total
		}
	}
	r.SectionPagination = secPages

	if leadKey == "" {
		leadKey = SectionDeltas
	}
	lead := secPages[leadKey]
	r.NextOffset = lead.NextOffset
	r.Pagination = lead.Pagination
	r.Pagination.HasMore = hasMore
	if targeted {
		r.Truncated = lead.Truncated || r.lowerBoundTotal
	}
}

func sliceForSection[T any](targeted bool, target, sec string, in []T) []T {
	if targeted && target != sec {
		return []T{}
	}
	if in == nil {
		return []T{}
	}
	return in
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func emptyResponse(filters FilterSummary, scoped bool) Response {
	resp := Response{
		ByAccount:           []remediation.AccountRollup{},
		ByResourceType:      []remediation.ResourceTypeRollup{},
		BySeverity:          []remediation.SeverityRollup{},
		Deltas:              []remediation.FindingDelta{},
		ScanLapseWarnings:   []remediation.ScanLapseWarning{},
		TicketVerdicts:      []remediation.TicketVerification{},
		UnticketedExposures: []remediation.UnticketedExposure{},
		Offset:              filters.Offset,
		Filters:             filters,
		Scoped:              scoped,
	}
	resp.recomputePagination()
	return resp
}
