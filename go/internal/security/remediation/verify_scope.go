// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func filterActiveFindings(in []cloudposture.FindingRow) []cloudposture.FindingRow {
	out := make([]cloudposture.FindingRow, 0, len(in))
	for _, f := range in {
		state := strings.ToUpper(strings.TrimSpace(f.RecordState))
		if state == "" || state == "ACTIVE" {
			out = append(out, f)
		}
	}
	return out
}

func isTrustedAdvisorOnly(corr TicketCorrelation) bool {
	return len(corr.TrustedAdvisorCheckIDs) > 0 &&
		len(corr.InstanceIDs) == 0 &&
		len(corr.ECRRepositories) == 0 &&
		len(corr.Fleets) == 0 &&
		len(corr.LaunchTemplateIDs) == 0 &&
		len(corr.CVEIDs) == 0
}

func isECROnly(corr TicketCorrelation) bool {
	return len(corr.ECRRepositories) > 0 &&
		len(corr.InstanceIDs) == 0 &&
		len(corr.LaunchTemplateIDs) == 0 &&
		len(corr.Fleets) == 0
}

func extractInstanceID(resourceID string) string {
	rid := strings.ToLower(strings.TrimSpace(resourceID))
	if inst := reEC2InstanceID.FindString(rid); inst != "" {
		return inst
	}
	return rid
}

func normalizeScopeFilter(f ScopeFilter) ScopeFilter {
	return ScopeFilter{
		AccountID:    strings.TrimSpace(f.AccountID),
		Region:       strings.ToLower(strings.TrimSpace(f.Region)),
		ResourceType: strings.ToUpper(strings.TrimSpace(f.ResourceType)),
		CVEID:        strings.ToUpper(strings.TrimSpace(f.CVEID)),
	}
}

func correlationIntersectsFilter(corr TicketCorrelation, filter ScopeFilter) bool {
	if filter.AccountID != "" {
		if corr.MatchStatus == MatchAmbiguous {
			if len(corr.CandidateAccountIDs) > 0 && !slices.Contains(corr.CandidateAccountIDs, filter.AccountID) {
				return false
			}
		} else if len(corr.AccountIDs) > 0 {
			if !slices.Contains(corr.AccountIDs, filter.AccountID) {
				return false
			}
		} else if len(corr.CVEIDs) == 0 && len(corr.TrustedAdvisorCheckIDs) == 0 {
			return false
		}
	}
	if filter.CVEID != "" {
		if isTrustedAdvisorOnly(corr) {
			return false
		}
		if len(corr.CVEIDs) > 0 && !slices.Contains(corr.CVEIDs, filter.CVEID) {
			return false
		}
	}
	return true
}

func requestFilterNarrowedTicketScope(corr TicketCorrelation, matchedPosture []cloudposture.PostureRow, filter ScopeFilter) bool {
	if filter.AccountID != "" {
		if len(corr.AccountIDs) != 1 || corr.AccountIDs[0] != filter.AccountID {
			return true
		}
		if hasAccountFilteredAnchor(corr.MatchReasons) && !hasOrgUniqueAccountAnchor(corr.MatchReasons) {
			return true
		}
	}
	if filter.Region != "" && !isTrustedAdvisorOnly(corr) {
		instanceOnly := len(corr.InstanceIDs) > 0 &&
			len(corr.ECRRepositories) == 0 &&
			len(corr.Fleets) == 0 &&
			len(corr.LaunchTemplateIDs) == 0
		if !instanceOnly || !allInstancesPresentInPosture(corr.InstanceIDs, matchedPosture) {
			return true
		}
	}
	if filter.ResourceType != "" && !isTrustedAdvisorOnly(corr) {
		instanceOnly := len(corr.InstanceIDs) > 0 &&
			len(corr.ECRRepositories) == 0 &&
			len(corr.Fleets) == 0 &&
			len(corr.LaunchTemplateIDs) == 0
		ecrOnly := isECROnly(corr)
		switch {
		case instanceOnly && filter.ResourceType == "AWS_EC2_INSTANCE":
		case ecrOnly && filter.ResourceType == "AWS_ECR_CONTAINER_IMAGE":
		default:
			return true
		}
	}
	if filter.CVEID != "" {
		if len(corr.CVEIDs) != 1 || corr.CVEIDs[0] != filter.CVEID || len(corr.TrustedAdvisorCheckIDs) > 0 {
			return true
		}
	}
	return false
}

func hasOrgUniqueAccountAnchor(reasons []string) bool {
	for _, r := range reasons {
		switch r {
		case "account_id", "ec2_instance_id", "launch_template_id", "account_alias", "account_label":
			return true
		}
	}
	return false
}

func hasAccountFilteredAnchor(reasons []string) bool {
	for _, r := range reasons {
		switch r {
		case "ecr_repository", "fleet_name", "trusted_advisor_check_id", "linked_repository_id":
			return true
		}
	}
	return false
}

func allInstancesPresentInPosture(instances []string, posture []cloudposture.PostureRow) bool {
	seen := make(map[string]struct{}, len(posture))
	for _, p := range posture {
		if inst := extractInstanceID(p.ResourceID); inst != "" {
			seen[inst] = struct{}{}
		}
	}
	for _, inst := range instances {
		if _, ok := seen[inst]; !ok {
			return false
		}
	}
	return len(instances) > 0
}

func matchesResourceTarget(corr TicketCorrelation, resourceID, repoName string) bool {
	hasInstanceTargets := len(corr.InstanceIDs) > 0
	hasRepoTargets := len(corr.ECRRepositories) > 0
	if !hasInstanceTargets && !hasRepoTargets {
		return true
	}
	if hasInstanceTargets && slices.Contains(corr.InstanceIDs, extractInstanceID(resourceID)) {
		return true
	}
	if hasRepoTargets && slices.Contains(corr.ECRRepositories, strings.ToLower(strings.TrimSpace(repoName))) {
		return true
	}
	return false
}

func matchPostureForTicket(corr TicketCorrelation, posture []cloudposture.PostureRow) []cloudposture.PostureRow {
	if len(corr.AccountIDs) == 0 && len(corr.InstanceIDs) == 0 && len(corr.ECRRepositories) == 0 && len(corr.Fleets) == 0 {
		return nil
	}
	fleetOnly := len(corr.AccountIDs) == 0 && len(corr.InstanceIDs) == 0 && len(corr.ECRRepositories) == 0 && len(corr.Fleets) > 0
	var out []cloudposture.PostureRow
	for _, p := range posture {
		if len(corr.AccountIDs) > 0 && !slices.Contains(corr.AccountIDs, strings.TrimSpace(p.AccountID)) {
			continue
		}
		if fleetOnly {
			if !slices.Contains(corr.Fleets, strings.ToLower(strings.TrimSpace(p.ResourceID))) {
				continue
			}
			out = append(out, p)
			continue
		}
		if !matchesResourceTarget(corr, p.ResourceID, p.RepositoryName) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func matchFindingsForTicket(corr TicketCorrelation, findings []cloudposture.FindingRow) []cloudposture.FindingRow {
	if isTrustedAdvisorOnly(corr) {
		return nil
	}
	if len(corr.AccountIDs) == 0 && len(corr.InstanceIDs) == 0 && len(corr.ECRRepositories) == 0 && len(corr.CVEIDs) == 0 {
		return nil
	}
	var out []cloudposture.FindingRow
	for _, f := range findings {
		if len(corr.AccountIDs) > 0 && !slices.Contains(corr.AccountIDs, strings.TrimSpace(f.AccountID)) {
			continue
		}
		if !matchesResourceTarget(corr, f.ResourceID, f.RepositoryName) {
			continue
		}
		if len(corr.CVEIDs) > 0 && !slices.Contains(corr.CVEIDs, strings.ToUpper(strings.TrimSpace(f.CVEID))) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func matchTrustedAdvisorForTicket(corr TicketCorrelation, checks []cloudposture.TrustedAdvisorCheckRow) []cloudposture.TrustedAdvisorCheckRow {
	if len(corr.TrustedAdvisorCheckIDs) == 0 {
		return nil
	}
	var out []cloudposture.TrustedAdvisorCheckRow
	for _, c := range checks {
		if !slices.Contains(corr.TrustedAdvisorCheckIDs, strings.ToLower(strings.TrimSpace(c.CheckID))) {
			continue
		}
		if len(corr.AccountIDs) > 0 && !slices.Contains(corr.AccountIDs, strings.TrimSpace(c.AccountID)) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func matchRegressionsForTicket(item WorkItem, corr TicketCorrelation, regressions []AMIRegressionSignal) []string {
	ids := map[string]struct{}{}
	for _, r := range regressions {
		if !regressionMatchesTicket(item, corr, r) {
			continue
		}
		label := strings.TrimSpace(r.LaunchTemplateID)
		if label == "" {
			label = strings.TrimSpace(r.AutoScalingGroup)
		}
		if label == "" {
			label = fmt.Sprintf("%s:%s", strings.TrimSpace(r.AccountID), strings.TrimSpace(r.RegressedAMIID))
		}
		ids[label] = struct{}{}
	}
	return slices.Sorted(maps.Keys(ids))
}

func regressionMatchesTicket(item WorkItem, corr TicketCorrelation, r AMIRegressionSignal) bool {
	if isTrustedAdvisorOnly(corr) || isECROnly(corr) {
		return false
	}
	if lt := strings.ToLower(strings.TrimSpace(r.LaunchTemplateID)); lt != "" && slices.Contains(corr.LaunchTemplateIDs, lt) {
		return true
	}
	if asg := strings.ToLower(strings.TrimSpace(r.AutoScalingGroup)); asg != "" && slices.Contains(corr.Fleets, asg) {
		return true
	}
	if ltName := strings.ToLower(strings.TrimSpace(r.LaunchTemplateName)); ltName != "" && slices.Contains(corr.Fleets, ltName) {
		return true
	}
	if rid := extractInstanceID(r.ResourceID); rid != "" && slices.Contains(corr.InstanceIDs, rid) {
		return true
	}
	if repo := normalizeRepoID(r.RepositoryID); repo != "" && containsNormalizedRepoID(item.LinkedRepositoryIDs, repo) {
		if len(corr.AccountIDs) == 0 || strings.TrimSpace(r.AccountID) == "" || slices.Contains(corr.AccountIDs, strings.TrimSpace(r.AccountID)) {
			return true
		}
	}
	acct := strings.TrimSpace(r.AccountID)
	if acct == "" || !slices.Contains(corr.AccountIDs, acct) {
		return false
	}
	hasSpecificComputeTarget := len(corr.LaunchTemplateIDs) > 0 || len(corr.Fleets) > 0 || len(corr.InstanceIDs) > 0
	if hasSpecificComputeTarget {
		return false
	}
	if len(corr.CVEIDs) > 0 {
		for _, cve := range r.ReintroducedCVEs {
			if slices.Contains(corr.CVEIDs, strings.ToUpper(strings.TrimSpace(cve))) {
				return true
			}
		}
		return false
	}
	return true
}

func countOpenScopeFindings(
	corr TicketCorrelation,
	matchedPosture []cloudposture.PostureRow,
	matchedFindings []cloudposture.FindingRow,
	matchedTA []cloudposture.TrustedAdvisorCheckRow,
) (int, int, int) {
	openFindings := len(matchedFindings)
	openCriticals := 0
	for _, f := range matchedFindings {
		if normalizeSeverity(f.SeverityLabel) == "CRITICAL" {
			openCriticals++
		}
	}

	// When ticket is NOT narrowed to specific CVEs or TA checks, cross-check
	// posture aggregate counters so posture-only criticals are never missed.
	if len(corr.CVEIDs) == 0 && len(corr.TrustedAdvisorCheckIDs) == 0 {
		var postureTotal, postureCrit int64
		for _, p := range matchedPosture {
			postureTotal += p.TotalFindingsCount
			postureCrit += p.CriticalCount
		}
		if int(postureTotal) > openFindings {
			openFindings = int(postureTotal)
		}
		if int(postureCrit) > openCriticals {
			openCriticals = int(postureCrit)
		}
	}

	openTAErrors := 0
	for _, ta := range matchedTA {
		st := strings.ToUpper(strings.TrimSpace(ta.Status))
		if st == "ERROR" || st == "WARNING" {
			count := int(ta.ErrorCount + ta.WarningCount)
			if count <= 0 {
				count = 1
			}
			openTAErrors += count
			openFindings += count
		}
	}
	return openFindings, openCriticals, openTAErrors
}
