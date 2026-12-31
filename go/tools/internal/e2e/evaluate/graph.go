// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"

	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// GraphCounter queries node counts, edge counts, correlations, properties, and
// self-loops against Neo4j or a unit-test double.
type GraphCounter interface {
	CountNodes(ctx context.Context, label string) (int64, error)
	CountEdges(ctx context.Context, relationship string) (int64, error)
	CountCorrelation(ctx context.Context, from, rel, to string) (int64, error)
	CountCorrelationWithEvidence(ctx context.Context, from, rel, to string, evidenceKinds []string) (int64, error)
	ListCorrelationEdgeProperty(ctx context.Context, from, rel, to string, evidenceKinds []string, prop string) ([]string, error)
	ListNodeProperty(ctx context.Context, label, prop string) ([]string, error)
	CountSelfLoopEdges(ctx context.Context, label, relationship, property, value string) (int64, error)
}

// BoltGraphCounter implements GraphCounter over a live Neo4j Bolt driver.
type BoltGraphCounter struct {
	driver neo4j.DriverWithContext
	db     string
}

// OpenGraphCounter opens and verifies a Neo4j Bolt connection.
func OpenGraphCounter(ctx context.Context, uri, user, password, database string) (*BoltGraphCounter, func(), error) {
	if database == "" {
		database = "neo4j"
	}
	driver, err := neo4j.NewDriverWithContext(uri, neo4j.BasicAuth(user, password, ""))
	if err != nil {
		return nil, nil, fmt.Errorf("evaluate: open neo4j driver: %w", err)
	}
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(context.Background())
		return nil, nil, fmt.Errorf("evaluate: verify neo4j connectivity: %w", err)
	}
	return &BoltGraphCounter{driver: driver, db: database}, func() { _ = driver.Close(context.Background()) }, nil
}

func (b *BoltGraphCounter) scalarCount(ctx context.Context, cypher string) (int64, error) {
	result, err := neo4j.ExecuteQuery(ctx, b.driver, cypher, nil,
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(b.db))
	if err != nil {
		return 0, fmt.Errorf("evaluate: execute cypher count: %w", err)
	}
	if len(result.Records) == 0 {
		return 0, nil
	}
	val, _, err := neo4j.GetRecordValue[int64](result.Records[0], "c")
	if err != nil {
		return 0, fmt.Errorf("evaluate: read cypher count column: %w", err)
	}
	return val, nil
}

// CountNodes returns the count of nodes with label.
func (b *BoltGraphCounter) CountNodes(ctx context.Context, label string) (int64, error) {
	if !identRE.MatchString(label) {
		return 0, fmt.Errorf("evaluate: unsafe node label %q", label)
	}
	return b.scalarCount(ctx, fmt.Sprintf("MATCH (n:%s) RETURN count(n) AS c", label))
}

// CountEdges returns the count of relationships of type relationship.
func (b *BoltGraphCounter) CountEdges(ctx context.Context, relationship string) (int64, error) {
	if !identRE.MatchString(relationship) {
		return 0, fmt.Errorf("evaluate: unsafe relationship type %q", relationship)
	}
	return b.scalarCount(ctx, fmt.Sprintf("MATCH ()-[r:%s]->() RETURN count(r) AS c", relationship))
}

// CountCorrelation returns the count of (from)-[rel]->(to) relationships.
func (b *BoltGraphCounter) CountCorrelation(ctx context.Context, from, rel, to string) (int64, error) {
	for _, id := range []string{from, rel, to} {
		if !identRE.MatchString(id) {
			return 0, fmt.Errorf("evaluate: unsafe correlation identifier %q", id)
		}
	}
	return b.scalarCount(ctx, fmt.Sprintf("MATCH (:%s)-[r:%s]->(:%s) RETURN count(r) AS c", from, rel, to))
}

// CountCorrelationWithEvidence returns the count of (from)-[rel]->(to) edges
// whose evidence_kinds property contains every kind in evidenceKinds.
func (b *BoltGraphCounter) CountCorrelationWithEvidence(ctx context.Context, from, rel, to string, evidenceKinds []string) (int64, error) {
	for _, id := range []string{from, rel, to} {
		if !identRE.MatchString(id) {
			return 0, fmt.Errorf("evaluate: unsafe correlation identifier %q", id)
		}
	}
	if len(evidenceKinds) == 0 {
		return b.CountCorrelation(ctx, from, rel, to)
	}
	for _, kind := range evidenceKinds {
		if kind == "" {
			return 0, fmt.Errorf("evaluate: empty evidence kind for (:%s)-[:%s]->(:%s)", from, rel, to)
		}
	}
	rows, err := neo4j.ExecuteQuery(ctx, b.driver,
		fmt.Sprintf("MATCH (:%s)-[r:%s]->(:%s) RETURN r.evidence_kinds AS ek", from, rel, to),
		nil, neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(b.db))
	if err != nil {
		return 0, fmt.Errorf("evaluate: query correlation evidence: %w", err)
	}
	var count int64
	for _, rec := range rows.Records {
		raw, _ := rec.Get("ek")
		if edgeEvidenceContainsAll(raw, evidenceKinds) {
			count++
		}
	}
	return count, nil
}

// ListCorrelationEdgeProperty returns prop for every matching (from)-[rel]->(to)
// edge, optionally narrowed by evidenceKinds.
func (b *BoltGraphCounter) ListCorrelationEdgeProperty(ctx context.Context, from, rel, to string, evidenceKinds []string, prop string) ([]string, error) {
	for _, id := range []string{from, rel, to, prop} {
		if !identRE.MatchString(id) {
			return nil, fmt.Errorf("evaluate: unsafe edge-property identifier %q", id)
		}
	}
	rows, err := neo4j.ExecuteQuery(ctx, b.driver,
		fmt.Sprintf("MATCH (:%s)-[r:%s]->(:%s) RETURN r.evidence_kinds AS ek, r.%s AS pv", from, rel, to, prop),
		nil, neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(b.db))
	if err != nil {
		return nil, fmt.Errorf("evaluate: list correlation edge property: %w", err)
	}
	out := make([]string, 0, len(rows.Records))
	for _, rec := range rows.Records {
		if len(evidenceKinds) > 0 {
			raw, _ := rec.Get("ek")
			if !edgeEvidenceContainsAll(raw, evidenceKinds) {
				continue
			}
		}
		pv, _ := rec.Get("pv")
		out = append(out, boltPropertyString(pv))
	}
	return out, nil
}

// ListNodeProperty returns prop for every node carrying label.
func (b *BoltGraphCounter) ListNodeProperty(ctx context.Context, label, prop string) ([]string, error) {
	for _, id := range []string{label, prop} {
		if !identRE.MatchString(id) {
			return nil, fmt.Errorf("evaluate: unsafe node-property identifier %q", id)
		}
	}
	rows, err := neo4j.ExecuteQuery(ctx, b.driver,
		fmt.Sprintf("MATCH (n:%s) RETURN n.%s AS pv", label, prop),
		nil, neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(b.db))
	if err != nil {
		return nil, fmt.Errorf("evaluate: list node property: %w", err)
	}
	out := make([]string, 0, len(rows.Records))
	for _, rec := range rows.Records {
		pv, _ := rec.Get("pv")
		out = append(out, boltPropertyString(pv))
	}
	return out, nil
}

// CountSelfLoopEdges counts (n:label {property: value})-[:relationship]->(n)
// self-loop relationships.
func (b *BoltGraphCounter) CountSelfLoopEdges(ctx context.Context, label, relationship, property, value string) (int64, error) {
	for _, id := range []string{label, relationship, property} {
		if !identRE.MatchString(id) {
			return 0, fmt.Errorf("evaluate: unsafe self-loop identifier %q", id)
		}
	}
	result, err := neo4j.ExecuteQuery(ctx, b.driver,
		fmt.Sprintf("MATCH (n:%s {%s: $value})-[r:%s]->(m) RETURN elementId(n) AS a, elementId(m) AS b", label, property, relationship),
		map[string]any{"value": value},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(b.db))
	if err != nil {
		return 0, fmt.Errorf("evaluate: execute self-loop count query: %w", err)
	}
	var count int64
	for _, rec := range result.Records {
		a, _ := rec.Get("a")
		bEnd, _ := rec.Get("b")
		as, aok := a.(string)
		bs, bok := bEnd.(string)
		if aok && bok && as != "" && as == bs {
			count++
		}
	}
	return count, nil
}

// CheckGraph evaluates all required correlations, required nodes, required
// self-loops, node count ranges, and edge count ranges from snap via
// goldengate evaluators.
func CheckGraph(ctx context.Context, c GraphCounter, snap gg.Snapshot, report *gg.Report) error {
	for _, rc := range snap.Graph.RequiredCorrelations {
		var (
			count int64
			err   error
		)
		if len(rc.EvidenceKinds) > 0 {
			count, err = c.CountCorrelationWithEvidence(ctx, rc.FromLabel, rc.Relationship, rc.ToLabel, rc.EvidenceKinds)
		} else {
			count, err = c.CountCorrelation(ctx, rc.FromLabel, rc.Relationship, rc.ToLabel)
		}
		if err != nil {
			return fmt.Errorf("evaluate: count correlation %s: %w", rc.ID, err)
		}
		report.Add(gg.EvaluateRequiredCorrelation(rc, count, true))
		for _, prop := range rc.RequiredEdgeProperties {
			values, err := c.ListCorrelationEdgeProperty(ctx, rc.FromLabel, rc.Relationship, rc.ToLabel, rc.EvidenceKinds, prop)
			if err != nil {
				return fmt.Errorf("evaluate: list correlation %s property %s: %w", rc.ID, prop, err)
			}
			report.Add(gg.EvaluateEdgeProperty(rc, prop, values, rc.AllowedEdgePropertyValues[prop], true))
		}
	}

	for _, rn := range snap.Graph.RequiredNodes {
		count, err := c.CountNodes(ctx, rn.Label)
		if err != nil {
			return fmt.Errorf("evaluate: count required node %s (%s): %w", rn.ID, rn.Label, err)
		}
		report.Add(gg.EvaluateRequiredNode(rn, count))
		for _, prop := range rn.RequiredNodeProperties {
			values, err := c.ListNodeProperty(ctx, rn.Label, prop)
			if err != nil {
				return fmt.Errorf("evaluate: list required node %s property %s: %w", rn.ID, prop, err)
			}
			report.Add(gg.EvaluateNodeProperty(rn, prop, values, rn.AllowedNodePropertyValues[prop]))
		}
	}

	for _, rsl := range snap.Graph.RequiredSelfLoops {
		count, err := c.CountSelfLoopEdges(ctx, rsl.Label, rsl.Relationship, rsl.NodeProperty, rsl.NodePropertyValue)
		if err != nil {
			return fmt.Errorf("evaluate: count self-loop %s: %w", rsl.ID, err)
		}
		report.Add(gg.EvaluateRequiredSelfLoop(rsl, count))
	}

	for _, label := range slices.Sorted(maps.Keys(snap.Graph.NodeCounts)) {
		count, err := c.CountNodes(ctx, label)
		if err != nil {
			return fmt.Errorf("evaluate: count nodes %s: %w", label, err)
		}
		report.Add(gg.EvaluateNodeCount(label, snap.Graph.NodeCounts[label], count, true))
	}
	for _, rel := range slices.Sorted(maps.Keys(snap.Graph.EdgeCounts)) {
		count, err := c.CountEdges(ctx, rel)
		if err != nil {
			return fmt.Errorf("evaluate: count edges %s: %w", rel, err)
		}
		report.Add(gg.EvaluateEdgeCount(rel, snap.Graph.EdgeCounts[rel], count, true))
	}
	return nil
}

func boltPropertyString(raw any) string {
	switch value := raw.(type) {
	case string:
		return value
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			s, ok := item.(string)
			if !ok {
				return ""
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, "|")
	case []string:
		return strings.Join(value, "|")
	default:
		return ""
	}
}

func edgeEvidenceContainsAll(raw any, required []string) bool {
	if len(required) == 0 {
		return false
	}
	present := make(map[string]struct{})
	switch kinds := raw.(type) {
	case []any:
		for _, item := range kinds {
			if s, ok := item.(string); ok {
				present[s] = struct{}{}
			}
		}
	case []string:
		for _, s := range kinds {
			present[s] = struct{}{}
		}
	default:
		return false
	}
	for _, want := range required {
		if _, ok := present[want]; !ok {
			return false
		}
	}
	return true
}
