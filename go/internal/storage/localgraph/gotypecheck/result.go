// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"sort"
	"time"
)

func populateStats(res *Result, started time.Time) {
	res.Stats.CoveredFiles = len(res.CoveredFiles)
	res.Stats.EdgesEmitted = len(res.Edges)
	res.Stats.BlockersDetected = len(res.Blockers)
	res.Stats.RootsDetected = len(res.Roots)
	for _, e := range res.Edges {
		switch e.EdgeKind {
		case EdgeKindCalls:
			res.Stats.CallsEmitted++
		case EdgeKindReferences:
			res.Stats.ReferencesEmitted++
		case EdgeKindImplements:
			res.Stats.ImplementsEmitted++
		}
	}
	res.Stats.DurationMS = time.Since(started).Milliseconds()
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

func dedupSortEdges(in []Edge) []Edge {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[Edge]struct{}, len(in))
	out := make([]Edge, 0, len(in))
	for _, e := range in {
		if e.SourceUID == "" || e.TargetUID == "" {
			continue
		}
		if _, dup := seen[e]; dup {
			continue
		}
		seen[e] = struct{}{}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SourcePath != out[j].SourcePath {
			return out[i].SourcePath < out[j].SourcePath
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		if out[i].SourceUID != out[j].SourceUID {
			return out[i].SourceUID < out[j].SourceUID
		}
		if out[i].EdgeKind != out[j].EdgeKind {
			return out[i].EdgeKind < out[j].EdgeKind
		}
		return out[i].TargetUID < out[j].TargetUID
	})
	return out
}

func dedupSortBlockers(in []Blocker) []Blocker {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[Blocker]struct{}, len(in))
	out := make([]Blocker, 0, len(in))
	for _, b := range in {
		if _, dup := seen[b]; dup {
			continue
		}
		seen[b] = struct{}{}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Detail < out[j].Detail
	})
	return out
}

func dedupSortRoots(in []RootHint) []RootHint {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[RootHint]struct{}, len(in))
	out := make([]RootHint, 0, len(in))
	for _, r := range in {
		if r.UID == "" {
			continue
		}
		if _, dup := seen[r]; dup {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].UID != out[j].UID {
			return out[i].UID < out[j].UID
		}
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Framework != out[j].Framework {
			return out[i].Framework < out[j].Framework
		}
		return out[i].Detail < out[j].Detail
	})
	return out
}

func dedupSortModuleErrors(in []ModuleError) []ModuleError {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[ModuleError]struct{}, len(in))
	out := make([]ModuleError, 0, len(in))
	for _, m := range in {
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ModuleDir != out[j].ModuleDir {
			return out[i].ModuleDir < out[j].ModuleDir
		}
		return out[i].Message < out[j].Message
	})
	return out
}
