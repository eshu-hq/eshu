// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"sort"
	"strings"
	"time"
)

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
