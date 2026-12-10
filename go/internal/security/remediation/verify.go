// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// ScopeFilter records request-level filters that narrowed the loaded findings
// and posture slices so VerifyTickets can filter out-of-scope tickets and
// prevent false VERIFIED_DONE verdicts when a ticket's scope is broader than
// the loaded evidence.
type ScopeFilter struct {
	AccountID    string
	Region       string
	ResourceType string
	CVEID        string
}

// VerificationInput bundles correlated Jira tickets with live cloud posture,
// findings, Trusted Advisor checks, and optional IaC AMI regressions.
type VerificationInput struct {
	EvaluatedAt             time.Time
	BaselineDate            time.Time
	ScanFreshnessWindow     time.Duration
	StallThreshold          time.Duration
	Filter                  ScopeFilter
	FindingsTruncated       bool
	PostureTruncated        bool
	TrustedAdvisorTruncated bool
	RegressionsTruncated    bool
	AccountsTruncated       bool
	WorkItems               []WorkItem
	Correlations            []TicketCorrelation
	Accounts                []cloudposture.AccountMetadataRow
	Posture                 []cloudposture.PostureRow
	Findings                []cloudposture.FindingRow
	Regressions             []AMIRegressionSignal
	TrustedAdvisorChecks    []cloudposture.TrustedAdvisorCheckRow
}

// VerificationResult contains deterministic ticket verification verdicts,
// bidirectional unticketed high/critical exposures, and summary counts.
type VerificationResult struct {
	Verdicts            []TicketVerification
	UnticketedExposures []UnticketedExposure
	Summary             VerdictSummary
}

type ticketEvalContext struct {
	now                  time.Time
	baselineDate         time.Time
	freshness            time.Duration
	stallThreshold       time.Duration
	filter               ScopeFilter
	findingsTruncated    bool
	postureTruncated     bool
	taTruncated          bool
	regressionsTruncated bool
	accountsTruncated    bool
	posture              []cloudposture.PostureRow
	activeFindings       []cloudposture.FindingRow
	regressions          []AMIRegressionSignal
	taChecks             []cloudposture.TrustedAdvisorCheckRow
}

// VerifyTickets computes automated verification verdicts across correlated
// Jira work items and identifies high/critical cloud posture lacking an
// assigned Jira ticket.
func VerifyTickets(input VerificationInput) VerificationResult {
	freshness := input.ScanFreshnessWindow
	if freshness <= 0 {
		freshness = DefaultScanFreshnessWindow
	}
	stallThreshold := input.StallThreshold
	if stallThreshold <= 0 {
		stallThreshold = DefaultStallThreshold
	}
	now := input.EvaluatedAt.UTC()
	filter := normalizeScopeFilter(input.Filter)

	itemByKey := make(map[string]WorkItem, len(input.WorkItems))
	for _, it := range input.WorkItems {
		itemByKey[strings.ToUpper(strings.TrimSpace(it.WorkItemKey))] = it
	}

	activeFindings := filterActiveFindings(input.Findings)
	evalCtx := ticketEvalContext{
		now:                  now,
		baselineDate:         input.BaselineDate.UTC(),
		freshness:            freshness,
		stallThreshold:       stallThreshold,
		filter:               filter,
		findingsTruncated:    input.FindingsTruncated,
		postureTruncated:     input.PostureTruncated,
		taTruncated:          input.TrustedAdvisorTruncated,
		regressionsTruncated: input.RegressionsTruncated,
		accountsTruncated:    input.AccountsTruncated,
		posture:              input.Posture,
		activeFindings:       activeFindings,
		regressions:          input.Regressions,
		taChecks:             input.TrustedAdvisorChecks,
	}

	verdicts := make([]TicketVerification, 0, len(input.Correlations))
	var summary VerdictSummary

	for _, corr := range input.Correlations {
		if corr.MatchStatus == MatchUnlinked {
			continue
		}
		if !correlationIntersectsFilter(corr, filter) {
			continue
		}
		item := itemByKey[corr.WorkItemKey]
		v := evaluateSingleTicket(item, corr, evalCtx)
		verdicts = append(verdicts, v)
		tallyVerdict(&summary, v.Verdict)
	}

	sort.Slice(verdicts, func(i, j int) bool {
		if vo1, vo2 := verdictSortOrder(verdicts[i].Verdict), verdictSortOrder(verdicts[j].Verdict); vo1 != vo2 {
			return vo1 < vo2
		}
		return verdicts[i].WorkItemKey < verdicts[j].WorkItemKey
	})

	unticketed := detectUnticketedExposures(input.Accounts, input.Posture, activeFindings, verdicts, itemByKey)
	summary.UnticketedExposures = len(unticketed)

	return VerificationResult{
		Verdicts:            verdicts,
		UnticketedExposures: unticketed,
		Summary:             summary,
	}
}

func evaluateSingleTicket(
	item WorkItem,
	corr TicketCorrelation,
	ctx ticketEvalContext,
) TicketVerification {
	assigned := isWorkItemAssigned(item)
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = strings.TrimSpace(item.Summary)
	}
	base := TicketVerification{
		WorkItemKey:    corr.WorkItemKey,
		ProjectKey:     strings.ToUpper(strings.TrimSpace(item.ProjectKey)),
		Title:          title,
		Status:         strings.TrimSpace(item.Status),
		StatusCategory: strings.TrimSpace(item.StatusCategory),
		Assignee:       strings.TrimSpace(item.Assignee),
		Assigned:       assigned,
		UpdatedAt:      cloneTimePtr(item.UpdatedAt),
		ResolvedAt:     cloneTimePtr(item.ResolvedAt),
		Correlation:    corr,
	}

	if corr.MatchStatus == MatchAmbiguous {
		base.Verdict = VerdictAmbiguousTarget
		base.VerdictReason = "ambiguous_target_requires_disambiguation"
		return base
	}

	matchedPosture := matchPostureForTicket(corr, ctx.posture)
	matchedFindings := matchFindingsForTicket(corr, ctx.activeFindings)
	matchedTA := matchTrustedAdvisorForTicket(corr, ctx.taChecks)
	matchedRegr := matchRegressionsForTicket(item, corr, ctx.regressions)

	openFindings, openCriticals, openTAErrors := countOpenScopeFindings(corr, matchedPosture, matchedFindings, matchedTA)
	scanLapsed, lapseReasons := assessTicketScanHealth(corr, matchedPosture, matchedTA, ctx.baselineDate, ctx.now, ctx.freshness)
	if relevantQueryTruncated(item, corr, ctx) {
		scanLapsed = true
		lapseReasons = append(lapseReasons, "current_query_truncated")
	}
	if requestFilterNarrowedTicketScope(corr, matchedPosture, ctx.filter) {
		scanLapsed = true
		lapseReasons = append(lapseReasons, "request_filter_narrowed_ticket_scope")
	}
	lapseReasons = dedupeSortStrings(lapseReasons)

	base.OpenFindingsCount = openFindings
	base.OpenCriticalCount = openCriticals
	base.ScanLapsed = scanLapsed
	base.ScanLapseReasons = lapseReasons
	base.MatchedRegressionIDs = matchedRegr

	done := isWorkItemDone(item)
	stalled, stallDays := computeStallDuration(item, ctx.now, ctx.stallThreshold)
	if !done && stalled {
		base.StalledDurationDays = stallDays
	}

	// 1. Active IaC Launch Template AMI patch regression takes priority when
	// the ticket was Done/patched or targeted the regressed fleet/AMI.
	if len(matchedRegr) > 0 && (done || targetsAMIOrFleet(item, corr)) {
		base.Verdict = VerdictRegressedByIaC
		base.VerdictReason = "active_launch_template_ami_regression"
		return base
	}

	// 2. Ticket marked Done / Closed / Resolved.
	if done {
		if openCriticals > 0 || (len(corr.CVEIDs) > 0 && openFindings > 0) || (len(corr.TrustedAdvisorCheckIDs) > 0 && openTAErrors > 0) {
			base.Verdict = VerdictDoneWithRemainingCriticals
			base.VerdictReason = "done_ticket_with_active_critical_or_targeted_findings"
			return base
		}
		if openFindings > 0 {
			base.Verdict = VerdictDoneWithRemainingFindings
			base.VerdictReason = "done_ticket_with_remaining_non_critical_findings"
			return base
		}
		if scanLapsed {
			base.Verdict = VerdictScanLapsedUnverified
			switch {
			case slices.Contains(lapseReasons, "current_query_truncated"):
				base.VerdictReason = "current_query_truncated"
			case slices.Contains(lapseReasons, "request_filter_narrowed_ticket_scope"):
				base.VerdictReason = "request_filter_narrowed_ticket_scope"
			default:
				base.VerdictReason = "done_ticket_blocked_by_scan_lapse"
			}
			return base
		}
		base.Verdict = VerdictVerifiedDone
		base.VerdictReason = "zero_open_findings_with_active_scan_coverage"
		return base
	}

	// 3. Ticket is open / in-progress / todo.
	if !assigned && openFindings > 0 {
		base.Verdict = VerdictUnassigned
		base.VerdictReason = "open_ticket_without_assignee"
		return base
	}
	if assigned && stalled && openFindings > 0 {
		base.Verdict = VerdictStalledInProgress
		base.VerdictReason = "assigned_ticket_exceeded_stall_threshold"
		return base
	}
	base.Verdict = VerdictInProgressActive
	if openFindings == 0 && !scanLapsed {
		base.VerdictReason = "findings_resolved_ticket_still_open"
	} else {
		base.VerdictReason = "active_remediation_in_progress"
	}
	return base
}

func isWorkItemAssigned(item WorkItem) bool {
	if strings.TrimSpace(item.Assignee) != "" {
		return true
	}
	return item.AssigneePresent != nil && *item.AssigneePresent
}

func isWorkItemDone(item WorkItem) bool {
	cat := strings.ToLower(strings.TrimSpace(item.StatusCategory))
	st := strings.ToLower(strings.TrimSpace(item.Status))
	if st == "reopened" || st == "in progress" || st == "open" || st == "to do" || st == "todo" {
		return false
	}
	switch cat {
	case "to do", "todo", "in progress", "new", "indeterminate", "open":
		return false
	case "done", "closed", "resolved", "complete", "completed":
		return true
	}
	switch st {
	case "done", "closed", "resolved", "fixed", "verified", "complete", "completed":
		return true
	}
	if st != "" || cat != "" {
		return false
	}
	return item.ResolvedAt != nil && !item.ResolvedAt.IsZero()
}

func computeStallDuration(item WorkItem, now time.Time, threshold time.Duration) (bool, int) {
	ref := item.UpdatedAt
	if ref == nil || ref.IsZero() {
		ref = item.CreatedAt
	}
	if ref == nil || ref.IsZero() || now.IsZero() {
		return false, 0
	}
	elapsed := now.Sub(ref.UTC())
	if elapsed < threshold {
		return false, 0
	}
	return true, int(elapsed / (24 * time.Hour))
}

func targetsAMIOrFleet(item WorkItem, corr TicketCorrelation) bool {
	if isTrustedAdvisorOnly(corr) || isECROnly(corr) {
		return false
	}
	if len(corr.Fleets) > 0 || len(corr.LaunchTemplateIDs) > 0 {
		return true
	}
	corpus := strings.ToLower(buildSearchCorpus(item))
	return strings.Contains(corpus, "ami-") || strings.Contains(corpus, "launch template") || containsTokenBoundary(corpus, "asg")
}

func tallyVerdict(s *VerdictSummary, v TicketVerdict) {
	switch v {
	case VerdictVerifiedDone:
		s.VerifiedDone++
	case VerdictScanLapsedUnverified:
		s.ScanLapsedUnverified++
	case VerdictDoneWithRemainingCriticals:
		s.DoneWithRemainingCriticals++
	case VerdictDoneWithRemainingFindings:
		s.DoneWithRemainingFindings++
	case VerdictRegressedByIaC:
		s.RegressedByIaC++
	case VerdictStalledInProgress:
		s.StalledInProgress++
	case VerdictUnassigned:
		s.UnassignedTickets++
	case VerdictInProgressActive:
		s.InProgressActive++
	case VerdictAmbiguousTarget:
		s.AmbiguousTargets++
	}
}

func verdictSortOrder(v TicketVerdict) int {
	switch v {
	case VerdictRegressedByIaC:
		return 0
	case VerdictDoneWithRemainingCriticals:
		return 1
	case VerdictScanLapsedUnverified:
		return 2
	case VerdictDoneWithRemainingFindings:
		return 3
	case VerdictUnassigned:
		return 4
	case VerdictStalledInProgress:
		return 5
	case VerdictAmbiguousTarget:
		return 6
	case VerdictInProgressActive:
		return 7
	case VerdictVerifiedDone:
		return 8
	default:
		return 9
	}
}
