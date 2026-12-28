// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"fmt"
	"sort"
	"strings"
)

func isReviewdContext(ctx string) bool {
	return ctx == "reviewd" || strings.HasPrefix(ctx, "reviewd/")
}

func isFailingConclusion(c string) bool {
	switch c {
	case "failure", "cancelled", "timed_out", "action_required":
		return true
	default:
		return false
	}
}

func isSupersededRedConclusion(c string) bool {
	switch c {
	case "failure", "timed_out", "action_required":
		return true
	default:
		return false
	}
}

func isKnownConclusion(c string) bool {
	switch c {
	case "success", "skipped", "neutral", "failure", "cancelled", "timed_out", "action_required":
		return true
	default:
		return false
	}
}

func isGreenConclusion(c string) bool {
	switch c {
	case "success", "skipped", "neutral":
		return true
	default:
		return false
	}
}

func toSet(items []string) map[string]struct{} {
	m := make(map[string]struct{}, len(items))
	for _, s := range items {
		m[s] = struct{}{}
	}
	return m
}

func evaluateManifestCheckRun(checks []CheckRun, ctx string) (state string, newestSuite int64, supersededSuites []int64) {
	var matching []CheckRun
	for _, r := range checks {
		if r.Name == ctx {
			matching = append(matching, r)
			if r.Suite > newestSuite {
				newestSuite = r.Suite
			}
		}
	}
	if len(matching) == 0 {
		return "absent", 0, nil
	}
	supSet := make(map[int64]struct{})
	allSuccess := true
	anyPending := false
	firstNonSuccess := ""
	for _, r := range matching {
		if r.Suite != newestSuite && r.Suite != 0 {
			if r.Status != "completed" || r.Conclusion != "success" {
				supSet[r.Suite] = struct{}{}
			}
			continue
		}
		if r.Status != "completed" {
			allSuccess = false
			anyPending = true
		} else if r.Conclusion != "success" {
			allSuccess = false
			if firstNonSuccess == "" {
				firstNonSuccess = r.Conclusion
			}
		}
	}
	for s := range supSet {
		supersededSuites = append(supersededSuites, s)
	}
	sort.Slice(supersededSuites, func(i, j int) bool { return supersededSuites[i] < supersededSuites[j] })

	switch {
	case allSuccess:
		return "success", newestSuite, supersededSuites
	case anyPending:
		return "pending", newestSuite, supersededSuites
	case firstNonSuccess != "":
		return firstNonSuccess, newestSuite, supersededSuites
	default:
		return "unknown", newestSuite, supersededSuites
	}
}

func firstCommitStatusState(statuses []CommitStatus, ctx string) string {
	for _, st := range statuses {
		if st.Context == ctx {
			if st.State == "" {
				return "unreadable"
			}
			return st.State
		}
	}
	return "absent"
}

func formatSupersededEntry(rows []CheckRun) string {
	sorted := append([]CheckRun(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool {
		var ai, aj int64
		if sorted[i].ID != nil {
			ai = *sorted[i].ID
		}
		if sorted[j].ID != nil {
			aj = *sorted[j].ID
		}
		return ai < aj
	})
	parts := make([]string, len(sorted))
	for i, r := range sorted {
		var id int64
		if r.ID != nil {
			id = *r.ID
		}
		ts := r.CompletedAt
		if ts == "" {
			ts = "time unknown"
		}
		parts[i] = fmt.Sprintf("(check run %d, %s, %s)", id, r.Conclusion, ts)
	}
	return strings.Join(parts, "; ")
}

func inSet(m map[string]struct{}, k string) bool {
	_, ok := m[k]
	return ok
}

func uniqueSorted(items []string) []string {
	m := make(map[string]struct{}, len(items))
	for _, it := range items {
		m[it] = struct{}{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedMapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
