// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// AdvisoryRouteIDPattern is the structural advisory-id recognizer shared by
// the SQL seed_keys predicate and the Go display/normalization predicate
// (eshu-hq/eshu#10410, arbiter ruling 3.5): a leading alphabetic token, a
// hyphen, then an id body of alphanumerics, hyphen, dot, underscore, or
// colon. Case is carried by the character classes, so no case folding is
// needed at the match site. The root recognizer parity test pins the
// shipped query to this exact string and exercises both sides against one
// vector table.
const AdvisoryRouteIDPattern = `^[A-Za-z][A-Za-z0-9]*-[A-Za-z0-9][A-Za-z0-9:._-]*$`

var advisoryRouteIDPattern = regexp.MustCompile(AdvisoryRouteIDPattern)

// IsAdvisoryRouteID reports whether value is a recognized advisory route
// id after trimming. Exported for the staying root recognizer parity and
// normalization tests, which pin SQL/Go agreement.
func IsAdvisoryRouteID(value string) bool {
	return advisoryRouteIDPattern.MatchString(strings.TrimSpace(value))
}

// isAlphaToken reports whether token is a non-empty run of ASCII letters.
// Normalization uppercases leading tokens of this shape (pysec- to PYSEC-,
// debian-cve- to DEBIAN-CVE-) and stops at the first token carrying a digit.
func isAlphaToken(token string) bool {
	if token == "" {
		return false
	}
	for i := 0; i < len(token); i++ {
		if c := token[i]; c < 'A' || (c > 'Z' && c < 'a') || c > 'z' {
			return false
		}
	}
	return true
}

func anyMapSliceVal(payload map[string]any, key string) []map[string]any {
	raw, ok := payload[key].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if row, ok := item.(map[string]any); ok {
			out = append(out, row)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func addSet(values map[string]struct{}, value string) {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		values[trimmed] = struct{}{}
	}
}

// SetToSortedSlice copies a set into a sorted slice, or nil when empty.
// Exported for the staying root work-item evidence state helper, which
// shares the rendering.
func SetToSortedSlice(values map[string]struct{}) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func sortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	for _, value := range values {
		addSet(seen, value)
	}
	return SetToSortedSlice(seen)
}

// mapVal extracts a trimmed, non-empty map payload value. Copied from
// supply/chain/alerts' store.go (formerly root package query's
// security_alert_reconciliation.go, moved #6642): the advisory model reads
// cvss_metrics and parsed_affected_range through it, and an unexported
// symbol cannot be called across the package boundary. The names stay the
// source's because they are neutral; only the location changes with the
// #6060/#6642 moves.
func mapVal(payload map[string]any, key string) map[string]any {
	raw, ok := payload[key].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]any, len(raw))
	for key, value := range raw {
		if strings.TrimSpace(key) != "" && value != nil {
			out[key] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// stringMapSliceVal extracts a sanitized []map[string]string payload value.
// Copied from supply/chain/alerts' store.go for the same reason as mapVal:
// the advisory model reads severity through it.
func stringMapSliceVal(payload map[string]any, key string) []map[string]string {
	items, ok := payload[key].([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]map[string]string, 0, len(items))
	for _, item := range items {
		raw, ok := item.(map[string]any)
		if !ok {
			continue
		}
		row := make(map[string]string, len(raw))
		for key, value := range raw {
			text := strings.TrimSpace(fmt.Sprint(value))
			if strings.TrimSpace(key) != "" && text != "" && text != "<nil>" {
				row[key] = text
			}
		}
		if len(row) > 0 {
			out = append(out, row)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// derefFloat64 returns the value a *float64 points at, or 0 when it is nil,
// matching the pre-typing floatVal(0) behavior for a field this migration
// converts from a raw payload lookup to a typed pointer. Copied from the
// former root package query helper of the same shape (deleted when the
// advisory family moved in the #6060 lane-A PR1); decode.DerefString covers
// only the *string case, and no other query package needs this one.
func derefFloat64(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func sourceConfidenceLabel(values map[string]struct{}) string {
	switch len(values) {
	case 0:
		return ""
	case 1:
		for value := range values {
			return value
		}
	}
	return "mixed"
}

func sortAdvisoryEvidence(row *EvidenceRow) {
	sort.SliceStable(row.Sources, func(i, j int) bool {
		if row.Sources[i].Source == row.Sources[j].Source {
			return row.Sources[i].ID < row.Sources[j].ID
		}
		return row.Sources[i].Source < row.Sources[j].Source
	})
	sort.SliceStable(row.AffectedPackages, func(i, j int) bool {
		if row.AffectedPackages[i].PackageID == row.AffectedPackages[j].PackageID {
			return row.AffectedPackages[i].Source < row.AffectedPackages[j].Source
		}
		return row.AffectedPackages[i].PackageID < row.AffectedPackages[j].PackageID
	})
	sort.SliceStable(row.AffectedProducts, func(i, j int) bool {
		return row.AffectedProducts[i].MatchCriteriaID < row.AffectedProducts[j].MatchCriteriaID
	})
	sort.SliceStable(row.EPSS, func(i, j int) bool {
		return row.EPSS[i].ScoreDate < row.EPSS[j].ScoreDate
	})
	sort.SliceStable(row.KEV, func(i, j int) bool {
		return row.KEV[i].DateAdded < row.KEV[j].DateAdded
	})
	sort.SliceStable(row.References, func(i, j int) bool {
		return row.References[i].URL < row.References[j].URL
	})
}
