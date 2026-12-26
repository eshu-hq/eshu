// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func relevantQueryTruncated(item WorkItem, corr TicketCorrelation, ctx ticketEvalContext) bool {
	if ctx.accountsTruncated && reliedOnAliasOrLabelWithoutAccountID(corr.MatchReasons) {
		return true
	}
	if isTrustedAdvisorOnly(corr) {
		return ctx.taTruncated
	}
	if ctx.findingsTruncated || ctx.postureTruncated {
		return true
	}
	if len(corr.TrustedAdvisorCheckIDs) > 0 && ctx.taTruncated {
		return true
	}
	if (targetsAMIOrFleet(item, corr) || slices.Contains(corr.MatchReasons, "linked_repository_id")) && ctx.regressionsTruncated {
		return true
	}
	return false
}

func reliedOnAliasOrLabelWithoutAccountID(reasons []string) bool {
	hasAliasOrLabel := false
	for _, r := range reasons {
		switch r {
		case "account_id":
			return false
		case "account_alias", "account_label":
			hasAliasOrLabel = true
		}
	}
	return hasAliasOrLabel
}

func isVulnerabilityScannerService(sourceService string) bool {
	svc := strings.ToLower(strings.TrimSpace(sourceService))
	switch svc {
	case "", "inspector2", "inspector", "ecr_scan", "trivy", "grype", "qualys", "tenable", "crowdstrike", "wiz", "defender":
		return true
	case "securityhub", "config", "trusted_advisor", "trustedadvisor", "iam", "guardduty", "macie":
		return false
	default:
		return strings.Contains(svc, "inspector") || strings.Contains(svc, "scan") || strings.Contains(svc, "vuln")
	}
}

func assessTicketScanHealth(
	corr TicketCorrelation,
	matchedPosture []cloudposture.PostureRow,
	matchedTA []cloudposture.TrustedAdvisorCheckRow,
	baselineDate, now time.Time,
	freshness time.Duration,
) (bool, []string) {
	if isTrustedAdvisorOnly(corr) {
		return assessTrustedAdvisorHealth(corr, matchedTA, baselineDate, now, freshness)
	}

	reasons := map[string]struct{}{}
	if len(corr.TrustedAdvisorCheckIDs) > 0 {
		if _, taReasons := assessTrustedAdvisorHealth(corr, matchedTA, baselineDate, now, freshness); len(taReasons) > 0 {
			for _, r := range taReasons {
				reasons[r] = struct{}{}
			}
		}
	}

	relevantPosture := matchedPosture
	if len(corr.CVEIDs) > 0 {
		scannerPosture := make([]cloudposture.PostureRow, 0, len(matchedPosture))
		for _, p := range matchedPosture {
			if isVulnerabilityScannerService(p.SourceService) {
				scannerPosture = append(scannerPosture, p)
			}
		}
		if len(scannerPosture) == 0 {
			reasons["no_vulnerability_scanner_posture_in_ticket_scope"] = struct{}{}
			return true, slices.Sorted(maps.Keys(reasons))
		}
		relevantPosture = scannerPosture
	}

	if len(relevantPosture) == 0 {
		reasons["no_active_posture_in_ticket_scope"] = struct{}{}
		return true, slices.Sorted(maps.Keys(reasons))
	}

	healthyAccounts := map[string]struct{}{}
	healthyInstances := map[string]struct{}{}
	healthyRepos := map[string]struct{}{}
	for _, p := range relevantPosture {
		cov := resourceCoverage{
			scanStatus:    normalizeScanStatus(p.ScanStatus),
			truncated:     p.Truncated,
			active:        true,
			lastScannedAt: cloneTimePtr(p.LastScannedAt),
		}
		if ok, reason := isCoverageHealthyAndFresh(cov, baselineDate, now, freshness); !ok {
			reasons[reason] = struct{}{}
			continue
		}
		if acct := strings.TrimSpace(p.AccountID); acct != "" {
			healthyAccounts[acct] = struct{}{}
		}
		if inst := extractInstanceID(p.ResourceID); inst != "" {
			healthyInstances[inst] = struct{}{}
		}
		if repo := strings.ToLower(strings.TrimSpace(p.RepositoryName)); repo != "" {
			healthyRepos[repo] = struct{}{}
		}
	}

	for _, acct := range corr.AccountIDs {
		if _, ok := healthyAccounts[acct]; !ok {
			reasons["missing_posture_for_targeted_account"] = struct{}{}
		}
	}
	for _, inst := range corr.InstanceIDs {
		if _, ok := healthyInstances[inst]; !ok {
			reasons["missing_posture_for_targeted_instance"] = struct{}{}
		}
	}
	for _, repo := range corr.ECRRepositories {
		if _, ok := healthyRepos[repo]; !ok {
			reasons["missing_posture_for_targeted_ecr_repository"] = struct{}{}
		}
	}

	if len(reasons) > 0 {
		return true, slices.Sorted(maps.Keys(reasons))
	}
	return false, nil
}

func assessTrustedAdvisorHealth(
	corr TicketCorrelation,
	matchedTA []cloudposture.TrustedAdvisorCheckRow,
	baselineDate, now time.Time,
	freshness time.Duration,
) (bool, []string) {
	if len(matchedTA) == 0 {
		return true, []string{"no_trusted_advisor_observation_in_ticket_scope"}
	}
	reasons := map[string]struct{}{}
	observedChecks := map[string]struct{}{}
	observedAccounts := map[string]struct{}{}
	observedPairs := map[[2]string]struct{}{}

	for _, ta := range matchedTA {
		cid := strings.ToLower(strings.TrimSpace(ta.CheckID))
		acct := strings.TrimSpace(ta.AccountID)
		st := strings.ToUpper(strings.TrimSpace(ta.Status))
		if st != "OK" && st != "ERROR" && st != "WARNING" {
			if st == "" {
				st = "UNKNOWN"
			}
			reasons[fmt.Sprintf("trusted_advisor_status_%s", strings.ToLower(st))] = struct{}{}
			continue
		}
		if ta.LastUpdatedAt == nil || ta.LastUpdatedAt.IsZero() {
			reasons["missing_trusted_advisor_last_updated_at"] = struct{}{}
			continue
		}
		updated := ta.LastUpdatedAt.UTC()
		if !baselineDate.IsZero() && updated.Before(baselineDate) {
			reasons["trusted_advisor_older_than_baseline"] = struct{}{}
			continue
		}
		if !now.IsZero() && updated.After(now) {
			reasons["trusted_advisor_in_future_relative_to_evaluation"] = struct{}{}
			continue
		}
		if !now.IsZero() && freshness > 0 && updated.Before(now.Add(-freshness)) {
			reasons["trusted_advisor_stale_beyond_freshness_window"] = struct{}{}
			continue
		}
		observedChecks[cid] = struct{}{}
		observedAccounts[acct] = struct{}{}
		observedPairs[[2]string{acct, cid}] = struct{}{}
	}

	for _, cid := range corr.TrustedAdvisorCheckIDs {
		if len(corr.AccountIDs) == 0 {
			if _, ok := observedChecks[cid]; !ok {
				reasons["missing_trusted_advisor_check_observation"] = struct{}{}
			}
			continue
		}
		for _, acct := range corr.AccountIDs {
			if _, ok := observedPairs[[2]string{acct, cid}]; !ok {
				reasons["missing_trusted_advisor_check_observation"] = struct{}{}
			}
		}
	}
	for _, acct := range corr.AccountIDs {
		if _, ok := observedAccounts[acct]; !ok {
			reasons["missing_trusted_advisor_account_observation"] = struct{}{}
		}
	}

	if len(reasons) > 0 {
		return true, slices.Sorted(maps.Keys(reasons))
	}
	return false, nil
}

func detectUnticketedExposures(
	accounts []cloudposture.AccountMetadataRow,
	posture []cloudposture.PostureRow,
	activeFindings []cloudposture.FindingRow,
	verdicts []TicketVerification,
	itemByKey map[string]WorkItem,
) []UnticketedExposure {
	aliasByAcct := make(map[string]string, len(accounts))
	for _, a := range accounts {
		aliasByAcct[strings.TrimSpace(a.AccountID)] = strings.TrimSpace(a.Alias)
	}

	type resExposure struct {
		accountID    string
		region       string
		resourceType string
		resourceID   string
		repoName     string
		crit         int64
		high         int64
		fromPosture  bool
	}
	exposures := map[resourceKey]*resExposure{}
	for _, p := range posture {
		if p.CriticalCount <= 0 && p.HighCount <= 0 {
			continue
		}
		rk := normalizeResourceKey(p.Provider, p.SourceService, p.AccountID, p.Region, p.ResourceType, p.ResourceID)
		repoName := strings.ToLower(strings.TrimSpace(p.RepositoryName))
		if existing, ok := exposures[rk]; ok {
			existing.crit = max(existing.crit, p.CriticalCount)
			existing.high = max(existing.high, p.HighCount)
			if existing.repoName == "" && repoName != "" {
				existing.repoName = repoName
			}
			continue
		}
		exposures[rk] = &resExposure{
			accountID:    rk.accountID,
			region:       rk.region,
			resourceType: rk.resourceType,
			resourceID:   rk.resourceID,
			repoName:     repoName,
			crit:         p.CriticalCount,
			high:         p.HighCount,
			fromPosture:  true,
		}
	}
	for _, f := range activeFindings {
		sev := normalizeSeverity(f.SeverityLabel)
		if sev != "CRITICAL" && sev != "HIGH" {
			continue
		}
		rk := normalizeResourceKey(f.Provider, f.SourceService, f.AccountID, f.Region, f.ResourceType, f.ResourceID)
		e, exists := exposures[rk]
		if exists && e.fromPosture {
			continue
		}
		if !exists {
			e = &resExposure{
				accountID:    rk.accountID,
				region:       rk.region,
				resourceType: rk.resourceType,
				resourceID:   rk.resourceID,
				repoName:     strings.ToLower(strings.TrimSpace(f.RepositoryName)),
				fromPosture:  false,
			}
			exposures[rk] = e
		}
		if sev == "CRITICAL" {
			e.crit++
		} else {
			e.high++
		}
	}

	var out []UnticketedExposure
	for _, e := range exposures {
		if hasAssignedTicketCoverage(e.accountID, e.resourceID, e.repoName, verdicts, itemByKey) {
			continue
		}
		out = append(out, UnticketedExposure{
			AccountID:     e.accountID,
			AccountAlias:  aliasByAcct[e.accountID],
			Region:        e.region,
			ResourceType:  e.resourceType,
			ResourceID:    e.resourceID,
			CriticalCount: e.crit,
			HighCount:     e.high,
			Verdict:       VerdictUnassigned,
			Reason:        "high_or_critical_posture_without_assigned_jira_ticket",
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CriticalCount != out[j].CriticalCount {
			return out[i].CriticalCount > out[j].CriticalCount
		}
		if out[i].HighCount != out[j].HighCount {
			return out[i].HighCount > out[j].HighCount
		}
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		if out[i].Region != out[j].Region {
			return out[i].Region < out[j].Region
		}
		if out[i].ResourceType != out[j].ResourceType {
			return out[i].ResourceType < out[j].ResourceType
		}
		return out[i].ResourceID < out[j].ResourceID
	})
	return out
}

func hasAssignedTicketCoverage(accountID, resourceID, repoName string, verdicts []TicketVerification, itemByKey map[string]WorkItem) bool {
	instID := extractInstanceID(resourceID)
	for _, v := range verdicts {
		if !v.Assigned || v.Correlation.MatchStatus != MatchMatched {
			continue
		}
		if isWorkItemDone(itemByKey[v.WorkItemKey]) {
			continue
		}
		if isTrustedAdvisorOnly(v.Correlation) {
			continue
		}
		if len(v.Correlation.InstanceIDs) > 0 && slices.Contains(v.Correlation.InstanceIDs, instID) {
			if len(v.Correlation.AccountIDs) == 0 || slices.Contains(v.Correlation.AccountIDs, accountID) {
				return true
			}
		}
		if repoName != "" && len(v.Correlation.ECRRepositories) > 0 && slices.Contains(v.Correlation.ECRRepositories, repoName) {
			if len(v.Correlation.AccountIDs) == 0 || slices.Contains(v.Correlation.AccountIDs, accountID) {
				return true
			}
		}
		if slices.Contains(v.Correlation.AccountIDs, accountID) &&
			len(v.Correlation.InstanceIDs) == 0 &&
			len(v.Correlation.ECRRepositories) == 0 &&
			len(v.Correlation.CVEIDs) == 0 {
			return true
		}
	}
	return false
}
