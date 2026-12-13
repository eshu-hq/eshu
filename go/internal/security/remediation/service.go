// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// Config wires narrow read-only ports and defaults into ProgressService.
type Config struct {
	Snapshots           SnapshotReader
	Posture             PostureReader
	Findings            FindingReader
	Accounts            AccountMetadataReader
	TrustedAdvisor      TrustedAdvisorReader
	WorkItems           WorkItemReader
	Regressions         RegressionReader
	Clock               clock.Clock
	Logger              *slog.Logger
	ScanFreshnessWindow time.Duration
	StallThreshold      time.Duration
	MaxFetchPages       int
}

// ProgressRequest scopes one remediation progress evaluation.
type ProgressRequest struct {
	ScopeIDs             []string
	AccountID            string
	Region               string
	ResourceType         string
	CVEID                string
	ProjectKey           string
	BaselineDate         time.Time
	BaselineWindowDays   int
	CurrentDate          time.Time
	ScanFreshnessWindow  time.Duration
	StallThreshold       time.Duration
	Section              string
	MaxDeltas            int
	MaxTickets           int
	MaxScanLapseWarnings int
	MaxAccounts          int
	Offset               int
}

// ProgressReport is the deterministic, Wave-3-ready output returned by
// ProgressService.Evaluate for HTTP API and MCP surfaces.
type ProgressReport struct {
	BaselineDate               *time.Time           `json:"baseline_date,omitempty"`
	CurrentDate                *time.Time           `json:"current_date,omitempty"`
	Totals                     DiffCounts           `json:"totals"`
	ByAccount                  []AccountRollup      `json:"by_account"`
	TotalByAccount             int                  `json:"total_by_account,omitempty"`
	ByResourceType             []ResourceTypeRollup `json:"by_resource_type"`
	BySeverity                 []SeverityRollup     `json:"by_severity"`
	Deltas                     []FindingDelta       `json:"deltas"`
	TotalDeltas                int                  `json:"total_deltas,omitempty"`
	ScanLapseWarnings          []ScanLapseWarning   `json:"scan_lapse_warnings"`
	TotalScanLapseWarnings     int                  `json:"total_scan_lapse_warnings,omitempty"`
	ScanLapseWarningsTruncated bool                 `json:"scan_lapse_warnings_truncated,omitempty"`
	CorrelationSummary         CorrelationSummary   `json:"correlation_summary"`
	VerdictSummary             VerdictSummary       `json:"verdict_summary"`
	TicketVerdicts             []TicketVerification `json:"ticket_verdicts"`
	TotalTicketVerdicts        int                  `json:"total_ticket_verdicts,omitempty"`
	UnticketedExposures        []UnticketedExposure `json:"unticketed_exposures"`
	TotalUnticketedExposures   int                  `json:"total_unticketed_exposures,omitempty"`
	Truncated                  bool                 `json:"truncated"`
	Truth                      TruthMetadata        `json:"truth"`
}

// ProgressService orchestrates scan-lapse-safe longitudinal vulnerability
// diffing and deterministic Jira ticket correlation & verification.
type ProgressService struct {
	snapshots      SnapshotReader
	posture        PostureReader
	findings       FindingReader
	accounts       AccountMetadataReader
	trustedAdvisor TrustedAdvisorReader
	workItems      WorkItemReader
	regressions    RegressionReader
	clock          clock.Clock
	logger         *slog.Logger
	freshness      time.Duration
	stallThreshold time.Duration
	maxFetchPages  int
}

// NewProgressService validates required read ports and returns a ready
// ProgressService. Optional ports (Accounts, TrustedAdvisor, WorkItems,
// Regressions) may be nil.
func NewProgressService(cfg Config) (*ProgressService, error) {
	if cfg.Snapshots == nil {
		return nil, fmt.Errorf("%w: SnapshotReader is required", ErrInvalidConfig)
	}
	if cfg.Posture == nil {
		return nil, fmt.Errorf("%w: PostureReader is required", ErrInvalidConfig)
	}
	if cfg.Findings == nil {
		return nil, fmt.Errorf("%w: FindingReader is required", ErrInvalidConfig)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.System()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	freshness := cfg.ScanFreshnessWindow
	if freshness <= 0 {
		freshness = DefaultScanFreshnessWindow
	}
	stall := cfg.StallThreshold
	if stall <= 0 {
		stall = DefaultStallThreshold
	}
	pages := cfg.MaxFetchPages
	if pages <= 0 {
		pages = DefaultMaxFetchPages
	}
	return &ProgressService{
		snapshots:      cfg.Snapshots,
		posture:        cfg.Posture,
		findings:       cfg.Findings,
		accounts:       cfg.Accounts,
		trustedAdvisor: cfg.TrustedAdvisor,
		workItems:      cfg.WorkItems,
		regressions:    cfg.Regressions,
		clock:          clk,
		logger:         logger,
		freshness:      freshness,
		stallThreshold: stall,
		maxFetchPages:  pages,
	}, nil
}

// Evaluate computes a deterministic, scan-lapse-safe remediation progress
// report covering longitudinal vulnerability deltas, scan-lapse warnings,
// Jira work-item correlations, automated verification verdicts, and unticketed
// high/critical exposures.
func (s *ProgressService) Evaluate(ctx context.Context, req ProgressRequest) (ProgressReport, error) {
	if s == nil {
		return ProgressReport{}, fmt.Errorf("%w: progress service is nil", ErrInvalidConfig)
	}
	if err := validateRequest(req); err != nil {
		return ProgressReport{}, err
	}

	now := s.clock.Now().UTC()
	freshness := req.ScanFreshnessWindow
	if freshness <= 0 {
		freshness = s.freshness
	}
	stall := req.StallThreshold
	if stall <= 0 {
		stall = s.stallThreshold
	}

	loaded, err := s.loadEvaluationInputs(ctx, req, now)
	if err != nil {
		return ProgressReport{}, err
	}

	evalTime := now
	if !req.CurrentDate.IsZero() {
		dayEnd := req.CurrentDate.UTC().Truncate(24 * time.Hour).Add(24*time.Hour - time.Nanosecond)
		if evalTime.After(dayEnd) {
			evalTime = dayEnd
		}
	}

	diffCurrentSnaps := loaded.currentSnaps
	if !req.CurrentDate.IsZero() && strings.TrimSpace(req.CVEID) != "" {
		diffCurrentSnaps = filterSnapshotsByCVE(loaded.currentSnaps, req.CVEID)
	}

	diffRes := ComputeVulnerabilityDiff(DiffInput{
		BaselineDate:             loaded.baselineDate,
		CurrentDate:              req.CurrentDate,
		EvaluatedAt:              now,
		ScanFreshnessWindow:      freshness,
		BaselineSnapshots:        loaded.baselineRows,
		CurrentSnapshots:         diffCurrentSnaps,
		CurrentCoverageSnapshots: loaded.currentSnaps,
		CurrentFindings:          loaded.currentFindings,
		CurrentPosture:           loaded.postureRows,
		Accounts:                 loaded.accountRows,
		BaselineTruncated:        loaded.baselineTrunc,
		CurrentTruncated:         loaded.currentTrunc,
		PostureTruncated:         loaded.postureTrunc,
	})

	var corrRes CorrelationResult
	var verRes VerificationResult
	if loaded.wiEvaluated {
		verifyPosture := loaded.postureRows
		verifyFindings := loaded.currentFindings
		if !req.CurrentDate.IsZero() {
			verifyPosture = loaded.snapshotPosture
			verifyFindings = loaded.snapshotFindings
		}
		corrRes = CorrelateWorkItems(CorrelationInput{
			WorkItems:            loaded.workItems,
			Accounts:             loaded.accountRows,
			Posture:              verifyPosture,
			Findings:             verifyFindings,
			BaselineSnapshots:    loaded.baselineRows,
			Regressions:          loaded.regressions,
			TrustedAdvisorChecks: loaded.taChecks,
		})
		verRes = VerifyTickets(VerificationInput{
			EvaluatedAt:             evalTime,
			BaselineDate:            loaded.baselineDate,
			ScanFreshnessWindow:     freshness,
			StallThreshold:          stall,
			Filter:                  normalizeScopeFilter(ScopeFilter{AccountID: req.AccountID, Region: req.Region, ResourceType: req.ResourceType, CVEID: req.CVEID}),
			FindingsTruncated:       loaded.currentTrunc,
			PostureTruncated:        loaded.postureTrunc,
			TrustedAdvisorTruncated: loaded.taTrunc,
			RegressionsTruncated:    loaded.regrTrunc,
			AccountsTruncated:       loaded.accountsTrunc,
			WorkItems:               loaded.workItems,
			Correlations:            corrRes.Correlations,
			Accounts:                loaded.accountRows,
			Posture:                 verifyPosture,
			Findings:                verifyFindings,
			Regressions:             loaded.regressions,
			TrustedAdvisorChecks:    loaded.taChecks,
		})
	}

	report := assembleProgressReport(req, now, loaded, diffRes, corrRes, verRes)
	s.logProgressSummary(ctx, report)
	return report, nil
}

type loadedInputs struct {
	baselineDate      time.Time
	hasBaseline       bool
	baselineAvailable bool
	currentMode       string
	baselineRows      []cloudposture.SnapshotRow
	baselineTrunc     bool
	currentSnaps      []cloudposture.SnapshotRow
	snapshotFindings  []cloudposture.FindingRow
	snapshotPosture   []cloudposture.PostureRow
	currentFindings   []cloudposture.FindingRow
	currentTrunc      bool
	postureRows       []cloudposture.PostureRow
	postureTrunc      bool
	accountRows       []cloudposture.AccountMetadataRow
	accountsTrunc     bool
	taChecks          []cloudposture.TrustedAdvisorCheckRow
	taEvaluated       bool
	taTrunc           bool
	regressions       []AMIRegressionSignal
	regrEvaluated     bool
	regrTrunc         bool
	workItems         []WorkItem
	wiEvaluated       bool
	wiTrunc           bool
}

func assembleProgressReport(
	req ProgressRequest,
	now time.Time,
	loaded loadedInputs,
	diffRes DiffResult,
	corrRes CorrelationResult,
	verRes VerificationResult,
) ProgressReport {
	maxDeltas := clampResultLimit(req.MaxDeltas, DefaultMaxDeltas)
	maxTickets := clampResultLimit(req.MaxTickets, DefaultMaxTickets)
	maxWarnings := clampResultLimit(req.MaxScanLapseWarnings, DefaultMaxScanLapseWarnings)
	maxAccounts := clampResultLimit(req.MaxAccounts, DefaultMaxAccounts)

	truncReasons := append([]string(nil), diffRes.TruncationReasons...)
	if loaded.accountsTrunc {
		truncReasons = append(truncReasons, "accounts_truncated")
	}
	if loaded.taTrunc {
		truncReasons = append(truncReasons, "trusted_advisor_truncated")
	}
	if loaded.regrTrunc {
		truncReasons = append(truncReasons, "regressions_truncated")
	}
	if loaded.wiTrunc {
		truncReasons = append(truncReasons, "work_items_truncated")
	}

	offset := max(req.Offset, 0)
	sec := strings.TrimSpace(req.Section)
	inc := func(target string) bool {
		return sec == "" || sec == "all" || sec == target
	}
	totalDeltas := len(diffRes.Deltas)
	var deltas []FindingDelta
	var deltasTrunc bool
	if inc("deltas") {
		deltas, deltasTrunc = sliceOffsetLimit(diffRes.Deltas, offset, maxDeltas)
		if deltasTrunc {
			truncReasons = append(truncReasons, "deltas_limit_reached")
		}
	}
	totalVerdicts := len(verRes.Verdicts)
	var verdicts []TicketVerification
	var verdictsTrunc bool
	if inc("ticket_verdicts") {
		verdicts, verdictsTrunc = sliceOffsetLimit(verRes.Verdicts, offset, maxTickets)
		if verdictsTrunc {
			truncReasons = append(truncReasons, "tickets_limit_reached")
		}
	}
	totalUnticketed := len(verRes.UnticketedExposures)
	var unticketed []UnticketedExposure
	var unticketedTrunc bool
	if inc("unticketed_exposures") {
		unticketed, unticketedTrunc = sliceOffsetLimit(verRes.UnticketedExposures, offset, maxTickets)
		if unticketedTrunc {
			truncReasons = append(truncReasons, "unticketed_exposures_limit_reached")
		}
	}
	totalWarnings := len(diffRes.ScanLapseWarnings)
	var warnings []ScanLapseWarning
	var warningsTruncated bool
	if inc("scan_lapse_warnings") {
		warnings, warningsTruncated = sliceOffsetLimit(diffRes.ScanLapseWarnings, offset, maxWarnings)
		if warningsTruncated {
			truncReasons = append(truncReasons, "scan_lapse_warnings_limit_reached")
		}
	}
	totalByAccount := len(diffRes.ByAccount)
	var byAccount []AccountRollup
	var accountsTrunc bool
	if inc("by_account") {
		byAccount, accountsTrunc = sliceOffsetLimit(diffRes.ByAccount, offset, maxAccounts)
		if accountsTrunc {
			truncReasons = append(truncReasons, "by_account_limit_reached")
		}
	}
	truncReasons = dedupeSortStrings(truncReasons)
	truncated := len(truncReasons) > 0

	var baseDatePtr, currDatePtr *time.Time
	if loaded.hasBaseline {
		d := loaded.baselineDate
		baseDatePtr = &d
	}
	if !req.CurrentDate.IsZero() {
		d := req.CurrentDate.UTC().Truncate(24 * time.Hour)
		currDatePtr = &d
	}

	return ProgressReport{
		BaselineDate:               baseDatePtr,
		CurrentDate:                currDatePtr,
		Totals:                     diffRes.Totals,
		ByAccount:                  byAccount,
		TotalByAccount:             totalByAccount,
		ByResourceType:             diffRes.ByResourceType,
		BySeverity:                 diffRes.BySeverity,
		Deltas:                     deltas,
		TotalDeltas:                totalDeltas,
		ScanLapseWarnings:          warnings,
		TotalScanLapseWarnings:     totalWarnings,
		ScanLapseWarningsTruncated: warningsTruncated,
		CorrelationSummary:         corrRes.Summary,
		VerdictSummary:             verRes.Summary,
		TicketVerdicts:             verdicts,
		TotalTicketVerdicts:        totalVerdicts,
		UnticketedExposures:        unticketed,
		TotalUnticketedExposures:   totalUnticketed,
		Truncated:                  truncated,
		Truth: TruthMetadata{
			BaselineAvailable:       loaded.baselineAvailable,
			CurrentMode:             loaded.currentMode,
			WorkItemsEvaluated:      loaded.wiEvaluated,
			RegressionsEvaluated:    loaded.regrEvaluated,
			TrustedAdvisorEvaluated: loaded.taEvaluated,
			ScanLapseDetected:       len(diffRes.ScanLapseWarnings) > 0 || verRes.Summary.ScanLapsedUnverified > 0,
			PartialOrTruncated:      truncated,
			TruncationReasons:       truncReasons,
			EvaluatedAt:             now,
		},
	}
}

func (s *ProgressService) logProgressSummary(ctx context.Context, report ProgressReport) {
	s.logger.InfoContext(ctx, "remediation.progress.evaluated",
		slog.Int("baseline_count", report.Totals.BaselineCount),
		slog.Int("current_count", report.Totals.CurrentCount),
		slog.Int("remediated_count", report.Totals.RemediatedCount),
		slog.Int("patched_on_active_count", report.Totals.PatchedOnActiveCount),
		slog.Int("closed_replaced_or_retired_count", report.Totals.ClosedReplacedOrRetiredCount),
		slog.Int("closed_scan_stopped_unverified_count", report.Totals.ClosedScanStoppedUnverifiedCount),
		slog.Int("newly_introduced_count", report.Totals.NewlyIntroducedCount),
		slog.Int("scan_lapse_warning_count", len(report.ScanLapseWarnings)),
		slog.Int("total_scan_lapse_warnings", report.TotalScanLapseWarnings),
		slog.Bool("scan_lapse_warnings_truncated", report.ScanLapseWarningsTruncated),
		slog.Int("matched_work_items", report.CorrelationSummary.MatchedWorkItems),
		slog.Int("ambiguous_work_items", report.CorrelationSummary.AmbiguousWorkItems),
		slog.Bool("truncated", report.Truncated),
	)
}

func validateRequest(req ProgressRequest) error {
	if req.Offset < 0 {
		return fmt.Errorf("%w: offset must be non-negative", ErrInvalidRequest)
	}
	if req.BaselineWindowDays < 0 {
		return fmt.Errorf("%w: baseline_window_days must be non-negative", ErrInvalidRequest)
	}
	if !req.BaselineDate.IsZero() && !req.CurrentDate.IsZero() {
		b := req.BaselineDate.UTC().Truncate(24 * time.Hour)
		c := req.CurrentDate.UTC().Truncate(24 * time.Hour)
		if c.Before(b) {
			return fmt.Errorf("%w: current_date (%s) precedes baseline_date (%s)", ErrInvalidRequest, c.Format("2006-01-02"), b.Format("2006-01-02"))
		}
	}
	return nil
}

func clampResultLimit(requested, fallback int) int {
	if requested <= 0 {
		return fallback
	}
	if requested > MaxResultLimit {
		return MaxResultLimit
	}
	return requested
}

func sliceOffsetLimit[T any](items []T, offset, limit int) ([]T, bool) {
	if offset >= len(items) {
		return nil, false
	}
	window := items[offset:]
	if len(window) > limit {
		return window[:limit], true
	}
	return window, false
}

func dedupeSortStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		if s != "" {
			seen[s] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
