// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"sort"
	"strings"
	"time"

	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"
)

// WorkItemFromFactRecord converts a standalone schema-v1 Jira work_item.record
// fact payload into a remediation WorkItem while preserving redacted presence
// flags such as AssigneePresent.
//
// Note: collector-redacted work_item.record facts redact Summary, Assignee,
// Reporter, SelfURL, and SourceURL to "" and carry no Labels, Components,
// Description, or StatusCategory. Standalone redacted records therefore
// correlate as MatchUnlinked until joined with work_item.status_metadata and
// work_item.external_link via WorkItemFromFactEvidence (or populated work-item
// metadata from a higher-level reader).
func WorkItemFromFactRecord(rec workitemv1.WorkItemRecord) WorkItem {
	return WorkItemFromFactEvidence(rec, nil, nil)
}

// WorkItemFromFactEvidence converts a schema-v1 Jira work_item.record fact
// payload joined with optional work_item.status_metadata and
// work_item.external_link facts into a remediation WorkItem.
//
// When statusMeta is non-nil and its StatusID matches rec.StatusID (or
// rec.StatusID is blank), StatusCategory is populated from
// statusMeta.StatusCategory with fallback to statusMeta.StatusCategoryKey.
// Durable, unredacted LinkedRepositoryID values from matching externalLinks are
// deduplicated and sorted into LinkedRepositoryIDs so redacted work items can
// correlate deterministically against owning Git repositories.
func WorkItemFromFactEvidence(
	rec workitemv1.WorkItemRecord,
	statusMeta *workitemv1.WorkItemStatusMetadata,
	externalLinks []workitemv1.WorkItemExternalLink,
) WorkItem {
	item := WorkItem{
		Provider:           strings.TrimSpace(rec.Provider),
		ProviderWorkItemID: strings.TrimSpace(rec.ProviderWorkItemID),
		WorkItemKey:        strings.ToUpper(strings.TrimSpace(rec.WorkItemKey)),
		ProjectKey:         strings.ToUpper(strings.TrimSpace(derefStr(rec.ProjectKey))),
		IssueType:          strings.TrimSpace(derefStr(rec.IssueTypeName)),
		Summary:            strings.TrimSpace(derefStr(rec.Summary)),
		Status:             strings.TrimSpace(derefStr(rec.StatusName)),
		Assignee:           strings.TrimSpace(derefStr(rec.AssigneeDisplayName)),
		CreatedAt:          parseOptionalRFC3339(derefStr(rec.CreatedAt)),
		UpdatedAt:          parseOptionalRFC3339(derefStr(rec.UpdatedAt)),
		ResolvedAt:         parseOptionalRFC3339(derefStr(rec.ResolvedAt)),
	}
	if item.Assignee == "" {
		item.Assignee = strings.TrimSpace(derefStr(rec.AssigneeAccountID))
	}
	if rec.AssigneePresent != nil {
		v := *rec.AssigneePresent
		item.AssigneePresent = &v
	}
	if statusMeta != nil {
		recStatusID := strings.TrimSpace(derefStr(rec.StatusID))
		if recStatusID == "" || strings.TrimSpace(statusMeta.StatusID) == recStatusID {
			cat := strings.TrimSpace(derefStr(statusMeta.StatusCategory))
			if cat == "" {
				cat = strings.TrimSpace(derefStr(statusMeta.StatusCategoryKey))
			}
			item.StatusCategory = cat
		}
	}
	if len(externalLinks) > 0 {
		repoIDs := make(map[string]struct{}, len(externalLinks))
		for _, link := range externalLinks {
			if linkWorkItemID := strings.TrimSpace(derefStr(link.ProviderWorkItemID)); linkWorkItemID != "" && item.ProviderWorkItemID != "" && linkWorkItemID != item.ProviderWorkItemID {
				continue
			}
			if linkKey := strings.ToUpper(strings.TrimSpace(derefStr(link.WorkItemKey))); linkKey != "" && item.WorkItemKey != "" && linkKey != item.WorkItemKey {
				continue
			}
			if repoID := strings.TrimSpace(derefStr(link.LinkedRepositoryID)); repoID != "" {
				repoIDs[repoID] = struct{}{}
			}
		}
		item.LinkedRepositoryIDs = sortedKeys(repoIDs)
	}
	return item
}

func normalizeRepoID(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func containsNormalizedRepoID(ids []string, normalizedTarget string) bool {
	if normalizedTarget == "" {
		return false
	}
	for _, id := range ids {
		if normalizeRepoID(id) == normalizedTarget {
			return true
		}
	}
	return false
}

func buildSearchCorpus(item WorkItem) string {
	parts := make([]string, 0, 5+len(item.Labels)+len(item.Components)+len(item.ExternalLinks))
	parts = append(parts, item.Title, item.Summary, item.Description)
	parts = append(parts, item.Labels...)
	parts = append(parts, item.Components...)
	parts = append(parts, item.ExternalLinks...)
	return strings.Join(parts, " ")
}

func buildNamedAnchorCorpus(item WorkItem) string {
	parts := make([]string, 0, 3+len(item.Labels)+len(item.Components))
	parts = append(parts,
		reURL.ReplaceAllString(item.Title, " "),
		reURL.ReplaceAllString(item.Summary, " "),
		reURL.ReplaceAllString(item.Description, " "),
	)
	parts = append(parts, item.Labels...)
	parts = append(parts, item.Components...)
	return strings.Join(parts, " ")
}

func buildNormalizedLabels(item WorkItem) map[string]struct{} {
	out := make(map[string]struct{}, len(item.Labels)+len(item.Components))
	for _, raw := range append(append([]string(nil), item.Labels...), item.Components...) {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if norm == "" {
			continue
		}
		out[norm] = struct{}{}
		if _, after, found := strings.Cut(norm, ":"); found && strings.TrimSpace(after) != "" {
			out[strings.TrimSpace(after)] = struct{}{}
		}
	}
	return out
}

func maskResourceTokens(corpus string) string {
	s := reUUID.ReplaceAllString(corpus, " ")
	s = reHyphenatedAWSID.ReplaceAllString(s, " ")
	s = reEC2InstanceID.ReplaceAllString(s, " ")
	s = reLaunchTemplate.ReplaceAllString(s, " ")
	s = reAMIID.ReplaceAllString(s, " ")
	s = reCVEID.ReplaceAllString(s, " ")
	return s
}

func isTwelveDigitID(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isAccountBoundaryDisallowed(b byte) bool {
	return (b >= '0' && b <= '9') ||
		(b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		b == '-' || b == '_' || b == '.'
}

func extractAccountIDs(masked string, idx targetIndex) []string {
	matches := reTwelveDigits.FindAllStringIndex(masked, -1)
	if len(matches) == 0 {
		return nil
	}
	var out []string
	prevAcceptedEnd := -1
	for _, span := range matches {
		start, end := span[0], span[1]
		if start > 0 && isAccountBoundaryDisallowed(masked[start-1]) {
			continue
		}
		if end < len(masked) && isAccountBoundaryDisallowed(masked[end]) {
			continue
		}
		digits := masked[start:end]
		_, isKnown := idx.knownAccounts[digits]
		if !isKnown && !hasExplicitAccountContext(masked, start, end, prevAcceptedEnd) {
			continue
		}
		out = append(out, digits)
		prevAcceptedEnd = end
	}
	return out
}

func hasExplicitAccountContext(text string, start, end, prevAcceptedEnd int) bool {
	// 1. Inside an AWS ARN (arn:aws...:service:region:123456789012:...)
	if start > 0 && text[start-1] == ':' && end < len(text) && text[end] == ':' {
		winStart := max(0, start-64)
		prefix := strings.ToLower(text[winStart:start])
		if idx := strings.LastIndex(prefix, "arn:aws"); idx >= 0 && !strings.ContainsAny(prefix[idx:], " \t\r\n") {
			return true
		}
	}
	// 2. Continuation of a list following an already-accepted account ID.
	if prevAcceptedEnd > 0 && prevAcceptedEnd <= start {
		sep := strings.ToLower(strings.TrimSpace(text[prevAcceptedEnd:start]))
		cleaned := strings.Trim(sep, ",;/& \t")
		if cleaned == "" || cleaned == "and" {
			return true
		}
	}
	// 3. Explicit preceding account keyword (account, accounts, acct, account_id, aws_account).
	winStart := max(0, start-32)
	prefix := strings.ToLower(text[winStart:start])
	prefix = strings.TrimRight(prefix, " \t:=#([-")
	if prefix == "" {
		return false
	}
	wordEnd := len(prefix)
	wordStart := wordEnd
	for wordStart > 0 {
		b := prefix[wordStart-1]
		if (b >= 'a' && b <= 'z') || b == '_' || b == '-' {
			wordStart--
		} else {
			break
		}
	}
	cue := prefix[wordStart:wordEnd]
	switch cue {
	case "account", "accounts", "acct", "accts",
		"account_id", "account-id", "accountid",
		"aws_account", "aws-account", "aws_account_id", "aws-account-id":
		return true
	default:
		return false
	}
}

func matchesNamedToken(lowerCorpus string, labels map[string]struct{}, token string) bool {
	if _, ok := labels[token]; ok {
		return true
	}
	if len(token) < 4 {
		return false
	}
	return containsTokenBoundary(lowerCorpus, token)
}

func containsTokenBoundary(text, token string) bool {
	if token == "" || text == "" {
		return false
	}
	start := 0
	for {
		i := strings.Index(text[start:], token)
		if i < 0 {
			return false
		}
		pos := start + i
		end := pos + len(token)
		leftOK := pos == 0 || !isIdentChar(text[pos-1])
		rightOK := end == len(text) || !isIdentChar(text[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func filterCandidatesByExplicitAccounts(candidates, explicit map[string]struct{}) map[string]struct{} {
	if len(explicit) == 0 {
		return candidates
	}
	out := make(map[string]struct{})
	for c := range candidates {
		if _, ok := explicit[c]; ok {
			out[c] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func addSetMap(m map[string]map[string]struct{}, key, val string) {
	if key == "" || val == "" {
		return
	}
	s, ok := m[key]
	if !ok {
		s = make(map[string]struct{})
		m[key] = s
	}
	s[val] = struct{}{}
}

func addAll(dst, src map[string]struct{}) {
	for k := range src {
		dst[k] = struct{}{}
	}
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedMapKeys(m map[string]map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func parseOptionalRFC3339(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
		if err != nil {
			return nil
		}
	}
	u := t.UTC()
	return &u
}
