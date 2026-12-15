// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"strings"
	"time"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

const (
	// timeRangeIndexWidenWindow widens Cypher lexicographical range bounds on
	// f.last_seen_at and f.first_seen_at by ±15h so pre-migration rows holding
	// unpadded whole-second UTC strings or non-UTC RFC 3339 offsets (-12:00..+14:00)
	// are always retrieved by the range index before exact-instant datetime() filtering.
	timeRangeIndexWidenWindow = 15 * time.Hour

	// findingRFC3339Regex matches strictly valid Gregorian RFC 3339 / RFC 3339Nano
	// timestamps with timezone offsets inside ±14:59 (within the ±15h index widen
	// window and Java ZoneOffset bounds). Guarding datetime(toUpper(...)) behind
	// CASE WHEN <prop> =~ findingRFC3339Regex prevents Neo4j planner AND-reordering
	// from ever throwing a runtime parse error on NULL, empty, or malformed rows.
	findingRFC3339Regex = `^([0-9]{4}-((0[13578]|1[02])-(0[1-9]|[12][0-9]|3[01])|(0[469]|11)-(0[1-9]|[12][0-9]|30)|02-(0[1-9]|1[0-9]|2[0-8]))|([0-9]{2}(0[48]|[2468][048]|[13579][26])|([02468][048]|[13579][26])00)-02-29)[Tt]([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]([.][0-9]{1,9})?([Zz]|[+-](0[0-9]|1[0-4]):[0-5][0-9])$`

	// findingLastSeenSortExpr orders f.last_seen_at by exact UTC instant in Cypher
	// so whole-second ('Z') and fractional ('.') or offset legacy rows never invert.
	// Missing or invalid strings fall back to the minimum ISO-8601 datetime rather
	// than NULL because Cypher sorts NULL first under ORDER BY ... DESC.
	findingLastSeenSortExpr = "CASE WHEN f.last_seen_at =~ '" + findingRFC3339Regex + "' THEN datetime(toUpper(f.last_seen_at)) ELSE datetime('0000-01-01T00:00:00Z') END"
)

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

// appendFindingTimePredicates appends widened ±15h range-index predicates first
// (keeping Neo4j NodeIndexSeekByRange eligible on last_seen_at / first_seen_at)
// followed by a CASE-guarded exact-instant datetime() comparison in Cypher.
func appendFindingTimePredicates(
	predicates []string,
	params map[string]any,
	field, sinceParam, untilParam, sinceRaw, untilRaw string,
) []string {
	var exactChecks []string
	if sinceRaw != "" {
		indexParam := sinceParam + "_index"
		predicates = append(predicates, field+" >= $"+indexParam)
		params[indexParam] = widenSinceIndexBound(sinceRaw)
		params[sinceParam] = secfinding.CanonicalizeTimestamp(sinceRaw)
		exactChecks = append(exactChecks, "datetime(toUpper("+field+")) >= datetime($"+sinceParam+")")
	}
	if untilRaw != "" {
		indexParam := untilParam + "_index"
		predicates = append(predicates, field+" <= $"+indexParam)
		params[indexParam] = widenUntilIndexBound(untilRaw)
		params[untilParam] = secfinding.CanonicalizeTimestamp(untilRaw)
		exactChecks = append(exactChecks, "datetime(toUpper("+field+")) <= datetime($"+untilParam+")")
	}
	if len(exactChecks) > 0 {
		predicates = append(predicates,
			"CASE WHEN "+field+" =~ '"+findingRFC3339Regex+"' THEN "+strings.Join(exactChecks, " AND ")+" ELSE false END",
		)
	}
	return predicates
}

// canonicalTimestampSortKey normalizes valid RFC 3339 timestamps to fixed-width
// UTC nanoseconds for Go-side sorting and dedup tiebreaks, returning "" for
// empty or malformed values so they sort last in DESC order just like Cypher.
func canonicalTimestampSortKey(raw string) string {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return parsed.UTC().Format(secfinding.CanonicalTimestampLayout)
}
