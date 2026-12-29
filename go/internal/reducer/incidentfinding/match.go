// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	// findingARNPattern extracts GuardDuty and Security Hub finding ARNs,
	// excluding surrounding prose delimiters.
	findingARNPattern = regexp.MustCompile(`arn:aws:(?:guardduty|securityhub):[^\s"',\])}>;]+`)
	// guardDutyIDPattern extracts a bare 32-hex GuardDuty finding id.
	guardDutyIDPattern = regexp.MustCompile(`\b[0-9a-f]{32}\b`)
	// accountPattern extracts a 12-digit AWS account id.
	accountPattern = regexp.MustCompile(`\b\d{12}\b`)
	// findingTypePattern extracts a GuardDuty finding type token such as
	// Trojan:EC2/DNSDataExfiltration.
	findingTypePattern = regexp.MustCompile(`[A-Z][A-Za-z0-9]+:[A-Za-z0-9]+/[A-Za-z0-9._-]+`)
)

// incidentField is one matchable incident text field with its stamp name.
type incidentField struct {
	name string
	text string
}

// incidentFields returns the matchable fields in proof order: alert_key,
// summary, then title. The order decides matched_field when several fields
// match.
func incidentFields(inc IncidentEvidence) []incidentField {
	return []incidentField{
		{MatchedFieldAlertKey, inc.AlertKey},
		{MatchedFieldSummary, inc.Summary},
		{MatchedFieldTitle, inc.Title},
	}
}

// DerivedKey is the side-table key of the derived tier for one
// account and finding type. Both callers derive it the same way.
func DerivedKey(accountID, findingType string) string {
	return "account_type:" + accountID + ":" + findingType
}

// ExtractKeys returns every finding key an incident's fields carry: exact
// finding ARNs, exact 32-hex finding ids, and the derived account/type key
// for each account and type token present. The result is sorted and deduped
// so side-table writes are deterministic under replay.
func ExtractKeys(inc IncidentEvidence) []string {
	seen := map[string]struct{}{}
	var keys []string
	add := func(k string) {
		if k == "" {
			return
		}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	for _, f := range incidentFields(inc) {
		for _, arn := range findingARNPattern.FindAllString(f.text, -1) {
			add(trimARN(arn))
		}
		for _, id := range guardDutyIDPattern.FindAllString(f.text, -1) {
			add(id)
		}
	}
	account := extractAccount(inc)
	if account != "" {
		for _, f := range incidentFields(inc) {
			for _, typ := range findingTypePattern.FindAllString(f.text, -1) {
				add(DerivedKey(account, typ))
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// FindingKeys returns the side-table lookup keys of one finding: its exact
// ARN, its exact id, and its derived account/type key.
func FindingKeys(f FindingCandidate) []string {
	var keys []string
	if f.FindingARN != "" {
		keys = append(keys, f.FindingARN)
	}
	if f.FindingID != "" {
		keys = append(keys, f.FindingID)
	}
	if f.AccountID != "" && f.FindingType != "" {
		keys = append(keys, DerivedKey(f.AccountID, f.FindingType))
	}
	return keys
}

// extractAccount returns the first AWS account id in the incident fields:
// the account segment of a finding ARN first, else a bare 12-digit token.
func extractAccount(inc IncidentEvidence) string {
	for _, f := range incidentFields(inc) {
		for _, arn := range findingARNPattern.FindAllString(f.text, -1) {
			if acct := accountPattern.FindString(trimARN(arn)); acct != "" {
				return acct
			}
		}
	}
	for _, f := range incidentFields(inc) {
		if acct := accountPattern.FindString(f.text); acct != "" {
			return acct
		}
	}
	return ""
}

// trimARN strips trailing sentence punctuation (e.g. periods in prose) from an
// extracted finding ARN.
func trimARN(arn string) string {
	return strings.TrimRight(arn, ".")
}

// Match resolves one incident against its candidates with deterministic
// exact-first tiers. Exact matches (finding_arn or finding_id named in
// alert_key, summary, or title) win outright. Otherwise the derived tier
// links only when exactly one candidate shares the incident's account and
// finding type inside the bounded window; more than one reports ambiguous
// and yields zero edges. Sample findings link like any other candidate.
func Match(inc IncidentEvidence, candidates []FindingCandidate) (edges []Edge, ambiguous bool) {
	base := Edge{IncidentUID: inc.IncidentUID, ScopeID: inc.ScopeID, GenerationID: inc.GenerationID}
	seenFinding := map[string]struct{}{}
	for _, c := range candidates {
		if c.FindingUID == "" {
			continue
		}
		if _, dup := seenFinding[c.FindingUID]; dup {
			continue
		}
		method, key, field, ok := exactMatch(inc, c)
		if !ok {
			continue
		}
		seenFinding[c.FindingUID] = struct{}{}
		e := base
		e.FindingUID, e.ResolutionMethod, e.SourceConfidence = c.FindingUID, method, ConfidenceExact
		e.MatchedKey, e.MatchedField, e.FindingScopeID = key, field, c.ScopeID
		edges = append(edges, e)
	}
	if len(edges) > 0 {
		sortEdges(edges)
		return edges, false
	}
	account := extractAccount(inc)
	if account == "" || inc.CreatedAt.IsZero() {
		return nil, false
	}
	seenDerived := map[string]struct{}{}
	var derived []Edge
	for _, c := range candidates {
		if c.FindingUID == "" || c.AccountID != account || c.FindingType == "" {
			continue
		}
		if _, dup := seenDerived[c.FindingUID]; dup {
			continue
		}
		field, ok := fieldContaining(inc, c.FindingType)
		if !ok || !withinWindow(inc.CreatedAt, c) {
			continue
		}
		seenDerived[c.FindingUID] = struct{}{}
		e := base
		e.FindingUID, e.ResolutionMethod, e.SourceConfidence = c.FindingUID, ResolutionAccountTypeTimeWindow, ConfidenceDerived
		e.MatchedKey, e.MatchedField, e.FindingScopeID = DerivedKey(account, c.FindingType), field, c.ScopeID
		derived = append(derived, e)
	}
	if len(derived) > 1 {
		return nil, true
	}
	return derived, false
}

// exactMatch reports the exact proof of one candidate, preferring the ARN
// over the bare id and alert_key over summary over title.
func exactMatch(inc IncidentEvidence, c FindingCandidate) (method, key, field string, ok bool) {
	if c.FindingARN != "" {
		if f, hit := fieldContaining(inc, c.FindingARN); hit {
			return ResolutionFindingARNExact, c.FindingARN, f, true
		}
	}
	if c.FindingID != "" {
		if f, hit := fieldContaining(inc, c.FindingID); hit {
			return ResolutionFindingIDExact, c.FindingID, f, true
		}
	}
	return "", "", "", false
}

// fieldContaining returns the first incident field, in proof order, that
// contains needle verbatim.
func fieldContaining(inc IncidentEvidence, needle string) (string, bool) {
	for _, f := range incidentFields(inc) {
		if f.text != "" && strings.Contains(f.text, needle) {
			return f.name, true
		}
	}
	return "", false
}

// withinWindow reports whether at falls within DerivedWindow of the
// finding's seen window. A candidate with no seen time never qualifies.
func withinWindow(at time.Time, c FindingCandidate) bool {
	if c.FirstSeenAt.IsZero() && c.LastSeenAt.IsZero() {
		return false
	}
	lo, hi := c.FirstSeenAt, c.LastSeenAt
	if lo.IsZero() {
		lo = hi
	}
	if hi.IsZero() {
		hi = lo
	}
	return !at.Before(lo.Add(-DerivedWindow)) && !at.After(hi.Add(DerivedWindow))
}

// sortEdges orders edges by finding uid so writes are deterministic.
func sortEdges(edges []Edge) {
	sort.Slice(edges, func(i, j int) bool { return edges[i].FindingUID < edges[j].FindingUID })
}
