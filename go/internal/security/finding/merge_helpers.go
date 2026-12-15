// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// CanonicalTimestampLayout formats UTC timestamps to fixed-width RFC 3339
// nanoseconds so lexicographical Neo4j range-index comparisons (>=, <=, ORDER
// BY) match chronological instant order across whole-second, variable-fraction,
// and timezone-offset inputs.
const CanonicalTimestampLayout = "2006-01-02T15:04:05.000000000Z"

// CanonicalizeTimestamp parses a valid RFC 3339 / RFC 3339Nano timestamp and
// formats it in CanonicalTimestampLayout (fixed-width UTC nanoseconds). Empty
// or non-parseable legacy strings are returned untouched.
func CanonicalizeTimestamp(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return raw
	}
	return parsed.UTC().Format(CanonicalTimestampLayout)
}

func sortedSetKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func compareTimestampInstants(a, b string) int {
	sa, sb := strings.TrimSpace(a), strings.TrimSpace(b)
	ta, errA := time.Parse(time.RFC3339Nano, sa)
	tb, errB := time.Parse(time.RFC3339Nano, sb)
	if errA == nil && errB == nil {
		switch {
		case ta.Before(tb):
			return -1
		case ta.After(tb):
			return 1
		default:
			return 0
		}
	}
	switch {
	case sa < sb:
		return -1
	case sa > sb:
		return 1
	default:
		return 0
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func pickNonEmptyPtr(cur, fallback *string) *string {
	if cur != nil && strings.TrimSpace(*cur) != "" {
		return cur
	}
	if fallback != nil && strings.TrimSpace(*fallback) != "" {
		v := *fallback
		return &v
	}
	return cur
}

func pickBoolPtr(cur, fallback *bool) *bool {
	if cur != nil {
		return cur
	}
	if fallback != nil {
		v := *fallback
		return &v
	}
	return nil
}

// pickIsSample coalesces optional sample flags deterministically: any explicit
// true wins over false or nil, explicit false wins over nil, and all-nil stays
// nil without fabricating false.
func pickIsSample(cur, next *bool) *bool {
	if next == nil {
		return cur
	}
	if *next {
		v := true
		return &v
	}
	if cur == nil {
		v := false
		return &v
	}
	return cur
}

func pickActionSummary(cur, fb *ActionSummary) *ActionSummary {
	if fb == nil {
		return cur
	}
	if cur == nil {
		cp := *fb
		return &cp
	}
	out := *cur
	out.ServiceName = pickNonEmptyPtr(out.ServiceName, fb.ServiceName)
	out.Operation = pickNonEmptyPtr(out.Operation, fb.Operation)
	out.Direction = pickNonEmptyPtr(out.Direction, fb.Direction)
	out.Protocol = pickNonEmptyPtr(out.Protocol, fb.Protocol)
	out.Domain = pickNonEmptyPtr(out.Domain, fb.Domain)
	if out.RemotePort == nil && fb.RemotePort != nil {
		v := *fb.RemotePort
		out.RemotePort = &v
	}
	if out.Blocked == nil && fb.Blocked != nil {
		v := *fb.Blocked
		out.Blocked = &v
	}
	return &out
}

func pickActorSummary(cur, fb *ActorSummary) *ActorSummary {
	if fb == nil {
		return cur
	}
	if cur == nil {
		cp := *fb
		return &cp
	}
	out := *cur
	out.PrincipalARN = pickNonEmptyPtr(out.PrincipalARN, fb.PrincipalARN)
	out.PrincipalType = pickNonEmptyPtr(out.PrincipalType, fb.PrincipalType)
	out.PrincipalID = pickNonEmptyPtr(out.PrincipalID, fb.PrincipalID)
	out.RoleSessionName = pickNonEmptyPtr(out.RoleSessionName, fb.RoleSessionName)
	out.UserName = pickNonEmptyPtr(out.UserName, fb.UserName)
	out.AccessKeyID = pickNonEmptyPtr(out.AccessKeyID, fb.AccessKeyID)
	out.RemoteIP = pickNonEmptyPtr(out.RemoteIP, fb.RemoteIP)
	out.RemoteASN = pickNonEmptyPtr(out.RemoteASN, fb.RemoteASN)
	out.RemoteCountry = pickNonEmptyPtr(out.RemoteCountry, fb.RemoteCountry)
	out.UserAgent = pickNonEmptyPtr(out.UserAgent, fb.UserAgent)
	return &out
}

func slicesCloneEdges(in []ResourceEdge) []ResourceEdge {
	if len(in) == 0 {
		return nil
	}
	out := make([]ResourceEdge, len(in))
	for i, e := range in {
		e.ImageTags = slices.Clone(e.ImageTags)
		out[i] = e
	}
	return out
}

func slicesCloneImageEdges(in []ImageEdge) []ImageEdge {
	if len(in) == 0 {
		return nil
	}
	out := make([]ImageEdge, len(in))
	for i, e := range in {
		e.ImageTags = slices.Clone(e.ImageTags)
		out[i] = e
	}
	return out
}

func sortedResourceEdges(edgeMap map[string]ResourceEdge) []ResourceEdge {
	out := make([]ResourceEdge, 0, len(edgeMap))
	for _, edge := range edgeMap {
		out = append(out, edge)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.ResourceUID != b.ResourceUID {
			return a.ResourceUID < b.ResourceUID
		}
		if a.ResourceARN != b.ResourceARN {
			return a.ResourceARN < b.ResourceARN
		}
		return a.ResourceID < b.ResourceID
	})
	return out
}

func sortedImageEdges(imageEdgeMap map[string]ImageEdge) []ImageEdge {
	if len(imageEdgeMap) == 0 {
		return nil
	}
	out := make([]ImageEdge, 0, len(imageEdgeMap))
	for _, img := range imageEdgeMap {
		out = append(out, img)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.ImageDigest != b.ImageDigest {
			return a.ImageDigest < b.ImageDigest
		}
		return a.ImageUID < b.ImageUID
	})
	return out
}
