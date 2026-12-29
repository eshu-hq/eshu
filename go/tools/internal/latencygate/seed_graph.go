// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package latencygate

import (
	"context"
	"fmt"

	neo4j "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// InfraLabels lists the graph node labels seeded to make the #6793 per-label
// aggregate cost visible (go/internal/query/infra_resource_aggregates.go's
// allInfraLabels / querycontract.AllInfraLabels taxonomy).
var InfraLabels = []string{
	"TerraformResource",
	"TerraformStateResource",
	"K8sResource",
	"CloudResource",
	"CloudFormationResource",
	"ArgoCDApplication",
	"CrossplaneXRD",
	"HelmChart",
}

// SeedGraphOptions configures SeedGraph.
type SeedGraphOptions struct {
	URI          string
	Username     string
	Password     string
	DatabaseName string
	// NodesPerLabel is the synthetic node count created for each infra label.
	NodesPerLabel int
}

// SeedGraph bulk-creates opts.NodesPerLabel synthetic nodes per InfraLabels
// entry, one UNWIND CREATE per label, so the infra resource aggregate
// (#6793) has enough infra-labeled nodes for its per-label MATCH cost to be
// measurable. Node properties (provider, environment) are populated so the
// aggregate's by-provider/by-environment grouping has real buckets to walk,
// not an all-null degenerate case.
func SeedGraph(ctx context.Context, opts SeedGraphOptions) error {
	auth := neo4j.NoAuth()
	if opts.Username != "" {
		auth = neo4j.BasicAuth(opts.Username, opts.Password, "")
	}
	driver, err := neo4j.NewDriverWithContext(opts.URI, auth)
	if err != nil {
		return fmt.Errorf("open graph driver: %w", err)
	}
	defer func() { _ = driver.Close(ctx) }()

	for _, label := range InfraLabels {
		if err := seedLabel(ctx, driver, opts.DatabaseName, label, opts.NodesPerLabel); err != nil {
			return fmt.Errorf("seed label %s: %w", label, err)
		}
	}
	return nil
}

// iacGraphSeedBatchSize bounds the UNWIND parameter list per write. NornicDB's
// cost per row grows with batch size on a label carrying a uid UNIQUE
// constraint: measured on a fresh scratch NornicDB v1.3.3 writing 50,000
// TerraformResource rows over 150,000 pre-existing anonymous nodes, batches of
// 250 took 6.6s, 1,000 took 14.3s, and 5,000 took 91.7s; one unbatched 50k-row
// UNWIND stalled a live run for 15+ minutes (issue #6797). 250 sits in the
// near-linear region.
const iacGraphSeedBatchSize = 250

// SeedIaCGraphNodes bulk-creates graph nodes correlated by uid with facts'
// EntityID (via buildIaCGraphNodeRows), one UNWIND CREATE per label, so
// go/internal/query/iac/resources.go's Postgres-then-graph hydration can find
// a matching row for every Postgres-selected IaC inventory candidate SeedGraph
// (or SeedIaCFacts.entity_id) already wrote. This is additional to, not a
// replacement for, SeedGraph's anonymous bulk InfraLabels nodes.
func SeedIaCGraphNodes(ctx context.Context, opts SeedGraphOptions, facts []SeedIaCFact) error {
	auth := neo4j.NoAuth()
	if opts.Username != "" {
		auth = neo4j.BasicAuth(opts.Username, opts.Password, "")
	}
	driver, err := neo4j.NewDriverWithContext(opts.URI, auth)
	if err != nil {
		return fmt.Errorf("open graph driver: %w", err)
	}
	defer func() { _ = driver.Close(ctx) }()

	byLabel := groupIaCGraphNodeRowsByLabel(buildIaCGraphNodeRows(facts))
	for _, label := range iacEntityTypes {
		for _, batch := range batchIaCGraphNodeRows(byLabel[label], iacGraphSeedBatchSize) {
			if err := seedIaCGraphLabelNodes(ctx, driver, opts.DatabaseName, label, batch); err != nil {
				return fmt.Errorf("seed IaC graph nodes for label %s: %w", label, err)
			}
		}
	}
	return nil
}

// seedIaCGraphLabelNodes runs one UNWIND CREATE for all of rows' nodes under
// label. label always comes from iacEntityTypes (via SeedIaCFact.EntityType),
// never external input, so interpolating it into the Cypher text carries no
// injection risk (same reasoning as seedLabel's doc comment).
func seedIaCGraphLabelNodes(ctx context.Context, driver neo4j.DriverWithContext, database, label string, rows []IaCGraphNodeRow) error {
	params := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		params = append(params, map[string]any{
			"uid":           r.UID,
			"id":            r.ID,
			"name":          r.Name,
			"generation_id": r.GenerationID,
			"provider":      r.Provider,
			"resource_type": r.ResourceType,
		})
	}

	// anchor-census: dynamic-label writer; label set bounded by TestSeedLabelsAreAnchorLabels
	cypher := fmt.Sprintf(
		`UNWIND $rows AS row
		 CREATE (n:%s {
		   uid: row.uid,
		   id: row.id,
		   name: row.name,
		   generation_id: row.generation_id,
		   provider: row.provider,
		   resource_type: row.resource_type
		 })`,
		label,
	)

	session := driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: database,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, map[string]any{"rows": params})
	if err != nil {
		return fmt.Errorf("run seed cypher: %w\ncypher=%s", err, cypher)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume seed result: %w", err)
	}
	return nil
}

// seedLabel creates count anonymous nodes for label, one bounded UNWIND CREATE
// per bulkNodeRanges batch over precomputed parameter rows (infraNodeRows). The
// label name is interpolated into the Cypher text (Cypher labels cannot be bind
// parameters); label always comes from the fixed InfraLabels slice, never from
// external input, so this carries no injection risk. Both the range bound and
// the property values are computed in Go: see bulkNodeRanges and infraNodeRows
// for the two NornicDB behaviors that make Cypher-side computation wrong.
func seedLabel(ctx context.Context, driver neo4j.DriverWithContext, database, label string, count int) error {
	props := `id: row.id,
		   provider: row.provider,
		   environment: row.environment,
		   source_system: row.source_system`
	batch := bulkGraphSeedBatchSize
	if infraLabelNeedsIdentity(label) {
		props += `,
		   uid: row.uid,
		   name: row.name,
		   resource_type: row.resource_type`
		if infraLabelNeedsSmallBatches(label) {
			props += `,
		   source_fact_id: row.source_fact_id`
			batch = iacGraphSeedBatchSize
		}
	}
	// anchor-census: dynamic-label writer; label set bounded by TestSeedLabelsAreAnchorLabels
	cypher := fmt.Sprintf("UNWIND $rows AS row\n\t\t CREATE (n:%s {\n\t\t   %s\n\t\t })", label, props)

	for _, r := range bulkNodeRanges(count, batch) {
		if err := runSeedBatch(ctx, driver, database, cypher, map[string]any{"rows": infraNodeRows(label, r)}); err != nil {
			return fmt.Errorf("nodes %d..%d: %w", r.First, r.Last, err)
		}
	}
	return nil
}

// runSeedBatch runs one write statement to completion in its own session.
func runSeedBatch(ctx context.Context, driver neo4j.DriverWithContext, database, cypher string, params map[string]any) error {
	session := driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: database,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		return fmt.Errorf("run seed cypher: %w\ncypher=%s", err, cypher)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume seed result: %w", err)
	}
	return nil
}

const seedRepositoryNodesCypher = `
		UNWIND $nodes AS row
		CREATE (:Repository {
			id: row.id, name: row.name, path: row.path,
			local_path: row.local_path, remote_url: row.remote_url,
			repo_slug: row.repo_slug, has_remote: row.has_remote,
			evidence_source: 'projector/canonical'
		})`

// SeedRepositoryGraph creates the story corpus graph: one :Repository node
// for the anchor and one per related repository, plus one DEPENDS_ON edge
// from the anchor to each related repository so the story's related-set
// fan-out has a real edge list to walk. Node properties are the RepoProjection
// fields the story's repository lookup returns (id, name, path, local_path,
// remote_url, repo_slug, has_remote) plus the canonical projector
// evidence_source; a null-tolerant reader is not assumed, so every property is
// populated.
func SeedRepositoryGraph(ctx context.Context, opts SeedGraphOptions) error {
	auth := neo4j.NoAuth()
	if opts.Username != "" {
		auth = neo4j.BasicAuth(opts.Username, opts.Password, "")
	}
	driver, err := neo4j.NewDriverWithContext(opts.URI, auth)
	if err != nil {
		return fmt.Errorf("open graph driver: %w", err)
	}
	defer func() { _ = driver.Close(ctx) }()

	session := driver.NewSession(ctx, neo4j.SessionConfig{AccessMode: neo4j.AccessModeWrite, DatabaseName: opts.DatabaseName})
	defer func() { _ = session.Close(ctx) }()

	nodes := make([]map[string]any, 0, SeedStoryRepositoryCount)
	nodes = append(nodes, repositoryNodeParams(SeedStoryAnchorID, SeedStoryAnchorName))
	for i := 0; i < SeedStoryRelatedCount; i++ {
		id := SeedStoryRelatedID(i)
		nodes = append(nodes, repositoryNodeParams(id, "Seed Story Related "+id))
	}
	result, err := session.Run(ctx, seedRepositoryNodesCypher, map[string]any{"nodes": nodes})
	if err != nil {
		return fmt.Errorf("seed repository nodes: %w", err)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume repository nodes: %w", err)
	}

	edges := make([]map[string]any, 0, SeedStoryRelatedCount)
	for i := 0; i < SeedStoryRelatedCount; i++ {
		edges = append(edges, map[string]any{"related_id": SeedStoryRelatedID(i)})
	}
	result, err = session.Run(ctx, `
		UNWIND $edges AS row
		MATCH (anchor:Repository {id: $anchor}), (related:Repository {id: row.related_id})
		CREATE (anchor)-[:DEPENDS_ON]->(related)`, map[string]any{"anchor": SeedStoryAnchorID, "edges": edges})
	if err != nil {
		return fmt.Errorf("seed repository edges: %w", err)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume repository edges: %w", err)
	}
	return nil
}

// repositoryNodeParams shapes one :Repository node's properties.
func repositoryNodeParams(id, name string) map[string]any {
	return map[string]any{
		"id":         id,
		"name":       name,
		"path":       "/seed/" + id,
		"local_path": "/seed/" + id,
		"remote_url": "https://example.com/seed/" + id,
		"repo_slug":  "seed/" + id,
		"has_remote": true,
	}
}

// VerifyRepositoryGraphCounts reads back the story node and edge counts and
// fails when either differs, so a graph seed that silently under-creates
// cannot leave the story pilot reading an empty corpus.
func VerifyRepositoryGraphCounts(ctx context.Context, opts SeedGraphOptions) error {
	auth := neo4j.NoAuth()
	if opts.Username != "" {
		auth = neo4j.BasicAuth(opts.Username, opts.Password, "")
	}
	driver, err := neo4j.NewDriverWithContext(opts.URI, auth)
	if err != nil {
		return fmt.Errorf("open graph driver: %w", err)
	}
	defer func() { _ = driver.Close(ctx) }()

	session := driver.NewSession(ctx, neo4j.SessionConfig{AccessMode: neo4j.AccessModeRead, DatabaseName: opts.DatabaseName})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, `
		MATCH (r:Repository)
		WHERE r.id = $anchor OR r.id STARTS WITH $prefix
		RETURN count(r) AS nodes`, map[string]any{"anchor": SeedStoryAnchorID, "prefix": "seed-story-rel-"})
	if err != nil {
		return fmt.Errorf("count repository nodes: %w", err)
	}
	var nodes int64
	if result.Next(ctx) {
		nodes, _ = result.Record().Values[0].(int64)
	}
	if err := result.Err(); err != nil {
		return fmt.Errorf("count repository nodes: %w", err)
	}
	if int(nodes) != SeedStoryRepositoryCount {
		return fmt.Errorf("repository nodes = %d, want %d", nodes, SeedStoryRepositoryCount)
	}

	result, err = session.Run(ctx, `
		MATCH (:Repository {id: $anchor})-[e:DEPENDS_ON]->(:Repository)
		RETURN count(e) AS edges`, map[string]any{"anchor": SeedStoryAnchorID})
	if err != nil {
		return fmt.Errorf("count repository edges: %w", err)
	}
	var edges int64
	if result.Next(ctx) {
		edges, _ = result.Record().Values[0].(int64)
	}
	if err := result.Err(); err != nil {
		return fmt.Errorf("count repository edges: %w", err)
	}
	if int(edges) != SeedStoryRelatedCount {
		return fmt.Errorf("repository edges = %d, want %d", edges, SeedStoryRelatedCount)
	}
	return nil
}
