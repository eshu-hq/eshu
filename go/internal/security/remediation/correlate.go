// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

var (
	reEC2InstanceID   = regexp.MustCompile(`(?i)\bi-[0-9a-f]{8,17}\b`)
	reLaunchTemplate  = regexp.MustCompile(`(?i)\blt-[0-9a-f]{8,17}\b`)
	reAMIID           = regexp.MustCompile(`(?i)\bami-[0-9a-f]{8,17}\b`)
	reCVEID           = regexp.MustCompile(`(?i)\bCVE-\d{4}-\d{4,}\b`)
	reTwelveDigits    = regexp.MustCompile(`\b\d{12}\b`)
	reUUID            = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reHyphenatedAWSID = regexp.MustCompile(`(?i)\b[a-z]{1,8}-[0-9a-f]{8,17}\b`)
	reURL             = regexp.MustCompile(`(?i)https?://\S+`)
	reExplicitTACheck = regexp.MustCompile(`(?i)\b(?:ta-check|trusted-advisor|check-id):([a-z0-9][a-z0-9._-]{2,})\b`)
)

// CorrelationInput provides ingested Jira work items and known cloud target
// metadata for strict deterministic correlation.
type CorrelationInput struct {
	WorkItems            []WorkItem
	Accounts             []cloudposture.AccountMetadataRow
	Posture              []cloudposture.PostureRow
	Findings             []cloudposture.FindingRow
	BaselineSnapshots    []cloudposture.SnapshotRow
	Regressions          []AMIRegressionSignal
	TrustedAdvisorChecks []cloudposture.TrustedAdvisorCheckRow
}

// CorrelationResult contains per-ticket deterministic correlation outcomes and
// aggregate counts.
type CorrelationResult struct {
	Correlations []TicketCorrelation
	Summary      CorrelationSummary
}

type targetIndex struct {
	knownAccounts   map[string]struct{}
	aliasToAccounts map[string]map[string]struct{}
	tagToAccounts   map[string]map[string]struct{}
	instToAccounts  map[string]map[string]struct{}
	ecrToAccounts   map[string]map[string]struct{}
	fleetToAccounts map[string]map[string]struct{}
	ltToAccounts    map[string]map[string]struct{}
	repoToAccounts  map[string]map[string]struct{}
	repoAcctToLTs   map[[2]string]map[string]struct{}
	taCheckAccounts map[string]map[string]struct{}
	knownECRRepos   []string
	knownFleets     []string
	knownAliases    []string
	knownTACheckIDs []string
}

// CorrelateWorkItems deterministically maps each Jira WorkItem to cloud targets
// (AWS accounts, EC2 instances, ECR repositories, fleets/ASGs, Launch
// Templates, CVEs, and Trusted Advisor checks) with explicit positive,
// negative (unlinked), and ambiguous outcomes.
func CorrelateWorkItems(input CorrelationInput) CorrelationResult {
	idx := buildTargetIndex(input)
	corrs := make([]TicketCorrelation, 0, len(input.WorkItems))
	var summary CorrelationSummary
	summary.TotalWorkItems = len(input.WorkItems)

	for _, item := range input.WorkItems {
		c := correlateSingleWorkItem(item, idx)
		corrs = append(corrs, c)
		switch c.MatchStatus {
		case MatchMatched:
			summary.MatchedWorkItems++
		case MatchAmbiguous:
			summary.AmbiguousWorkItems++
		case MatchUnlinked:
			summary.UnlinkedWorkItems++
		}
	}

	sort.Slice(corrs, func(i, j int) bool {
		return corrs[i].WorkItemKey < corrs[j].WorkItemKey
	})

	return CorrelationResult{
		Correlations: corrs,
		Summary:      summary,
	}
}

func buildTargetIndex(input CorrelationInput) targetIndex {
	idx := targetIndex{
		knownAccounts:   make(map[string]struct{}),
		aliasToAccounts: make(map[string]map[string]struct{}),
		tagToAccounts:   make(map[string]map[string]struct{}),
		instToAccounts:  make(map[string]map[string]struct{}),
		ecrToAccounts:   make(map[string]map[string]struct{}),
		fleetToAccounts: make(map[string]map[string]struct{}),
		ltToAccounts:    make(map[string]map[string]struct{}),
		repoToAccounts:  make(map[string]map[string]struct{}),
		repoAcctToLTs:   make(map[[2]string]map[string]struct{}),
		taCheckAccounts: make(map[string]map[string]struct{}),
	}

	for _, a := range input.Accounts {
		acct := strings.TrimSpace(a.AccountID)
		if acct == "" {
			continue
		}
		recordKnownAccount(&idx, acct)
		if alias := strings.ToLower(strings.TrimSpace(a.Alias)); len(alias) >= 3 {
			addSetMap(idx.aliasToAccounts, alias, acct)
		}
		for _, val := range a.Tags {
			tag := strings.ToLower(strings.TrimSpace(val))
			if len(tag) >= 3 {
				addSetMap(idx.tagToAccounts, tag, acct)
			}
		}
	}

	for _, p := range input.Posture {
		indexResourceAnchor(&idx, p.AccountID, p.ResourceType, p.ResourceID, p.RepositoryName)
	}
	for _, f := range input.Findings {
		indexResourceAnchor(&idx, f.AccountID, f.ResourceType, f.ResourceID, f.RepositoryName)
	}
	for _, s := range input.BaselineSnapshots {
		indexResourceAnchor(&idx, s.AccountID, s.ResourceType, s.ResourceID, "")
	}
	for _, reg := range input.Regressions {
		acct := strings.TrimSpace(reg.AccountID)
		recordKnownAccount(&idx, acct)
		if asg := strings.ToLower(strings.TrimSpace(reg.AutoScalingGroup)); len(asg) >= 3 {
			addSetMap(idx.fleetToAccounts, asg, acct)
		}
		if ltName := strings.ToLower(strings.TrimSpace(reg.LaunchTemplateName)); len(ltName) >= 3 {
			addSetMap(idx.fleetToAccounts, ltName, acct)
		}
		if ltID := strings.ToLower(strings.TrimSpace(reg.LaunchTemplateID)); ltID != "" {
			addSetMap(idx.ltToAccounts, ltID, acct)
			if repo := normalizeRepoID(reg.RepositoryID); repo != "" && acct != "" {
				key := [2]string{repo, acct}
				lts, ok := idx.repoAcctToLTs[key]
				if !ok {
					lts = make(map[string]struct{})
					idx.repoAcctToLTs[key] = lts
				}
				lts[ltID] = struct{}{}
			}
		}
		if repo := normalizeRepoID(reg.RepositoryID); repo != "" {
			addSetMap(idx.repoToAccounts, repo, acct)
		}
	}
	for _, ta := range input.TrustedAdvisorChecks {
		acct := strings.TrimSpace(ta.AccountID)
		recordKnownAccount(&idx, acct)
		if cid := strings.TrimSpace(ta.CheckID); len(cid) >= 3 {
			addSetMap(idx.taCheckAccounts, strings.ToLower(cid), acct)
		}
	}

	idx.knownAliases = sortedMapKeys(idx.aliasToAccounts)
	idx.knownECRRepos = sortedMapKeys(idx.ecrToAccounts)
	idx.knownFleets = sortedMapKeys(idx.fleetToAccounts)
	idx.knownTACheckIDs = sortedMapKeys(idx.taCheckAccounts)
	return idx
}

func recordKnownAccount(idx *targetIndex, acct string) {
	if isTwelveDigitID(acct) {
		idx.knownAccounts[acct] = struct{}{}
	}
}

func indexResourceAnchor(idx *targetIndex, accountID, resourceType, resourceID, repoName string) {
	acct := strings.TrimSpace(accountID)
	rid := strings.ToLower(strings.TrimSpace(resourceID))
	if acct == "" {
		return
	}
	recordKnownAccount(idx, acct)
	if inst := reEC2InstanceID.FindString(rid); inst != "" {
		addSetMap(idx.instToAccounts, inst, acct)
	}
	if repo := strings.ToLower(strings.TrimSpace(repoName)); len(repo) >= 3 {
		addSetMap(idx.ecrToAccounts, repo, acct)
	}
	if strings.Contains(strings.ToUpper(resourceType), "AUTO_SCALING") && len(rid) >= 3 {
		addSetMap(idx.fleetToAccounts, rid, acct)
	}
}

type correlationSets struct {
	accounts        map[string]struct{}
	instances       map[string]struct{}
	ecrRepos        map[string]struct{}
	fleets          map[string]struct{}
	launchTemplates map[string]struct{}
	cves            map[string]struct{}
	taChecks        map[string]struct{}
	reasons         map[string]struct{}
	candAccounts    map[string]struct{}
	candResources   map[string]struct{}
	ambigReasons    map[string]struct{}
}

func newCorrelationSets() correlationSets {
	return correlationSets{
		accounts:        map[string]struct{}{},
		instances:       map[string]struct{}{},
		ecrRepos:        map[string]struct{}{},
		fleets:          map[string]struct{}{},
		launchTemplates: map[string]struct{}{},
		cves:            map[string]struct{}{},
		taChecks:        map[string]struct{}{},
		reasons:         map[string]struct{}{},
		candAccounts:    map[string]struct{}{},
		candResources:   map[string]struct{}{},
		ambigReasons:    map[string]struct{}{},
	}
}

func correlateSingleWorkItem(item WorkItem, idx targetIndex) TicketCorrelation {
	key := strings.ToUpper(strings.TrimSpace(item.WorkItemKey))
	corpus := buildSearchCorpus(item)
	namedCorpus := strings.ToLower(buildNamedAnchorCorpus(item))
	labelTokens := buildNormalizedLabels(item)
	s := newCorrelationSets()

	extractPatternedAnchors(corpus, idx, &s)
	matchKnownNamedAnchors(namedCorpus, labelTokens, idx, &s)
	matchLinkedRepositories(item.LinkedRepositoryIDs, idx, &s)
	if len(s.accounts) == 0 {
		matchAliasesAndLabels(namedCorpus, labelTokens, idx, s.accounts, s.reasons, s.candAccounts, s.ambigReasons)
	}
	if len(s.accounts) == 0 && len(s.ambigReasons) == 0 {
		for cid := range s.taChecks {
			if len(idx.taCheckAccounts[cid]) == 1 {
				addAll(s.accounts, idx.taCheckAccounts[cid])
			}
		}
	}

	hasExactAnchor := len(s.accounts) > 0 || len(s.instances) > 0 || len(s.ecrRepos) > 0 ||
		len(s.fleets) > 0 || len(s.launchTemplates) > 0 || len(s.cves) > 0 || len(s.taChecks) > 0

	status := MatchUnlinked
	if len(s.ambigReasons) > 0 {
		status = MatchAmbiguous
	} else if hasExactAnchor {
		status = MatchMatched
	}

	return TicketCorrelation{
		WorkItemKey:            key,
		MatchStatus:            status,
		MatchReasons:           slices.Sorted(maps.Keys(s.reasons)),
		AccountIDs:             slices.Sorted(maps.Keys(s.accounts)),
		InstanceIDs:            slices.Sorted(maps.Keys(s.instances)),
		ECRRepositories:        slices.Sorted(maps.Keys(s.ecrRepos)),
		Fleets:                 slices.Sorted(maps.Keys(s.fleets)),
		LaunchTemplateIDs:      slices.Sorted(maps.Keys(s.launchTemplates)),
		CVEIDs:                 slices.Sorted(maps.Keys(s.cves)),
		TrustedAdvisorCheckIDs: slices.Sorted(maps.Keys(s.taChecks)),
		CandidateAccountIDs:    slices.Sorted(maps.Keys(s.candAccounts)),
		CandidateResourceIDs:   slices.Sorted(maps.Keys(s.candResources)),
		AmbiguityReasons:       slices.Sorted(maps.Keys(s.ambigReasons)),
	}
}

func extractPatternedAnchors(corpus string, idx targetIndex, s *correlationSets) {
	for _, m := range reEC2InstanceID.FindAllString(corpus, -1) {
		inst := strings.ToLower(m)
		s.instances[inst] = struct{}{}
		s.reasons["ec2_instance_id"] = struct{}{}
		addAll(s.accounts, idx.instToAccounts[inst])
	}
	for _, m := range reLaunchTemplate.FindAllString(corpus, -1) {
		lt := strings.ToLower(m)
		s.launchTemplates[lt] = struct{}{}
		s.reasons["launch_template_id"] = struct{}{}
		addAll(s.accounts, idx.ltToAccounts[lt])
	}
	for _, m := range reCVEID.FindAllString(corpus, -1) {
		s.cves[strings.ToUpper(m)] = struct{}{}
		s.reasons["cve_id"] = struct{}{}
	}
	for _, sub := range reExplicitTACheck.FindAllStringSubmatch(corpus, -1) {
		if len(sub) > 1 {
			s.taChecks[strings.ToLower(sub[1])] = struct{}{}
			s.reasons["trusted_advisor_check_id"] = struct{}{}
		}
	}
	// Mask UUIDs and hyphenated AWS resource IDs before scanning for 12-digit
	// AWS account IDs so numeric IDs never falsely match as account IDs.
	masked := maskResourceTokens(corpus)
	for _, acct := range extractAccountIDs(masked, idx) {
		s.accounts[acct] = struct{}{}
		s.reasons["account_id"] = struct{}{}
	}
}

func matchKnownNamedAnchors(lowerCorpus string, labelTokens map[string]struct{}, idx targetIndex, s *correlationSets) {
	for _, cid := range idx.knownTACheckIDs {
		if matchesNamedToken(lowerCorpus, labelTokens, cid) {
			s.taChecks[cid] = struct{}{}
			s.reasons["trusted_advisor_check_id"] = struct{}{}
		}
	}
	for _, repo := range idx.knownECRRepos {
		if !matchesNamedToken(lowerCorpus, labelTokens, repo) {
			continue
		}
		matchedAccts := filterCandidatesByExplicitAccounts(idx.ecrToAccounts[repo], s.accounts)
		if len(matchedAccts) == 1 {
			s.ecrRepos[repo] = struct{}{}
			s.reasons["ecr_repository"] = struct{}{}
			addAll(s.accounts, matchedAccts)
		} else if len(matchedAccts) > 1 {
			addAll(s.candAccounts, matchedAccts)
			s.candResources["ecr:"+repo] = struct{}{}
			s.ambigReasons[fmt.Sprintf("ecr_repository_ambiguous:%s", repo)] = struct{}{}
		}
	}
	for _, fleet := range idx.knownFleets {
		if !matchesNamedToken(lowerCorpus, labelTokens, fleet) {
			continue
		}
		matchedAccts := filterCandidatesByExplicitAccounts(idx.fleetToAccounts[fleet], s.accounts)
		if len(matchedAccts) == 1 {
			s.fleets[fleet] = struct{}{}
			s.reasons["fleet_name"] = struct{}{}
			addAll(s.accounts, matchedAccts)
		} else if len(matchedAccts) > 1 {
			addAll(s.candAccounts, matchedAccts)
			s.candResources["fleet:"+fleet] = struct{}{}
			s.ambigReasons[fmt.Sprintf("fleet_ambiguous:%s", fleet)] = struct{}{}
		}
	}
}

func matchLinkedRepositories(linkedRepos []string, idx targetIndex, s *correlationSets) {
	for _, raw := range linkedRepos {
		repo := normalizeRepoID(raw)
		if repo == "" {
			continue
		}
		accts, ok := idx.repoToAccounts[repo]
		if !ok {
			continue
		}
		matchedAccts := filterCandidatesByExplicitAccounts(accts, s.accounts)
		if len(matchedAccts) == 1 {
			s.reasons["linked_repository_id"] = struct{}{}
			addAll(s.accounts, matchedAccts)
			for acct := range matchedAccts {
				addAll(s.launchTemplates, idx.repoAcctToLTs[[2]string{repo, acct}])
			}
		} else if len(matchedAccts) > 1 {
			addAll(s.candAccounts, matchedAccts)
			s.candResources["repo:"+repo] = struct{}{}
			s.ambigReasons[fmt.Sprintf("linked_repository_ambiguous:%s", repo)] = struct{}{}
		}
	}
}

func matchAliasesAndLabels(
	lowerCorpus string,
	labelTokens map[string]struct{},
	idx targetIndex,
	accounts, reasons, candAccounts, ambigReasons map[string]struct{},
) {
	for _, alias := range idx.knownAliases {
		if !matchesNamedToken(lowerCorpus, labelTokens, alias) {
			continue
		}
		accts := idx.aliasToAccounts[alias]
		if len(accts) == 1 {
			addAll(accounts, accts)
			reasons["account_alias"] = struct{}{}
		} else if len(accts) > 1 {
			addAll(candAccounts, accts)
			ambigReasons[fmt.Sprintf("account_alias_ambiguous:%s", alias)] = struct{}{}
		}
	}
	if len(accounts) > 0 {
		return
	}
	for tok := range labelTokens {
		accts, ok := idx.tagToAccounts[tok]
		if !ok {
			continue
		}
		if len(accts) == 1 {
			addAll(accounts, accts)
			reasons["account_label"] = struct{}{}
		} else if len(accts) > 1 {
			addAll(candAccounts, accts)
			ambigReasons[fmt.Sprintf("account_label_ambiguous:%s", tok)] = struct{}{}
		}
	}
}
