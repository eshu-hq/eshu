// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

const (
	// timeRangeIndexWidenWindow widens Cypher lexicographical range bounds on
	// f.last_seen_at and f.first_seen_at by ±15h so pre-migration rows holding
	// unpadded whole-second UTC strings or non-UTC RFC 3339 offsets (-12:00..+14:00)
	// are always retrieved by the range index before exact-instant Go filtering.
	timeRangeIndexWidenWindow = 15 * time.Hour

	// maxTimeFindingsFetchLimit bounds the single-query Cypher candidate fetch
	// when exact-instant Go filtering is active on GET /api/v0/security/findings.
	maxTimeFindingsFetchLimit = 10000

	// maxTimeSummaryFetchLimit bounds the single-query Cypher candidate fetch
	// when exact-instant Go filtering is active on GET /api/v0/security/findings/summary.
	maxTimeSummaryFetchLimit = 10000
)

func (f SecurityFindingsFilters) hasTimeFilter() bool {
	return f.Since != "" || f.Until != "" || f.FirstSeenSince != "" || f.FirstSeenUntil != ""
}

// widenSinceIndexBound returns a lexicographical lower bound 15 hours earlier
// than raw (formatted without fractional digits or timezone suffix) so any
// RFC 3339 row at or after the exact instant — across -12:00..+14:00 offsets
// and whole-second or fractional forms — satisfies >= in a range index seek.
func widenSinceIndexBound(raw string) string {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return secfinding.CanonicalizeTimestamp(raw)
	}
	widened := parsed.UTC().Add(-timeRangeIndexWidenWindow)
	if widened.Year() < 0 {
		return "0000-01-01T00:00:00"
	}
	return widened.Format("2006-01-02T15:04:05")
}

// widenUntilIndexBound returns a lexicographical upper bound 15 hours later
// than raw (formatted with trailing "Z", which sorts after '.', '+', and '-')
// so any RFC 3339 row at or before the exact instant — across -12:00..+14:00
// offsets and whole-second or fractional forms — satisfies <= in a range index seek.
func widenUntilIndexBound(raw string) string {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return secfinding.CanonicalizeTimestamp(raw)
	}
	widened := parsed.UTC().Add(timeRangeIndexWidenWindow)
	if widened.Year() > 9999 {
		return "9999-12-31T23:59:59Z"
	}
	return widened.Format("2006-01-02T15:04:05Z")
}

type findingTimeBounds struct {
	hasSince          bool
	since             time.Time
	hasUntil          bool
	until             time.Time
	hasFirstSeenSince bool
	firstSeenSince    time.Time
	hasFirstSeenUntil bool
	firstSeenUntil    time.Time
}

func parseFindingTimeBounds(filters SecurityFindingsFilters) findingTimeBounds {
	var b findingTimeBounds
	for _, spec := range []struct {
		raw string
		ok  *bool
		dst *time.Time
	}{
		{filters.Since, &b.hasSince, &b.since},
		{filters.Until, &b.hasUntil, &b.until},
		{filters.FirstSeenSince, &b.hasFirstSeenSince, &b.firstSeenSince},
		{filters.FirstSeenUntil, &b.hasFirstSeenUntil, &b.firstSeenUntil},
	} {
		if spec.raw == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(spec.raw)); err == nil {
			*spec.ok = true
			*spec.dst = t.UTC()
		}
	}
	return b
}

func (b findingTimeBounds) active() bool {
	return b.hasSince || b.hasUntil || b.hasFirstSeenSince || b.hasFirstSeenUntil
}

func (b findingTimeBounds) matchesRow(row map[string]any) bool {
	if b.hasSince || b.hasUntil {
		ts, err := time.Parse(time.RFC3339Nano, stringValue(row["last_seen_at"]))
		if err != nil {
			return false
		}
		utc := ts.UTC()
		if (b.hasSince && utc.Before(b.since)) || (b.hasUntil && utc.After(b.until)) {
			return false
		}
	}
	if b.hasFirstSeenSince || b.hasFirstSeenUntil {
		ts, err := time.Parse(time.RFC3339Nano, stringValue(row["first_seen_at"]))
		if err != nil {
			return false
		}
		utc := ts.UTC()
		if (b.hasFirstSeenSince && utc.Before(b.firstSeenSince)) || (b.hasFirstSeenUntil && utc.After(b.firstSeenUntil)) {
			return false
		}
	}
	return true
}

// filterFindingRowsByTime applies exact-instant RFC 3339Nano boundary checks
// after a widened ±15h Cypher range-index seek so legacy whole-second and
// non-UTC-offset rows evaluate identically to canonical nanosecond rows.
func filterFindingRowsByTime(rows []map[string]any, filters SecurityFindingsFilters) []map[string]any {
	bounds := parseFindingTimeBounds(filters)
	if !bounds.active() {
		return rows
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if bounds.matchesRow(row) {
			out = append(out, row)
		}
	}
	return out
}

type findingsPageResult struct {
	rows          []map[string]any
	truncated     bool
	exactTotal    int
	hasExactTotal bool
	minTotal      int
}

func (h *Handler) fetchTimeGuardedFindings(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (findingsPageResult, error) {
	cypher, params, fetchLimit := buildCloudSecurityFindingsTimeGuardQuery(access, pq)
	rawRows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return findingsPageResult{}, fmt.Errorf("time-guarded findings query: %w", err)
	}
	hitFetchCap := len(rawRows) >= fetchLimit
	filtered := filterFindingRowsByTime(rawRows, pq.Filters)
	rows, truncated, matchedTotal := mergeAndPaginateFindingRows(
		filtered, pq.Offset, pq.Limit, hitFetchCap, pq.Filters.Sort, pq.Filters.dedupDelegatedAdminEnabled(),
	)
	res := findingsPageResult{rows: rows, truncated: truncated}
	if !hitFetchCap {
		res.exactTotal = matchedTotal
		res.hasExactTotal = true
	} else {
		res.minTotal = matchedTotal
	}
	return res, nil
}

// buildCloudSecurityFindingsTimeGuardQuery builds the bounded indexed Cypher
// read for time-filtered GET /api/v0/security/findings requests so Go can apply
// exact-instant filtering, delegated-admin dedup, and exact pagination.
func buildCloudSecurityFindingsTimeGuardQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (string, map[string]any, int) {
	predicates, params := buildFindingPredicates(access, pq)
	fetchLimit := min(max((pq.Offset+pq.Limit+1)*4, 500), maxTimeFindingsFetchLimit)
	params["time_fetch_limit"] = fetchLimit

	var cypher strings.Builder
	cypher.WriteString("MATCH (f:CloudSecurityFinding)\nWHERE ")
	cypher.WriteString(strings.Join(predicates, " AND "))
	cypher.WriteString("\nRETURN\n")
	cypher.WriteString(cloudSecurityFindingReturnColumns)
	cypher.WriteString("\n")
	cypher.WriteString(findingsOrderClause(pq.Filters.Sort))
	cypher.WriteString("\nLIMIT $time_fetch_limit")
	return cypher.String(), params, fetchLimit
}

func summaryRowHasAffectedResources(row map[string]any) bool {
	if v, ok := row["has_affected_resources"].(bool); ok {
		return v
	}
	return findingRowHasAffectedResources(row)
}

func summaryRowBeatsDedupWinner(candidate, winner map[string]any) bool {
	ch, wh := summaryRowHasAffectedResources(candidate), summaryRowHasAffectedResources(winner)
	if ch != wh {
		return ch
	}
	cr, wr := intValue(candidate["severity_rank"]), intValue(winner["severity_rank"])
	if cr != wr {
		return cr > wr
	}
	cl := secfinding.CanonicalizeTimestamp(stringValue(candidate["last_seen_at"]))
	wl := secfinding.CanonicalizeTimestamp(stringValue(winner["last_seen_at"]))
	if cl != wl {
		return cl > wl
	}
	return stringValue(candidate["uid"]) < stringValue(winner["uid"])
}

func dedupSummaryRows(rows []map[string]any, dedupDelegatedAdmin bool) []map[string]any {
	byUID := make(map[string]map[string]any, len(rows))
	unique := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		uid := stringValue(row["uid"])
		if uid == "" {
			continue
		}
		if _, dup := byUID[uid]; dup {
			continue
		}
		byUID[uid] = row
		unique = append(unique, row)
	}
	if !dedupDelegatedAdmin || len(unique) <= 1 {
		return unique
	}
	winners := make(map[string]map[string]any, len(unique))
	order := make([]string, 0, len(unique))
	for _, row := range unique {
		key := strings.TrimSpace(stringValue(row["dedup_key"]))
		if key == "" {
			key = stringValue(row["uid"])
		}
		existing, exists := winners[key]
		if !exists {
			winners[key] = row
			order = append(order, key)
			continue
		}
		if summaryRowBeatsDedupWinner(row, existing) {
			winners[key] = row
		}
	}
	out := make([]map[string]any, 0, len(order))
	for _, key := range order {
		out = append(out, winners[key])
	}
	return out
}

func summaryGroupKeysForRow(row map[string]any, groupBy summaryGroupBy) []string {
	if groupBy == summaryGroupByResourceType {
		keys := stringSliceValue(row["group_keys"])
		if len(keys) == 0 {
			if single := stringValue(row["group_key"]); single != "" {
				keys = []string{single}
			} else {
				return []string{"unattributed"}
			}
		}
		seen := make(map[string]struct{}, len(keys))
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			out = append(out, k)
		}
		return out
	}
	if k := stringValue(row["group_key"]); k != "" {
		return []string{k}
	}
	switch groupBy {
	case summaryGroupBySeverity:
		return []string{"UNKNOWN"}
	case summaryGroupByCategory:
		return []string{"uncategorized"}
	case summaryGroupByResourceType:
		return []string{"unattributed"}
	case summaryGroupByAccountID, summaryGroupBySourceService, summaryGroupByFindingType:
		return []string{"unknown"}
	default:
		return []string{"unknown"}
	}
}

type summaryGroupAccum struct {
	key        string
	count      int
	crit       int
	high       int
	med        int
	low        int
	info       int
	hasExploit int
	hasFix     int
	deduped    int
}

func accumulateSummaryRow(out *decodedSummaryAggregate, byKey map[string]*summaryGroupAccum, row map[string]any, groupBy summaryGroupBy) {
	exploitPtr := boolPtrValue(row["exploit_available"])
	fixPtr := boolPtrValue(row["fix_available"])
	hasExploit := exploitPtr != nil && *exploitPtr
	hasFix := fixPtr != nil && *fixPtr
	isDeduped := len(stringSliceValue(row["source_services"])) > 1
	if hasExploit {
		out.Totals.ExploitAvailable++
	}
	if hasFix {
		out.Totals.FixAvailable++
	}
	if isDeduped {
		out.Totals.CrossToolDeduped++
	}
	if strings.EqualFold(stringValue(row["category"]), "vulnerability") {
		out.VulnTotal++
		if exploitPtr != nil {
			out.VulnExploitPopulated++
		}
		if fixPtr != nil {
			out.VulnFixPopulated++
		}
	}

	sev := stringValue(row["severity_label"])
	for _, k := range summaryGroupKeysForRow(row, groupBy) {
		acc := byKey[k]
		if acc == nil {
			acc = &summaryGroupAccum{key: k}
			byKey[k] = acc
		}
		acc.count++
		switch sev {
		case "CRITICAL":
			acc.crit++
		case "HIGH":
			acc.high++
		case "MEDIUM":
			acc.med++
		case "LOW":
			acc.low++
		case "INFORMATIONAL":
			acc.info++
		}
		if hasExploit {
			acc.hasExploit++
		}
		if hasFix {
			acc.hasFix++
		}
		if isDeduped {
			acc.deduped++
		}
	}
}

func finalizeSummaryGroups(byKey map[string]*summaryGroupAccum, sortKey string, offset, limit int, hitFetchCap bool) ([]SecurityFindingsSummaryGroup, int, bool) {
	ordered := make([]*summaryGroupAccum, 0, len(byKey))
	for _, acc := range byKey {
		ordered = append(ordered, acc)
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		switch sortKey {
		case "critical_desc":
			if a.crit != b.crit {
				return a.crit > b.crit
			}
			if a.count != b.count {
				return a.count > b.count
			}
		case "key_asc":
			return a.key < b.key
		default:
			if a.count != b.count {
				return a.count > b.count
			}
		}
		return a.key < b.key
	})

	totalGroups := len(ordered)
	truncated := hitFetchCap
	if offset >= len(ordered) {
		return []SecurityFindingsSummaryGroup{}, totalGroups, truncated
	}
	window := ordered[offset:]
	if len(window) > limit {
		truncated = true
		window = window[:limit]
	}
	groups := make([]SecurityFindingsSummaryGroup, 0, len(window))
	for _, acc := range window {
		bySev := make(map[string]int, 5)
		for _, pair := range []struct {
			k string
			v int
		}{
			{"CRITICAL", acc.crit},
			{"HIGH", acc.high},
			{"MEDIUM", acc.med},
			{"LOW", acc.low},
			{"INFORMATIONAL", acc.info},
		} {
			if pair.v > 0 {
				bySev[pair.k] = pair.v
			}
		}
		if known := acc.crit + acc.high + acc.med + acc.low + acc.info; acc.count > known {
			bySev["UNKNOWN"] = acc.count - known
		}
		groups = append(groups, SecurityFindingsSummaryGroup{
			Key:                   acc.key,
			Count:                 acc.count,
			BySeverity:            bySev,
			ExploitAvailableCount: acc.hasExploit,
			FixAvailableCount:     acc.hasFix,
			CrossToolDedupedCount: acc.deduped,
		})
	}
	if offset < totalGroups && totalGroups > offset+len(groups) {
		truncated = true
	}
	return groups, totalGroups, truncated
}

// aggregateTimeGuardedSummaryRows applies exact-instant Go filtering,
// delegated-admin dedup, ungrouped totals, grouped breakdowns, deterministic
// sorting, and offset/limit pagination over widened summary candidate rows.
func aggregateTimeGuardedSummaryRows(
	rawRows []map[string]any,
	pq parsedFindingsSummaryQuery,
	hitFetchCap bool,
) decodedSummaryAggregate {
	limit := pq.Limit
	if limit <= 0 {
		limit = DefaultFindingsSummaryLimit
	}
	winners := dedupSummaryRows(filterFindingRowsByTime(rawRows, pq.Filters), pq.Filters.dedupDelegatedAdminEnabled())
	out := decodedSummaryAggregate{
		Groups:        []SecurityFindingsSummaryGroup{},
		TotalFindings: len(winners),
	}
	byKey := make(map[string]*summaryGroupAccum)
	for _, row := range winners {
		accumulateSummaryRow(&out, byKey, row, pq.GroupBy)
	}
	out.Groups, out.TotalGroups, out.Truncated = finalizeSummaryGroups(byKey, pq.Sort, pq.Offset, limit, hitFetchCap)
	return out
}
