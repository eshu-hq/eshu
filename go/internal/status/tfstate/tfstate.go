// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/tfstatewarning"
)

// LocatorSerial reports the most recent observed state serial for
// one Terraform-state scope, keyed by the scope-level safe locator hash so the
// report never carries raw bucket names, S3 keys, or local file paths.
type LocatorSerial struct {
	SafeLocatorHash string
	BackendKind     string
	Lineage         string
	Serial          int64
	GenerationID    string
	ObservedAt      time.Time
}

// LocatorWarning reports recent warning_fact observations for one
// Terraform-state scope, grouped by warning_kind so operators can spot patterns
// without scanning the full fact stream.
type LocatorWarning struct {
	SafeLocatorHash string
	BackendKind     string
	WarningKind     string
	Reason          string
	Severity        string
	Actionability   string
	Source          string
	SourceHandle    string
	GenerationID    string
	ObservedAt      time.Time
}

// WarningSummary reports bounded Terraform-state warning totals
// by warning kind, reason, and scope class for release-gate readback.
type WarningSummary struct {
	WarningKind   string
	Reason        string
	ScopeClass    string
	Severity      string
	Actionability string
	Count         int
}

// MaxRecentWarnings caps the number of recent warning rows the
// admin status surface will return per safe_locator_hash. Postgres still owns
// the canonical history; this bound prevents the JSON projection from growing
// without limits across restarts.
const MaxRecentWarnings = 50

// MaxRecentWarningsTotal caps the recent warning rows the status surface
// returns across all locators. MaxRecentWarnings bounds each locator, but the
// locator count grows with the Terraform-state fleet, so the sum needs its own
// bound. BoundRecentWarnings keeps the newest rows, and the report flags the
// cut with RecentWarningsTruncated.
const MaxRecentWarningsTotal = 200

// BoundRecentWarnings keeps at most MaxRecentWarningsTotal rows, preferring the
// most recently observed (ties broken by locator hash, then warning kind, so the
// kept set is stable). It reports whether rows were dropped. Callers still run
// SortWarnings on the result for wire ordering.
func BoundRecentWarnings(rows []LocatorWarning) ([]LocatorWarning, bool) {
	if len(rows) <= MaxRecentWarningsTotal {
		return rows, false
	}
	newest := CloneWarnings(rows)
	sort.SliceStable(newest, func(i, j int) bool {
		left, right := newest[i], newest[j]
		if !left.ObservedAt.Equal(right.ObservedAt) {
			return left.ObservedAt.After(right.ObservedAt)
		}
		if left.SafeLocatorHash != right.SafeLocatorHash {
			return left.SafeLocatorHash < right.SafeLocatorHash
		}
		return left.WarningKind < right.WarningKind
	})
	return newest[:MaxRecentWarningsTotal], true
}

// CloneSerials returns a defensive copy of a serial slice so the
// report cannot be mutated by callers after rendering.
func CloneSerials(rows []LocatorSerial) []LocatorSerial {
	if len(rows) == 0 {
		return nil
	}
	cloned := make([]LocatorSerial, len(rows))
	copy(cloned, rows)
	return cloned
}

// CloneWarnings returns a defensive copy of a warning slice.
func CloneWarnings(rows []LocatorWarning) []LocatorWarning {
	if len(rows) == 0 {
		return nil
	}
	cloned := make([]LocatorWarning, len(rows))
	copy(cloned, rows)
	for i := range cloned {
		if strings.TrimSpace(cloned[i].Severity) != "" && strings.TrimSpace(cloned[i].Actionability) != "" {
			continue
		}
		classification, ok := tfstatewarning.Classify(cloned[i].WarningKind, cloned[i].Reason)
		if !ok {
			continue
		}
		if strings.TrimSpace(cloned[i].Severity) == "" {
			cloned[i].Severity = classification.Severity
		}
		if strings.TrimSpace(cloned[i].Actionability) == "" {
			cloned[i].Actionability = classification.Actionability
		}
	}
	return cloned
}

// SortSerials orders serial rows deterministically by safe
// locator hash so JSON output is stable across reads.
func SortSerials(rows []LocatorSerial) []LocatorSerial {
	cloned := CloneSerials(rows)
	sort.SliceStable(cloned, func(i, j int) bool {
		left := strings.TrimSpace(cloned[i].SafeLocatorHash)
		right := strings.TrimSpace(cloned[j].SafeLocatorHash)
		return left < right
	})
	return cloned
}

// SortWarnings orders warnings deterministically by safe locator
// hash, then warning_kind, then ObservedAt descending. The Postgres query is
// expected to bound the input; this enforces ordering for stable JSON output.
func SortWarnings(rows []LocatorWarning) []LocatorWarning {
	cloned := CloneWarnings(rows)
	sort.SliceStable(cloned, func(i, j int) bool {
		left := cloned[i]
		right := cloned[j]
		if left.SafeLocatorHash != right.SafeLocatorHash {
			return left.SafeLocatorHash < right.SafeLocatorHash
		}
		if left.WarningKind != right.WarningKind {
			return left.WarningKind < right.WarningKind
		}
		return left.ObservedAt.After(right.ObservedAt)
	})
	return cloned
}

// GroupWarningsByKind buckets warnings per safe locator hash and
// warning_kind, returning a map keyed first by SafeLocatorHash then WarningKind.
// The Postgres query already caps results per locator; the grouping here only
// projects the bounded input into operator-friendly shape.
func GroupWarningsByKind(
	rows []LocatorWarning,
) map[string]map[string][]LocatorWarning {
	if len(rows) == 0 {
		return map[string]map[string][]LocatorWarning{}
	}
	grouped := map[string]map[string][]LocatorWarning{}
	for _, row := range rows {
		hash := strings.TrimSpace(row.SafeLocatorHash)
		kind := strings.TrimSpace(row.WarningKind)
		if hash == "" || kind == "" {
			continue
		}
		if _, ok := grouped[hash]; !ok {
			grouped[hash] = map[string][]LocatorWarning{}
		}
		grouped[hash][kind] = append(grouped[hash][kind], row)
	}
	return grouped
}

// SummarizeWarnings returns deterministic aggregate warning
// totals. ScopeClass is currently the sanitized backend kind because that is
// the stable public class for a Terraform-state scope without exposing raw
// locators.
func SummarizeWarnings(rows []LocatorWarning) []WarningSummary {
	if len(rows) == 0 {
		return nil
	}
	type key struct {
		warningKind   string
		reason        string
		scopeClass    string
		severity      string
		actionability string
	}
	counts := map[key]int{}
	for _, row := range rows {
		warningKind := strings.TrimSpace(row.WarningKind)
		reason := strings.TrimSpace(row.Reason)
		if warningKind == "" || reason == "" {
			continue
		}
		scopeClass := strings.ToLower(strings.TrimSpace(row.BackendKind))
		if scopeClass == "" {
			scopeClass = "unknown"
		}
		severity := strings.TrimSpace(row.Severity)
		actionability := strings.TrimSpace(row.Actionability)
		if severity == "" || actionability == "" {
			if classification, ok := tfstatewarning.Classify(warningKind, reason); ok {
				severity = classification.Severity
				actionability = classification.Actionability
			}
		}
		counts[key{
			warningKind:   warningKind,
			reason:        reason,
			scopeClass:    scopeClass,
			severity:      severity,
			actionability: actionability,
		}]++
	}
	if len(counts) == 0 {
		return nil
	}
	keys := make([]key, 0, len(counts))
	for summaryKey := range counts {
		keys = append(keys, summaryKey)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].warningKind != keys[j].warningKind {
			return keys[i].warningKind < keys[j].warningKind
		}
		if keys[i].reason != keys[j].reason {
			return keys[i].reason < keys[j].reason
		}
		if keys[i].scopeClass != keys[j].scopeClass {
			return keys[i].scopeClass < keys[j].scopeClass
		}
		if keys[i].severity != keys[j].severity {
			return keys[i].severity < keys[j].severity
		}
		return keys[i].actionability < keys[j].actionability
	})
	summaries := make([]WarningSummary, 0, len(keys))
	for _, summaryKey := range keys {
		summaries = append(summaries, WarningSummary{
			WarningKind:   summaryKey.warningKind,
			Reason:        summaryKey.reason,
			ScopeClass:    summaryKey.scopeClass,
			Severity:      summaryKey.severity,
			Actionability: summaryKey.actionability,
			Count:         counts[summaryKey],
		})
	}
	return summaries
}
