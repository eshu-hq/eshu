// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/tools/internal/ifa/graphdump"
)

const (
	boltNodesCypher = "MATCH (n) RETURN labels(n) AS labels, properties(n) AS props"
	boltEdgesCypher = "MATCH (a)-[r]->(b) RETURN labels(a) AS fl, properties(a) AS fp, " +
		"type(r) AS rel, properties(r) AS rp, labels(b) AS tl, properties(b) AS tp"
)

// GraphSnapshot holds the canonicalized Neo4j graph bytes, its SHA-256 hex
// digest, and summary node/edge counts.
type GraphSnapshot struct {
	Canonical []byte
	Digest    string
	NodeCount int
	EdgeCount int
}

// SnapshotGraph streams all nodes and relationships from this stack's Neo4j
// instance through graphdump.Canonicalize and computes its SHA-256 digest.
func (s *Stack) SnapshotGraph(ctx context.Context) (GraphSnapshot, error) {
	driver, err := s.OpenNeo4j(ctx)
	if err != nil {
		return GraphSnapshot{}, fmt.Errorf("snapshot graph: %w", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()

	reader := &boltGraphReader{driver: driver, db: s.Neo4jDatabase}
	canonical, err := graphdump.Canonicalize(ctx, reader)
	if err != nil {
		return GraphSnapshot{}, fmt.Errorf("canonicalize graph: %w", err)
	}
	sum := sha256.Sum256(canonical)
	return GraphSnapshot{
		Canonical: canonical,
		Digest:    hex.EncodeToString(sum[:]),
		NodeCount: reader.nodesRead,
		EdgeCount: reader.edgesRead,
	}, nil
}

// QueryCloudResourceNames returns the set of resource_id (full_resource_name)
// values currently present on CloudResource nodes in Neo4j.
func (s *Stack) QueryCloudResourceNames(ctx context.Context) (map[string]struct{}, error) {
	driver, err := s.OpenNeo4j(ctx)
	if err != nil {
		return nil, fmt.Errorf("query cloud resources: %w", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()

	session := driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: s.Neo4jDatabase,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, "MATCH (r:CloudResource) RETURN r.resource_id AS name", nil)
	if err != nil {
		return nil, fmt.Errorf("run cloud resource query: %w", err)
	}
	out := map[string]struct{}{}
	for result.Next(ctx) {
		raw, _ := result.Record().Get("name")
		if name, ok := raw.(string); ok && name != "" {
			out[name] = struct{}{}
		}
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud resource rows: %w", err)
	}
	return out, nil
}

// UnifiedDiff formats a concise line-by-line unified diff between two canonical
// graph dumps so digest mismatches show the exact differing lines.
func UnifiedDiff(labelA string, a []byte, labelB string, b []byte, maxLines int) string {
	linesA := strings.Split(string(a), "\n")
	linesB := strings.Split(string(b), "\n")
	if maxLines <= 0 {
		maxLines = 120
	}

	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", labelA, labelB)

	i, j, emitted := 0, 0, 0
	for i < len(linesA) || j < len(linesB) {
		if i < len(linesA) && j < len(linesB) && linesA[i] == linesB[j] {
			i++
			j++
			continue
		}
		if emitted >= maxLines {
			fmt.Fprintf(&out, "... (diff truncated at %d lines)\n", maxLines)
			break
		}
		fmt.Fprintf(&out, "@@ -%d +%d @@\n", i+1, j+1)
		// Synchronize by scanning ahead within a small window to keep diff readable.
		syncA, syncB := findResync(linesA, i, linesB, j, 32)
		for k := i; k < syncA && emitted < maxLines; k++ {
			fmt.Fprintf(&out, "-%s\n", linesA[k])
			emitted++
		}
		for k := j; k < syncB && emitted < maxLines; k++ {
			fmt.Fprintf(&out, "+%s\n", linesB[k])
			emitted++
		}
		i, j = syncA, syncB
	}
	return out.String()
}

func findResync(a []string, i int, b []string, j, window int) (int, int) {
	maxI := min(len(a), i+window)
	maxJ := min(len(b), j+window)
	for dist := 1; dist <= window; dist++ {
		for di := 0; di <= dist; di++ {
			dj := dist - di
			ni, nj := i+di, j+dj
			if ni < maxI && nj < maxJ && a[ni] == b[nj] {
				return ni, nj
			}
		}
	}
	return min(len(a), i+1), min(len(b), j+1)
}

type boltGraphReader struct {
	driver    neo4j.DriverWithContext
	db        string
	nodesRead int
	edgesRead int
}

func (b *boltGraphReader) StreamNodes(ctx context.Context, yield func(graphdump.Node) error) error {
	session := b.driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: b.db,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, boltNodesCypher, nil)
	if err != nil {
		return fmt.Errorf("execute node dump query: %w", err)
	}
	for result.Next(ctx) {
		rec := result.Record()
		labelsRaw, _ := rec.Get("labels")
		propsRaw, _ := rec.Get("props")
		b.nodesRead++
		if err := yield(graphdump.Node{
			Labels: boltStringSlice(labelsRaw),
			Props:  boltPropsMap(propsRaw),
		}); err != nil {
			return err
		}
	}
	if err := result.Err(); err != nil {
		return fmt.Errorf("stream node dump rows: %w", err)
	}
	return nil
}

func (b *boltGraphReader) StreamEdges(ctx context.Context, yield func(graphdump.Edge) error) error {
	session := b.driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: b.db,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, boltEdgesCypher, nil)
	if err != nil {
		return fmt.Errorf("execute edge dump query: %w", err)
	}
	for result.Next(ctx) {
		rec := result.Record()
		fromLabelsRaw, _ := rec.Get("fl")
		fromPropsRaw, _ := rec.Get("fp")
		relTypeRaw, _ := rec.Get("rel")
		relPropsRaw, _ := rec.Get("rp")
		toLabelsRaw, _ := rec.Get("tl")
		toPropsRaw, _ := rec.Get("tp")
		relType, _ := relTypeRaw.(string)
		b.edgesRead++
		if err := yield(graphdump.Edge{
			Type:       relType,
			FromLabels: boltStringSlice(fromLabelsRaw),
			FromProps:  boltPropsMap(fromPropsRaw),
			ToLabels:   boltStringSlice(toLabelsRaw),
			ToProps:    boltPropsMap(toPropsRaw),
			Props:      boltPropsMap(relPropsRaw),
		}); err != nil {
			return err
		}
	}
	if err := result.Err(); err != nil {
		return fmt.Errorf("stream edge dump rows: %w", err)
	}
	return nil
}

func boltStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func boltPropsMap(raw any) map[string]any {
	m, _ := raw.(map[string]any)
	return m
}

var _ graphdump.Reader = (*boltGraphReader)(nil)
