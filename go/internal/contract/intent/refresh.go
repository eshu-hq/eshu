// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/domain"
)

const (
	// RepoRefreshIntentType is the payload intent_type marking a per-repo refresh.
	RepoRefreshIntentType = "repo_refresh"
	// RepoRefreshAction is the payload action a per-repo refresh intent carries.
	RepoRefreshAction = "refresh"
	// RetractViaRefreshKey marks a per-edge row emitted with a paired refresh.
	RetractViaRefreshKey = "retract_via_refresh"
)

// RepoWideRetractRefreshPartitionKey builds the whole-scope partition key.
func RepoWideRetractRefreshPartitionKey(domainName, repoID string) string {
	return domainName + ":refresh:v1:whole:" + strings.TrimSpace(repoID)
}

// IsRepoRefreshRow reports whether a row is a per-repo refresh intent.
func IsRepoRefreshRow(row Row) bool {
	return payloadStr(row.Payload, "intent_type") == RepoRefreshIntentType
}

// MarkRowsRetractViaRefresh stamps the retract marker on per-edge rows.
func MarkRowsRetractViaRefresh(rows []Row) []Row {
	for i := range rows {
		if rows[i].Payload == nil {
			rows[i].Payload = map[string]any{}
		}
		rows[i].Payload[RetractViaRefreshKey] = true
	}
	return rows
}

// SplitRepoRefreshRows separates refresh rows from per-edge rows.
func SplitRepoRefreshRows(rows []Row) (refresh, edge []Row) {
	for _, row := range rows {
		if IsRepoRefreshRow(row) {
			refresh = append(refresh, row)
			continue
		}
		edge = append(edge, row)
	}
	return refresh, edge
}

var repoWideRetractDomains = map[string]struct{}{
	string(domain.DomainHandlesRoute):       {},
	string(domain.DomainRunsIn):             {},
	string(domain.DomainInvokesCloudAction): {},
	string(domain.DomainInheritanceEdges):   {},
	string(domain.DomainSQLRelationships):   {},
	string(domain.DomainShellExec):          {},
	string(domain.DomainRationaleEdges):     {},
}

// DomainHasRepoWideRetract reports whether a domain owns its retract at the
// repository level.
func DomainHasRepoWideRetract(domainName string) bool {
	_, fenced := repoWideRetractDomains[domainName]
	return fenced
}

// RepoWideRetractDomains returns every fenced domain, sorted.
func RepoWideRetractDomains() []string {
	domains := make([]string, 0, len(repoWideRetractDomains))
	for d := range repoWideRetractDomains {
		domains = append(domains, d)
	}
	sort.Strings(domains)
	return domains
}
