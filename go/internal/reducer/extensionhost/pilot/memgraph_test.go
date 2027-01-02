// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// memEdge is one relationship in memGraph.
type memEdge struct {
	Type, Source, Target string
	Props                map[string]any
}

// memGraph models the Cypher the generic writers emit, closely enough to
// prove the host's write plan end to end without a database:
//
//   - edge upsert: MATCH both endpoints by identity (a missing endpoint writes
//     nothing), MERGE the relationship on (type, source, target, every
//     RelationshipIdentityKeys value), and with PreserveForeignOwner SET only a
//     relationship whose evidence_source and rule_pack equal the row's;
//   - pair retract: DELETE the relationship of the type between each named
//     pair, fenced by scope_id IN ScopeIDs, evidence_source, and rule_pack.
//
// Nodes are seeded by the test; the pilot writes no nodes. The live Neo4j test
// repeats the proof on the real Cypher.
type memGraph struct {
	mu    sync.Mutex
	nodes map[string]bool
	edges map[string]memEdge
	// nodeWrites and nodeRetracts count calls so a test can prove the pilot
	// never touched nodes.
	nodeWrites, nodeRetracts int
}

func newMemGraph(uids ...string) *memGraph {
	g := &memGraph{nodes: map[string]bool{}, edges: map[string]memEdge{}}
	for _, uid := range uids {
		g.nodes[uid] = true
	}
	return g
}

func (g *memGraph) WriteNodes(context.Context, generic.NodeWriteSpec, []map[string]any, generic.Provenance) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nodeWrites++
	return nil
}

func (g *memGraph) RetractNodes(context.Context, generic.NodeRetractSpec, []map[string]any) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nodeRetracts++
	return nil
}

func endpointUID(keys, rowKeys []string, row map[string]any, prefix string) (string, error) {
	if len(keys) != 1 || keys[0] != "uid" {
		return "", fmt.Errorf("memGraph models uid endpoints only, got %v", keys)
	}
	field := prefix + "uid"
	if len(rowKeys) == 1 {
		field = rowKeys[0]
	}
	uid, ok := row[field].(string)
	if !ok || uid == "" {
		return "", fmt.Errorf("row has no %s: %v", field, row)
	}
	return uid, nil
}

func edgeKey(typ, src, dst string, relKeys []string, props map[string]any) string {
	parts := []string{typ, src, dst}
	for _, k := range relKeys {
		parts = append(parts, k+"="+fmt.Sprint(props[k]))
	}
	return strings.Join(parts, "|")
}

// WriteEdges applies one edge upsert batch.
func (g *memGraph) WriteEdges(_ context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, prov generic.Provenance) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, row := range rows {
		src, err := endpointUID(spec.SourceIdentityKeys, spec.SourceRowKeys, row, "source_")
		if err != nil {
			return err
		}
		dst, err := endpointUID(spec.TargetIdentityKeys, spec.TargetRowKeys, row, "target_")
		if err != nil {
			return err
		}
		if !g.nodes[src] || !g.nodes[dst] {
			continue
		}
		props := map[string]any{
			"scope_id": prov.ScopeID, "generation_id": prov.GenerationID,
			"evidence_source": prov.EvidenceSource, "truth_level": string(prov.TruthLevel),
			"rule_pack": prov.RulePack,
		}
		for _, k := range spec.RelationshipIdentityKeys {
			v, ok := row[k]
			if !ok || fmt.Sprint(v) == "" {
				return fmt.Errorf("row missing relationship identity key %q", k)
			}
			props[k] = v
		}
		for _, k := range spec.Properties {
			props[k] = row[k]
		}
		key := edgeKey(spec.EdgeType, src, dst, spec.RelationshipIdentityKeys, props)
		if old, ok := g.edges[key]; ok && spec.PreserveForeignOwner {
			if old.Props["evidence_source"] != prov.EvidenceSource || old.Props["rule_pack"] != prov.RulePack {
				continue
			}
		}
		g.edges[key] = memEdge{Type: spec.EdgeType, Source: src, Target: dst, Props: props}
	}
	return nil
}

// RetractEdgesByPairs applies one fenced exact-pair retract batch.
func (g *memGraph) RetractEdgesByPairs(_ context.Context, spec generic.EdgePairRetractSpec, pairs []map[string]any) error {
	if len(spec.ScopeIDs) == 0 || spec.EvidenceSource == "" {
		return fmt.Errorf("pair retract needs a scope and evidence source fence")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, row := range pairs {
		src, err := endpointUID(spec.SourceIdentityKeys, nil, row, "source_")
		if err != nil {
			return err
		}
		dst, err := endpointUID(spec.TargetIdentityKeys, nil, row, "target_")
		if err != nil {
			return err
		}
		for key, e := range g.edges {
			if e.Type != spec.EdgeType || e.Source != src || e.Target != dst {
				continue
			}
			if !slices.Contains(spec.ScopeIDs, fmt.Sprint(e.Props["scope_id"])) ||
				e.Props["evidence_source"] != spec.EvidenceSource ||
				(spec.RulePack != "" && e.Props["rule_pack"] != spec.RulePack) {
				continue
			}
			delete(g.edges, key)
		}
	}
	return nil
}

// RetractEdges applies the pack's scope-wide retract: every edge of the listed
// types between the two labels, fenced by scope, evidence source, and (when
// set) rule pack, with AdoptLegacyUnpackedOwner also matching a blank
// rule_pack.
func (g *memGraph) RetractEdges(_ context.Context, spec generic.EdgeRetractSpec) error {
	if len(spec.ScopeIDs) == 0 || spec.EvidenceSource == "" {
		return fmt.Errorf("scope retract needs a scope and evidence source fence")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, e := range g.edges {
		if !slices.Contains(spec.EdgeTypes, e.Type) ||
			!slices.Contains(spec.ScopeIDs, fmt.Sprint(e.Props["scope_id"])) ||
			e.Props["evidence_source"] != spec.EvidenceSource {
			continue
		}
		if spec.RulePack != "" {
			pack, _ := e.Props["rule_pack"].(string)
			if pack != spec.RulePack && (!spec.AdoptLegacyUnpackedOwner || pack != "") {
				continue
			}
		}
		delete(g.edges, key)
	}
	return nil
}

// ownedBy returns the edges whose evidence_source is source.
func (g *memGraph) ownedBy(source string) []memEdge {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []memEdge
	for _, e := range g.edges {
		if e.Props["evidence_source"] == source {
			out = append(out, e)
		}
	}
	return out
}

// canonicalEdgeLines renders plugin edges the way the pilot's golden file
// does: "from>to|hops|via,...".
func canonicalEdgeLines(edges []memEdge) ([]string, error) {
	lines := make([]string, 0, len(edges))
	for _, e := range edges {
		hops, err := intValue(e.Props["hop_count"])
		if err != nil {
			return nil, err
		}
		via, err := stringsValue(e.Props["via"])
		if err != nil {
			return nil, err
		}
		lines = append(lines, e.Source+">"+e.Target+"|"+strconv.Itoa(hops)+"|"+strings.Join(via, ","))
	}
	return lines, nil
}

// intValue reads an integer property whatever JSON decoding made of it.
func intValue(v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		if n != float64(int(n)) {
			return 0, fmt.Errorf("hop_count %v is not whole", n)
		}
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		return int(i), err
	}
	return 0, fmt.Errorf("hop_count has type %T", v)
}

func stringsValue(v any) ([]string, error) {
	switch s := v.(type) {
	case []string:
		return s, nil
	case []any:
		out := make([]string, 0, len(s))
		for _, x := range s {
			str, ok := x.(string)
			if !ok {
				return nil, fmt.Errorf("via element has type %T", x)
			}
			out = append(out, str)
		}
		return out, nil
	}
	return nil, fmt.Errorf("via has type %T", v)
}
