// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

type actionAccumulator struct {
	actionID          string
	category          string
	title             string
	recommendedFix    string
	pkgName           string
	fixedVersion      string
	repos             map[string]struct{}
	cloudFindingCount int
	cloudSevScore     int
	toxicHosts        map[string]struct{}
	maxToxicRisk      int
	maxCodeSevWeight  int
	exploitAvailable  bool
	fixAvailable      bool
	evidence          map[string]struct{}
}

func newActionAccumulator(actionID, category, title, fix string) *actionAccumulator {
	return &actionAccumulator{
		actionID:       actionID,
		category:       category,
		title:          title,
		recommendedFix: fix,
		repos:          map[string]struct{}{},
		toxicHosts:     map[string]struct{}{},
		evidence:       map[string]struct{}{},
	}
}

func (a *actionAccumulator) addEvidence(handle string) {
	handle = strings.TrimSpace(handle)
	if handle != "" {
		a.evidence[handle] = struct{}{}
	}
}

func ensureActionBucket(buckets map[string]*actionAccumulator, id, cat, title, fix string) *actionAccumulator {
	if existing, ok := buckets[id]; ok {
		return existing
	}
	acc := newActionAccumulator(id, cat, title, fix)
	buckets[id] = acc
	return acc
}

func rankRemediationActions(
	codeRows []impact.FindingRow,
	cloudRows []map[string]any,
	edgeRows []map[string]any,
	toxicRows []map[string]any,
	secretRows []codequery.HardcodedSecretFindingRow,
) []RemediationAction {
	buckets := map[string]*actionAccumulator{}
	toxicHostSet := accumulateToxicActions(buckets, toxicRows)
	findingResources := indexFindingResources(edgeRows)
	accumulateCodeActions(buckets, codeRows)
	accumulateCloudActions(buckets, cloudRows, findingResources, toxicHostSet)
	accumulateSecretActions(buckets, secretRows)
	return scoreAndSortActions(buckets)
}

func accumulateToxicActions(buckets map[string]*actionAccumulator, toxicRows []map[string]any) map[string]int {
	toxicHostSet := map[string]int{}
	for _, row := range toxicRows {
		hostUID := stringValue(row["host_uid"])
		risk := intValue(row["risk_score"])
		if hostUID != "" && risk > toxicHostSet[hostUID] {
			toxicHostSet[hostUID] = risk
		}
		ruleID := stringValue(row["rule_id"])
		if ruleID == "" {
			ruleID = "toxic_host"
		}
		title := truncateText(stringValue(row["title"]), maxSummaryBytes)
		if title == "" {
			title = fmt.Sprintf("Remediate toxic host rule %s", ruleID)
		}
		acc := ensureActionBucket(buckets, fmt.Sprintf("host:%s", ruleID), "host_posture", title, fmt.Sprintf("Eliminate toxic combination factors for rule %s", ruleID))
		if hostUID != "" {
			acc.toxicHosts[hostUID] = struct{}{}
			acc.addEvidence(hostUID)
		}
		if risk > acc.maxToxicRisk {
			acc.maxToxicRisk = risk
		}
		acc.addEvidence(stringValue(row["uid"]))
	}
	return toxicHostSet
}

func indexFindingResources(edgeRows []map[string]any) map[string][]string {
	findingResources := map[string][]string{}
	for _, er := range edgeRows {
		fuid := stringValue(er["finding_uid"])
		ruid := stringValue(er["uid"])
		if fuid != "" && ruid != "" {
			findingResources[fuid] = append(findingResources[fuid], ruid)
		}
	}
	return findingResources
}

func accumulateCodeActions(buckets map[string]*actionAccumulator, codeRows []impact.FindingRow) {
	for _, row := range codeRows {
		if strings.HasPrefix(row.Status, "not_affected") {
			continue
		}
		cve := strings.ToUpper(strings.TrimSpace(row.CVEID))
		var actionID, title string
		if cve != "" {
			actionID = fmt.Sprintf("dep:%s", cve)
			title = fmt.Sprintf("Upgrade dependency for %s", cve)
		} else if row.PackageID != "" {
			actionID = fmt.Sprintf("dep:pkg:%s", row.PackageID)
			title = fmt.Sprintf("Upgrade vulnerable package %s", row.PackageID)
		} else {
			continue
		}
		acc := ensureActionBucket(buckets, actionID, "dependency_upgrade", title, "")
		if row.PackageName != "" && acc.pkgName == "" {
			acc.pkgName = row.PackageName
		}
		if row.FixedVersion != "" && acc.fixedVersion == "" {
			acc.fixedVersion = row.FixedVersion
			acc.fixAvailable = true
		}
		if row.RepositoryID != "" {
			acc.repos[row.RepositoryID] = struct{}{}
			acc.addEvidence(row.RepositoryID)
		}
		if w := codeFindingSeverityWeight(row.PriorityBucket, row.CVSSScore); w > acc.maxCodeSevWeight {
			acc.maxCodeSevWeight = w
		}
		if row.KnownExploited {
			acc.exploitAvailable = true
		}
		if cve != "" {
			acc.addEvidence(cve)
		}
		if row.PackageID != "" {
			acc.addEvidence(row.PackageID)
		}
	}
}

func accumulateCloudActions(
	buckets map[string]*actionAccumulator,
	cloudRows []map[string]any,
	findingResources map[string][]string,
	toxicHostSet map[string]int,
) {
	for _, row := range cloudRows {
		cve := extractFindingCVEID(row)
		sevWeight := severityWeight(stringValue(row["severity_label"]))
		fuid := stringValue(row["uid"])
		var acc *actionAccumulator
		if cve != "" {
			acc = ensureActionBucket(buckets, fmt.Sprintf("dep:%s", cve), "dependency_upgrade", fmt.Sprintf("Upgrade dependency for %s", cve), "")
			acc.addEvidence(cve)
			for _, ruid := range findingResources[fuid] {
				if risk, isToxic := toxicHostSet[ruid]; isToxic {
					acc.toxicHosts[ruid] = struct{}{}
					if risk > acc.maxToxicRisk {
						acc.maxToxicRisk = risk
					}
					acc.addEvidence(ruid)
				}
			}
		} else {
			ft := strings.TrimSpace(stringValue(row["finding_type"]))
			if ft == "" {
				ft = "cloud_finding"
			}
			title := truncateText(stringValue(row["title"]), maxSummaryBytes)
			if title == "" {
				title = fmt.Sprintf("Remediate cloud finding %s", ft)
			}
			acc = ensureActionBucket(buckets, fmt.Sprintf("cloud:%s", ft), "cloud_posture", title, fmt.Sprintf("Resolve active %s cloud security findings", ft))
		}
		acc.cloudFindingCount++
		acc.cloudSevScore += sevWeight
		if b := boolPtrValue(row["exploit_available"]); b != nil && *b {
			acc.exploitAvailable = true
		}
		if b := boolPtrValue(row["fix_available"]); b != nil && *b {
			acc.fixAvailable = true
		}
		acc.addEvidence(fuid)
	}
}

func accumulateSecretActions(buckets map[string]*actionAccumulator, secretRows []codequery.HardcodedSecretFindingRow) {
	for _, s := range secretRows {
		kind := strings.TrimSpace(s.FindingKind)
		if kind == "" {
			kind = "secret_literal"
		}
		acc := ensureActionBucket(
			buckets,
			fmt.Sprintf("secret:%s", kind),
			"secret_remediation",
			fmt.Sprintf("Rotate and remove hardcoded %s credentials", kind),
			fmt.Sprintf("Revoke exposed %s values and move credentials to a secrets manager", kind),
		)
		if s.RepoID != "" {
			acc.repos[s.RepoID] = struct{}{}
			acc.addEvidence(s.RepoID)
		}
		if w := severityWeight(s.Severity); w > acc.maxCodeSevWeight {
			acc.maxCodeSevWeight = w
		}
		acc.fixAvailable = true
		if s.RelativePath != "" {
			acc.addEvidence(fmt.Sprintf("%s:%d", s.RelativePath, s.LineNumber))
		}
	}
}

func scoreAndSortActions(buckets map[string]*actionAccumulator) []RemediationAction {
	actions := make([]RemediationAction, 0, len(buckets))
	for _, acc := range buckets {
		if acc.category == "dependency_upgrade" && acc.pkgName != "" {
			if acc.fixedVersion != "" {
				acc.recommendedFix = fmt.Sprintf("Upgrade %s to %s", acc.pkgName, acc.fixedVersion)
			} else {
				acc.recommendedFix = fmt.Sprintf("Upgrade or mitigate vulnerable package %s", acc.pkgName)
			}
		}
		bd := RemediationScoreBreakdown{
			CodeImpactScore:   len(acc.repos)*15 + acc.maxCodeSevWeight,
			CloudFindingScore: min(acc.cloudSevScore, 150),
			ToxicHostScore:    len(acc.toxicHosts)*30 + acc.maxToxicRisk/5,
		}
		if acc.exploitAvailable {
			bd.ExploitBonus = 25
		}
		if acc.fixAvailable {
			bd.FixReadyBonus = 15
		}
		if len(acc.repos) > 0 && (acc.cloudFindingCount > 0 || len(acc.toxicHosts) > 0) {
			bd.CrossDomainBonus = 20
		}
		totalScore := bd.CodeImpactScore + bd.CloudFindingScore + bd.ToxicHostScore + bd.ExploitBonus + bd.FixReadyBonus + bd.CrossDomainBonus

		handles := make([]string, 0, len(acc.evidence))
		for h := range acc.evidence {
			handles = append(handles, h)
		}
		sort.Strings(handles)
		if len(handles) > remediationMaxEvidenceHandles {
			handles = handles[:remediationMaxEvidenceHandles]
		}

		actions = append(actions, RemediationAction{
			ActionID:              acc.actionID,
			Category:              acc.category,
			Title:                 acc.title,
			RecommendedFix:        acc.recommendedFix,
			Score:                 totalScore,
			ScoreBreakdown:        bd,
			AffectedCodeRepos:     len(acc.repos),
			AffectedCloudFindings: acc.cloudFindingCount,
			AffectedToxicHosts:    len(acc.toxicHosts),
			EvidenceHandles:       handles,
		})
	}

	sort.Slice(actions, func(i, j int) bool {
		if actions[i].Score != actions[j].Score {
			return actions[i].Score > actions[j].Score
		}
		return actions[i].ActionID < actions[j].ActionID
	})
	return actions
}

func codeFindingSeverityWeight(priorityBucket string, cvss float64) int {
	w := severityWeight(priorityBucket)
	if strings.EqualFold(strings.TrimSpace(priorityBucket), "urgent") {
		w = 25
	}
	var cvssW int
	switch {
	case cvss >= 9.0:
		cvssW = 25
	case cvss >= 7.0:
		cvssW = 15
	case cvss >= 4.0:
		cvssW = 8
	case cvss > 0:
		cvssW = 3
	}
	if cvssW > w {
		return cvssW
	}
	return w
}

func severityWeight(sev string) int {
	switch strings.ToUpper(strings.TrimSpace(sev)) {
	case "CRITICAL":
		return 25
	case "HIGH":
		return 15
	case "MEDIUM":
		return 8
	case "LOW":
		return 3
	default:
		return 1
	}
}
