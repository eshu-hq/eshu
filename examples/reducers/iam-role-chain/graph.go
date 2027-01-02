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

// principalIndex maps each unique ARN or resource_id in one fact view to its
// principal UID, abstaining on any key claimed by two distinct UIDs in that
// same view so resolution never depends on fact order.
type principalIndex struct {
	byKey     map[string]string
	ambiguous map[string]bool
}

func newPrincipalIndex() *principalIndex {
	return &principalIndex{
		byKey:     map[string]string{},
		ambiguous: map[string]bool{},
	}
}

func (idx *principalIndex) claim(key, uid string) {
	if key == "" || idx.ambiguous[key] {
		return
	}
	if prev, ok := idx.byKey[key]; ok && prev != uid {
		// Two different scanned principals claim one key. Resolving it
		// either way would depend on fact order, so abstain.
		delete(idx.byKey, key)
		idx.ambiguous[key] = true
		return
	}
	idx.byKey[key] = uid
}

func (idx *principalIndex) lookup(key string) (string, bool) {
	uid, ok := idx.byKey[key]
	return uid, ok
}

// buildGraph resolves the live fact view into a trust graph. Tombstoned facts
// are skipped.
func buildGraph(facts []reducer.Fact) trustGraph {
	g := trustGraph{nodes: map[string]principal{}, next: map[string][]string{}}
	idx := newPrincipalIndex()
	for _, f := range facts {
		if f.Kind != FactKindResource || f.Tombstone {
			continue
		}
		p, ok := principalFromResource(f.Payload)
		if !ok {
			continue
		}
		g.nodes[p.UID] = p
		idx.claim(trimmed(f.Payload, "arn"), p.UID)
		idx.claim(trimmed(f.Payload, "resource_id"), p.UID)
	}
	edges := map[string]map[string]struct{}{}
	for _, f := range facts {
		if f.Kind != FactKindPermission || f.Tombstone {
			continue
		}
		if trimmed(f.Payload, "policy_source") != "trust" || trimmed(f.Payload, "effect") != "Allow" {
			continue
		}
		target, ok := idx.lookup(trimmed(f.Payload, "principal_arn"))
		if !ok || g.nodes[target].Kind != "role" {
			continue
		}
		for _, raw := range stringList(f.Payload["assume_principals"]) {
			arn := strings.TrimSpace(raw)
			if !assumePrincipalPattern.MatchString(arn) {
				continue
			}
			from, ok := idx.lookup(arn)
			if !ok || from == target {
				continue
			}
			addTrustEdge(edges, from, target)
		}
	}
	finalizeTrustEdges(&g, edges)
	return g
}

// buildEverGraph builds the union trust graph used to discover pairs that may
// need retraction. Live resources use an ambiguity-abstaining index (matching
// buildGraph), while tombstoned resources collect every tombstoned UID per key
// (deduplicated and sorted) so a role deleted and recreated one or more times
// under the same ARN never suppresses retracts for any live or prior UID.
func buildEverGraph(facts []reducer.Fact) trustGraph {
	g := trustGraph{nodes: map[string]principal{}, next: map[string][]string{}}
	liveIdx := newPrincipalIndex()
	deadByKey := map[string][]string{}
	addDead := func(key, uid string) {
		if key == "" || slices.Contains(deadByKey[key], uid) {
			return
		}
		deadByKey[key] = append(deadByKey[key], uid)
	}
	for _, f := range facts {
		if f.Kind != FactKindResource {
			continue
		}
		p, ok := principalFromResource(f.Payload)
		if !ok {
			continue
		}
		g.nodes[p.UID] = p
		arn := trimmed(f.Payload, "arn")
		resourceID := trimmed(f.Payload, "resource_id")
		if f.Tombstone {
			addDead(arn, p.UID)
			addDead(resourceID, p.UID)
			continue
		}
		liveIdx.claim(arn, p.UID)
		liveIdx.claim(resourceID, p.UID)
	}
	for key := range deadByKey {
		slices.Sort(deadByKey[key])
	}
	resolveAll := func(key string) []string {
		var out []string
		if uid, ok := liveIdx.lookup(key); ok {
			out = append(out, uid)
		}
		for _, uid := range deadByKey[key] {
			if !slices.Contains(out, uid) {
				out = append(out, uid)
			}
		}
		return out
	}
	edges := map[string]map[string]struct{}{}
	for _, f := range facts {
		if f.Kind != FactKindPermission {
			continue
		}
		if trimmed(f.Payload, "policy_source") != "trust" || trimmed(f.Payload, "effect") != "Allow" {
			continue
		}
		targets := resolveAll(trimmed(f.Payload, "principal_arn"))
		if len(targets) == 0 {
			continue
		}
		for _, raw := range stringList(f.Payload["assume_principals"]) {
			arn := strings.TrimSpace(raw)
			if !assumePrincipalPattern.MatchString(arn) {
				continue
			}
			froms := resolveAll(arn)
			for _, target := range targets {
				if g.nodes[target].Kind != "role" {
					continue
				}
				for _, from := range froms {
					if from == target {
						continue
					}
					addTrustEdge(edges, from, target)
				}
			}
		}
	}
	finalizeTrustEdges(&g, edges)
	return g
}

func addTrustEdge(edges map[string]map[string]struct{}, from, target string) {
	if edges[from] == nil {
		edges[from] = map[string]struct{}{}
	}
	edges[from][target] = struct{}{}
}

func finalizeTrustEdges(g *trustGraph, edges map[string]map[string]struct{}) {
	for from, targets := range edges {
		list := make([]string, 0, len(targets))
		for to := range targets {
			list = append(list, to)
		}
		slices.Sort(list)
		g.next[from] = list
	}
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
