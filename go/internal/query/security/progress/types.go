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
	// MaxBoundLimit caps max_deltas and max_tickets.
	MaxBoundLimit = 500
	// MaxOffset caps offset-based pagination depth for remediation progress slices.
	MaxOffset = 10000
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
	for _, reason := range reasons {
		switch reason {
		case "deltas_limit_reached", "tickets_limit_reached", "unticketed_exposures_limit_reached", "scan_lapse_warnings_limit_reached":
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
	effLimit := max(r.Filters.MaxDeltas, r.Filters.MaxTickets)
	if effLimit <= 0 {
		effLimit = DefaultMaxDeltas
	}
	totalWarnings := max(r.TotalScanLapseWarnings, r.Offset+len(r.ScanLapseWarnings))
	if r.ScanLapseWarningsTruncated && totalWarnings <= r.Offset+len(r.ScanLapseWarnings) {
		totalWarnings = r.Offset + len(r.ScanLapseWarnings) + 1
		r.lowerBoundTotal = true
	}

	sections := []struct {
		ret   int
		total int
	}{
		{len(r.Deltas), max(r.totalDeltas, r.Offset+len(r.Deltas))},
		{len(r.TicketVerdicts), max(r.totalTickets, r.Offset+len(r.TicketVerdicts))},
		{len(r.UnticketedExposures), max(r.totalUnticketed, r.Offset+len(r.UnticketedExposures))},
		{len(r.ScanLapseWarnings), totalWarnings},
		{len(r.ByAccount), max(r.totalAccounts, r.Offset+len(r.ByAccount))},
	}

	hasMore := false
	advStep := 0
	maxRet := 0
	maxTotal := 0
	for _, sec := range sections {
		if sec.ret > maxRet {
			maxRet = sec.ret
		}
		if sec.total > maxTotal {
			maxTotal = sec.total
		}
		if r.Offset+sec.ret < sec.total {
			hasMore = true
			if sec.ret > 0 && (advStep == 0 || sec.ret < advStep) {
				advStep = sec.ret
			}
		}
	}

	if hasMore && advStep > 0 && r.Offset+advStep <= MaxOffset {
		next := r.Offset + advStep
		r.NextOffset = &next
	} else {
		r.NextOffset = nil
	}

	retForMeta := maxRet
	if hasMore && advStep > 0 {
		retForMeta = advStep
	}
	if r.lowerBoundTotal {
		r.Pagination = pagination.OffsetLowerBound(retForMeta, effLimit, r.Offset, hasMore, "").WithMinTotalCount(maxTotal)
		r.Pagination.TotalCountAccuracy = pagination.AccuracyLowerBound
	} else {
		r.Pagination = pagination.OffsetExact(retForMeta, effLimit, r.Offset, maxTotal, hasMore, "")
	}
	if r.NextOffset == nil {
		r.Pagination.NextArgs = nil
	}
}
