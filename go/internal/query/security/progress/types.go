// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"time"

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
	Truncated                  bool                             `json:"truncated"`
	ReportTruth                remediation.TruthMetadata        `json:"report_truth"`
	Filters                    FilterSummary                    `json:"filters"`
	Scoped                     bool                             `json:"scoped,omitempty"`
}
