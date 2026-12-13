// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

var handlerTracer = tracing.HandlerTracer()

// Handler serves GET /api/v0/security/remediation/progress.
type Handler struct {
	Service     Evaluator
	Profile     querycontract.QueryProfile
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
}

// NewPostgresEvaluator wires a production remediation.ProgressService over a
// read-only Postgres queryer. A nil reader returns nil so requests fail closed
// with 503.
func NewPostgresEvaluator(reader db.Queryer, logger *slog.Logger) Evaluator {
	if reader == nil {
		return nil
	}
	svc, err := remediation.NewProgressService(remediation.Config{
		Snapshots:      cloudposture.NewSnapshotReader(reader),
		Posture:        cloudposture.NewPostureReader(reader),
		Findings:       cloudposture.NewFindingReader(reader),
		Accounts:       cloudposture.NewAccountMetadataReader(reader),
		TrustedAdvisor: cloudposture.NewTrustedAdvisorReader(reader),
		WorkItems:      NewPostgresWorkItemReader(reader),
		Regressions:    NewPostgresRegressionReader(reader),
		Clock:          clock.System(),
		Logger:         logger,
	})
	if err != nil {
		return nil
	}
	return svc
}

// Mount registers GET /api/v0/security/remediation/progress on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/security/remediation/progress", h.getRemediationProgress)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

func (h *Handler) getRemediationProgress(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySecurityRemediationProgress, routeRemediationProgress, CapabilityRemediationProgress)
	defer span.End()

	finishErr := func(outcome string) {
		recordDuration(r.Context(), start, outcome)
		recordError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilityRemediationProgress) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, "remediation progress requires cloud posture read models", querycontract.ErrorCodeUnsupportedCapability, CapabilityRemediationProgress, h.profile(), querycontract.RequiredProfile(CapabilityRemediationProgress))
		return
	}

	req, summary, err := parseProgressRequest(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	scopeIDs := grantedScopeIDs(access)
	if access.Empty() || (access.Scoped() && len(scopeIDs) == 0) {
		recordDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := emptyResponse(summary, true)
		truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityRemediationProgress, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}
	if h == nil || h.Service == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "remediation progress service is unavailable")
		return
	}

	req.ScopeIDs = scopeIDs
	evalCtx, workItemTruncations := withWorkItemTruncationCollector(r.Context())
	report, err := h.Service.Evaluate(evalCtx, req)
	if err != nil {
		if errors.Is(err, remediation.ErrInvalidRequest) {
			finishErr("invalid_request")
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilityRemediationProgress) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "remediation progress evaluation failed")
		return
	}
	if reasons := workItemTruncations.Reasons(); len(reasons) > 0 {
		report.Truncated = true
		report.Truth.TruncationReasons = append(report.Truth.TruncationReasons, reasons...)
	}

	resp := responseFromReport(report, summary, access.Scoped())
	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilityRemediationProgress,
		querycontract.TruthBasisSemanticFacts,
		"evaluated longitudinal vulnerability diffs and Jira ticket verification from cloudposture snapshots, active posture/findings, and work_item facts",
	)
	truth.Omissions = buildOmissions(report)
	resp, truth = fitResponseBudget(resp, truth)

	recordDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", len(resp.Deltas)),
		attribute.Bool("eshu.truncated", resp.Truncated),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func responseFromReport(report remediation.ProgressReport, filters FilterSummary, scoped bool) Response {
	targeted := filters.Section != "" && filters.Section != SectionAll
	warnings := sliceForSection(targeted, filters.Section, SectionScanLapseWarnings, report.ScanLapseWarnings)
	totalWarnings := max(report.TotalScanLapseWarnings, len(warnings))
	resp := Response{
		BaselineDate: report.BaselineDate,
		CurrentDate:  report.CurrentDate,
		Totals:       report.Totals,
		DeltaBuckets: DeltaBuckets{
			PatchedOnActiveResource:         report.Totals.PatchedOnActiveCount,
			ClosedResourceReplacedOrRetired: report.Totals.ClosedReplacedOrRetiredCount,
			ClosedScanStoppedUnverified:     report.Totals.ClosedScanStoppedUnverifiedCount,
			NewlyIntroduced:                 report.Totals.NewlyIntroducedCount,
		},
		ByAccount:                  sliceForSection(targeted, filters.Section, SectionByAccount, report.ByAccount),
		ByResourceType:             nonNilSlice(report.ByResourceType),
		BySeverity:                 nonNilSlice(report.BySeverity),
		Deltas:                     sliceForSection(targeted, filters.Section, SectionDeltas, report.Deltas),
		ScanLapseWarnings:          warnings,
		TotalScanLapseWarnings:     totalWarnings,
		ScanLapseWarningsTruncated: report.ScanLapseWarningsTruncated && (!targeted || filters.Section == SectionScanLapseWarnings),
		CorrelationSummary:         report.CorrelationSummary,
		VerdictSummary:             report.VerdictSummary,
		TicketVerdicts:             sliceForSection(targeted, filters.Section, SectionTicketVerdicts, report.TicketVerdicts),
		UnticketedExposures:        sliceForSection(targeted, filters.Section, SectionUnticketedExposures, report.UnticketedExposures),
		Offset:                     filters.Offset,
		Truncated:                  report.Truncated,
		ReportTruth:                report.Truth,
		Filters:                    filters,
		Scoped:                     scoped,
	}
	resp.bindReportTotals(report)
	return resp
}

func buildOmissions(report remediation.ProgressReport) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	if !report.Truth.BaselineAvailable {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "baseline_snapshots",
			Detail:  "no_baseline_snapshot_available",
			Total:   0,
		})
	}
	if !report.Truth.WorkItemsEvaluated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "ticket_verdicts",
			Detail:  "work_items_not_evaluated",
			Total:   0,
		})
	}
	if !report.Truth.RegressionsEvaluated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "ami_regressions",
			Detail:  "regressions_not_evaluated",
			Total:   0,
		})
	}
	if report.Truth.ScanLapseDetected {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "scan_coverage",
			Detail:  "scan_lapse_unverified_closures",
			Total:   report.Totals.ClosedScanStoppedUnverifiedCount,
		})
	}
	for _, reason := range report.Truth.TruncationReasons {
		total := 0
		if reason == "scan_lapse_warnings_limit_reached" {
			total = max(report.TotalScanLapseWarnings, len(report.ScanLapseWarnings))
		}
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "truncation",
			Detail:  reason,
			Total:   total,
		})
	}
	return omissions
}

func parseProgressRequest(r *http.Request) (remediation.ProgressRequest, FilterSummary, error) {
	q := r.URL.Query()
	trimMax := func(key string, maxLen int) (string, error) {
		v := strings.TrimSpace(q.Get(key))
		if len(v) > maxLen {
			return "", fmt.Errorf("%s exceeds maximum length of %d", key, maxLen)
		}
		return v, nil
	}
	accountID, err := trimMax("account_id", 128)
	if err != nil {
		return remediation.ProgressRequest{}, FilterSummary{}, err
	}
	region, err := trimMax("region", 64)
	if err != nil {
		return remediation.ProgressRequest{}, FilterSummary{}, err
	}
	resourceType, err := trimMax("resource_type", 128)
	if err != nil {
		return remediation.ProgressRequest{}, FilterSummary{}, err
	}
	cveID, err := trimMax("cve_id", 64)
	if err != nil {
		return remediation.ProgressRequest{}, FilterSummary{}, err
	}
	projectKey, err := trimMax("project_key", 64)
	if err != nil {
		return remediation.ProgressRequest{}, FilterSummary{}, err
	}

	var baselineDate, currentDate time.Time
	baselineRaw := strings.TrimSpace(q.Get("baseline_date"))
	if baselineRaw != "" {
		parsed, perr := time.Parse("2006-01-02", baselineRaw)
		if perr != nil {
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("baseline_date must be YYYY-MM-DD")
		}
		baselineDate = parsed.UTC()
	}
	currentRaw := strings.TrimSpace(q.Get("current_date"))
	if currentRaw != "" {
		parsed, perr := time.Parse("2006-01-02", currentRaw)
		if perr != nil {
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("current_date must be YYYY-MM-DD")
		}
		currentDate = parsed.UTC()
	}
	if !baselineDate.IsZero() && !currentDate.IsZero() && currentDate.Before(baselineDate) {
		return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("current_date (%s) precedes baseline_date (%s)", currentRaw, baselineRaw)
	}

	windowDays := 0
	if raw := strings.TrimSpace(q.Get("baseline_window_days")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 1 || parsed > MaxBaselineWindowDays {
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("baseline_window_days must be an integer between 1 and %d", MaxBaselineWindowDays)
		}
		windowDays = parsed
	}
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 1 || parsed > MaxBoundLimit {
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxBoundLimit)
		}
		limit = parsed
	}
	maxDeltas := DefaultMaxDeltas
	if limit > 0 {
		maxDeltas = limit
	}
	if raw := strings.TrimSpace(q.Get("max_deltas")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 1 || parsed > MaxBoundLimit {
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("max_deltas must be an integer between 1 and %d", MaxBoundLimit)
		}
		maxDeltas = parsed
	}
	maxTickets := DefaultMaxTickets
	if limit > 0 {
		maxTickets = limit
	}
	if raw := strings.TrimSpace(q.Get("max_tickets")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 1 || parsed > MaxBoundLimit {
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("max_tickets must be an integer between 1 and %d", MaxBoundLimit)
		}
		maxTickets = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 0 || parsed > MaxOffset {
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("offset must be an integer between 0 and %d", MaxOffset)
		}
		offset = parsed
	}

	section := ""
	if q.Has("section") {
		switch v := strings.ToLower(strings.TrimSpace(q.Get("section"))); v {
		case SectionAll, SectionDeltas, SectionTicketVerdicts, SectionUnticketedExposures, SectionScanLapseWarnings, SectionByAccount:
			section = v
		default:
			return remediation.ProgressRequest{}, FilterSummary{}, fmt.Errorf("section must be one of all, deltas, ticket_verdicts, unticketed_exposures, scan_lapse_warnings, by_account")
		}
	}

	maxScanLapseWarnings := DefaultMaxScanLapseWarnings
	maxAccounts := DefaultMaxAccounts
	if limit > 0 {
		maxScanLapseWarnings = limit
		maxAccounts = limit
	}
	req := remediation.ProgressRequest{
		AccountID:            accountID,
		Region:               region,
		ResourceType:         resourceType,
		CVEID:                cveID,
		ProjectKey:           projectKey,
		BaselineDate:         baselineDate,
		BaselineWindowDays:   windowDays,
		CurrentDate:          currentDate,
		Section:              section,
		MaxDeltas:            maxDeltas,
		MaxTickets:           maxTickets,
		MaxScanLapseWarnings: maxScanLapseWarnings,
		MaxAccounts:          maxAccounts,
		Offset:               offset,
	}
	summary := FilterSummary{
		AccountID:          accountID,
		Region:             region,
		ResourceType:       resourceType,
		CVEID:              cveID,
		ProjectKey:         projectKey,
		BaselineDate:       baselineRaw,
		BaselineWindowDays: windowDays,
		CurrentDate:        currentRaw,
		Section:            section,
		Limit:              limit,
		MaxDeltas:          maxDeltas,
		MaxTickets:         maxTickets,
		Offset:             offset,
	}
	return req, summary, nil
}

func grantedScopeIDs(access querycontract.RepositoryAccessFilter) []string {
	if !access.Scoped() {
		return nil
	}
	seen := make(map[string]struct{})
	for _, s := range access.RepositorySearchIDs() {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			seen[trimmed] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func fitResponseBudget(resp Response, truth *querycontract.TruthEnvelope) (Response, *querycontract.TruthEnvelope) {
	resp.seedTotalsFloor()
	budget := MaxResponseBytes - mcpResourceFramingReserve
	if estimatedBytes(resp, truth) < budget {
		return resp, truth
	}
	var trimmedTruth *querycontract.TruthEnvelope
	if truth != nil {
		cp := *truth
		cp.Omissions = append([]querycontract.TruthOmission(nil), truth.Omissions...)
		trimmedTruth = &cp
	}
	trimSection := func(section string, origLen, omissionTotal int, apply func(n int) Response) {
		if origLen == 0 || estimatedBytes(resp, trimmedTruth) < budget {
			return
		}
		candTruth := trimmedTruth
		if candTruth != nil {
			cp := *candTruth
			cp.Truncated = true
			cp.Omissions = append(append([]querycontract.TruthOmission(nil), candTruth.Omissions...), querycontract.TruthOmission{
				Section: section,
				Detail:  "response_byte_budget",
				Total:   omissionTotal,
			})
			candTruth = &cp
		}
		lo, hi, best := 0, origLen, 0
		for lo <= hi {
			mid := lo + (hi-lo)/2
			c := apply(mid)
			c.Truncated = true
			c.ReportTruth.PartialOrTruncated = true
			c.recomputePagination()
			if estimatedBytes(c, candTruth) < budget {
				best = mid
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		resp = apply(best)
		resp.Truncated = true
		resp.ReportTruth.PartialOrTruncated = true
		resp.recomputePagination()
		trimmedTruth = candTruth
	}

	// Trim auxiliary scan_lapse_warnings first so large warning slices cannot
	// starve primary remediation sections (deltas, ticket_verdicts,
	// unticketed_exposures).
	origLapses := resp.ScanLapseWarnings
	totalLapses := max(resp.TotalScanLapseWarnings, len(origLapses))
	origLapsesTruncated := resp.ScanLapseWarningsTruncated
	trimSection("scan_lapse_warnings", len(origLapses), totalLapses, func(n int) Response {
		c := resp
		c.ScanLapseWarnings = origLapses[:n]
		c.TotalScanLapseWarnings = totalLapses
		c.ScanLapseWarningsTruncated = origLapsesTruncated || n < len(origLapses)
		return c
	})
	origDeltas := resp.Deltas
	trimSection("deltas", len(origDeltas), len(origDeltas), func(n int) Response {
		c := resp
		c.Deltas = origDeltas[:n]
		return c
	})
	origTickets := resp.TicketVerdicts
	trimSection("ticket_verdicts", len(origTickets), len(origTickets), func(n int) Response {
		c := resp
		c.TicketVerdicts = origTickets[:n]
		return c
	})
	origUnticketed := resp.UnticketedExposures
	trimSection("unticketed_exposures", len(origUnticketed), len(origUnticketed), func(n int) Response {
		c := resp
		c.UnticketedExposures = origUnticketed[:n]
		return c
	})
	origAccounts := resp.ByAccount
	trimSection("by_account", len(origAccounts), len(origAccounts), func(n int) Response {
		c := resp
		c.ByAccount = origAccounts[:n]
		return c
	})
	return resp, trimmedTruth
}

// estimatedBytes measures the JSON-string-escaped byte size of the canonical
// ResponseEnvelope as embedded in MCP's ResourceOnly content[].resource.text
// field (accounting for quote and backslash escaping) so responses fit strictly
// inside the 256 KiB MCP dispatch budget after ResourceOnly fallback.
func estimatedBytes(resp Response, truth *querycontract.TruthEnvelope) int {
	compact, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
	if err != nil {
		return MaxResponseBytes
	}
	escaped, err := json.Marshal(string(compact))
	if err != nil {
		return MaxResponseBytes
	}
	return len(escaped)
}
