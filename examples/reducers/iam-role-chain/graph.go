// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"regexp"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu-sdk/reducer"
)

// Input fact kinds the plugin reads.
const (
	FactKindPermission = "aws_iam_permission"
	FactKindResource   = "aws_resource"
)

const (
	resourceTypeRole = "aws_iam_role"
	resourceTypeUser = "aws_iam_user"
)

// assumePrincipalPattern mirrors the iam_can_assume pack: only a full ARN with
// no wildcard can name a scanned principal. Service principals and wildcards
// never resolve.
var assumePrincipalPattern = regexp.MustCompile(`^arn:[^*]+$`)

// principal is one scanned IAM role or user.
type principal struct {
	UID  string
	Kind string // "role" or "user"
}

// trustGraph is the principal-to-role assume graph for one fact view. Edges
// point from the principal allowed to assume to the role it may assume.
type trustGraph struct {
	nodes map[string]principal
	// next holds sorted, duplicate-free successor uids per node.
	next map[string][]string
}

// buildGraph resolves one fact view into a trust graph. When live is true,
// tombstoned facts are skipped; when false, every fact counts (the view the
// plugin compares against to find what a tombstone removed).
func buildGraph(facts []reducer.Fact, live bool) trustGraph {
	g := trustGraph{nodes: map[string]principal{}, next: map[string][]string{}}
	index := map[string]string{} // arn or resource_id -> uid
	ambiguous := map[string]bool{}
	claim := func(key, uid string) {
		if key == "" || ambiguous[key] {
			return
		}
		if prev, ok := index[key]; ok && prev != uid {
			// Two different scanned principals claim one key. Resolving it
			// either way would depend on fact order, so abstain.
			delete(index, key)
			ambiguous[key] = true
			return
		}
		index[key] = uid
	}
	for _, f := range facts {
		if f.Kind != FactKindResource || (live && f.Tombstone) {
			continue
		}
		p, ok := principalFromResource(f.Payload)
		if !ok {
			continue
		}
		g.nodes[p.UID] = p
		claim(trimmed(f.Payload, "arn"), p.UID)
		claim(trimmed(f.Payload, "resource_id"), p.UID)
	}
	edges := map[string]map[string]struct{}{}
	for _, f := range facts {
		if f.Kind != FactKindPermission || (live && f.Tombstone) {
			continue
		}
		if trimmed(f.Payload, "policy_source") != "trust" || trimmed(f.Payload, "effect") != "Allow" {
			continue
		}
		target, ok := index[trimmed(f.Payload, "principal_arn")]
		if !ok || g.nodes[target].Kind != "role" {
			continue
		}
		for _, raw := range stringList(f.Payload["assume_principals"]) {
			arn := strings.TrimSpace(raw)
			if !assumePrincipalPattern.MatchString(arn) {
				continue
			}
			from, ok := index[arn]
			if !ok || from == target {
				continue
			}
			if edges[from] == nil {
				edges[from] = map[string]struct{}{}
			}
			edges[from][target] = struct{}{}
		}
	}
	for from, targets := range edges {
		list := make([]string, 0, len(targets))
		for to := range targets {
			list = append(list, to)
		}
		slices.Sort(list)
		g.next[from] = list
	}
	return g
}

func principalFromResource(payload map[string]any) (principal, bool) {
	kind := trimmed(payload, "resource_type")
	var short string
	switch kind {
	case resourceTypeRole:
		short = "role"
	case resourceTypeUser:
		short = "user"
	default:
		return principal{}, false
	}
	// Same coalesce(resource_id, arn) the iam_can_assume pack keys the
	// CloudResource uid on, untrimmed, so both name one node.
	resourceID := stringField(payload, "resource_id")
	if resourceID == "" {
		resourceID = stringField(payload, "arn")
	}
	if strings.TrimSpace(resourceID) == "" {
		return principal{}, false
	}
	uid := cloudResourceUID(stringField(payload, "account_id"), stringField(payload, "region"), kind, resourceID)
	return principal{UID: uid, Kind: short}, true
}

func stringField(payload map[string]any, key string) string {
	s, _ := payload[key].(string)
	return s
}

func trimmed(payload map[string]any, key string) string {
	return strings.TrimSpace(stringField(payload, key))
}

// stringList accepts the JSON shapes a list of strings arrives in.
func stringList(v any) []string {
	switch typed := v.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
