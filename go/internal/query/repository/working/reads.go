// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"context"
	"fmt"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// relatedRepo is one related repository and the edges between it and the
// anchor, from one scan direction.
type relatedRepo struct {
	id    string
	name  string
	edges []edgeFact
}

// platformLink is one aggregated Claim -> XRD repository link.
type platformLink struct {
	id         string
	name       string
	xrdCount   int
	claimCount int
}

// envCounts is one aggregated environment row from one source.
type envCounts struct {
	name          string
	workloadCount int
	instanceCount int
	evidenceCount int
}

// graphFacts is everything the section reads return for one anchor.
type graphFacts struct {
	outgoing          []relatedRepo
	incoming          []relatedRepo
	scanTruncated     bool
	reverseDependents int
	providers         []platformLink
	consumers         []platformLink
	platformTruncated bool
	environments      []envCounts
	envTruncated      bool
}

// readStage names one section read for errors and span attributes.
type readStage string

// ReadError reports which section read failed. It wraps the backend error so
// graph-availability classification still sees it.
type ReadError struct {
	Stage readStage
	Err   error
}

func (e *ReadError) Error() string { return fmt.Sprintf("working context %s read: %v", e.Stage, e.Err) }

// Unwrap returns the backend error.
func (e *ReadError) Unwrap() error { return e.Err }

// loadGraphFacts runs the eight section reads concurrently. They are
// independent single-anchor reads, so concurrency changes latency only; each
// writes its own result slot, and the first error (in fixed read order) fails
// the whole response rather than serving a silently partial one.
func loadGraphFacts(ctx context.Context, graph querycontract.GraphQuery, repoID string, access querycontract.RepositoryAccessFilter) (graphFacts, error) {
	q := buildQueries(access)
	params := func(limit int) map[string]any {
		return access.GraphParams(map[string]any{
			"repo_id":           repoID,
			"scan_limit":        limit + 1,
			"ci_evidence_kinds": ciEvidenceKinds,
		})
	}

	var (
		facts                               graphFacts
		outgoing, incoming                  []map[string]any
		providers, consumers                []map[string]any
		instanceEnvs, ownedEnvs, targetEnvs []map[string]any
		reverseRows                         []map[string]any
		wg                                  sync.WaitGroup
		errs                                = make([]error, 8)
	)
	reads := []struct {
		stage  readStage
		cypher string
		limit  int
		out    *[]map[string]any
	}{
		{"outgoing_relationships", q.outgoing, RelationshipScanLimit, &outgoing},
		{"incoming_relationships", q.incoming, RelationshipScanLimit, &incoming},
		{"reverse_dependents", q.reverseDependents, RelationshipScanLimit, &reverseRows},
		{"platform_providers", q.providers, RelationshipScanLimit, &providers},
		{"platform_consumers", q.consumers, RelationshipScanLimit, &consumers},
		{"environment_instances", EnvironmentInstancesCypher, EnvironmentScanLimit, &instanceEnvs},
		{"environment_owned_evidence", EnvironmentOwnedEvidenceCypher, EnvironmentScanLimit, &ownedEnvs},
		{"environment_targeting_evidence", q.targetingEvidence, EnvironmentScanLimit, &targetEnvs},
	}
	wg.Add(len(reads))
	for i, read := range reads {
		go func() {
			defer wg.Done()
			rows, err := graph.Run(ctx, read.cypher, params(read.limit))
			if err != nil {
				errs[i] = &ReadError{Stage: read.stage, Err: err}
				return
			}
			*read.out = rows
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return graphFacts{}, err
		}
	}

	var outTrunc, inTrunc, provTrunc, consTrunc, instTrunc, ownTrunc, targetTrunc bool
	facts.outgoing, outTrunc = relatedReposFromRows(outgoing)
	facts.incoming, inTrunc = relatedReposFromRows(incoming)
	facts.scanTruncated = outTrunc || inTrunc
	if len(reverseRows) > 0 {
		facts.reverseDependents = querycontract.IntVal(reverseRows[0], "reverse_dependents")
	}
	facts.providers, provTrunc = platformLinksFromRows(providers)
	facts.consumers, consTrunc = platformLinksFromRows(consumers)
	facts.platformTruncated = provTrunc || consTrunc
	var inst, own, target []envCounts
	inst, instTrunc = envCountsFromRows(instanceEnvs)
	own, ownTrunc = envCountsFromRows(ownedEnvs)
	target, targetTrunc = envCountsFromRows(targetEnvs)
	facts.environments = append(append(inst, own...), target...)
	facts.envTruncated = instTrunc || ownTrunc || targetTrunc
	return facts, nil
}

func relatedReposFromRows(rows []map[string]any) ([]relatedRepo, bool) {
	truncated := len(rows) > RelationshipScanLimit
	if truncated {
		rows = rows[:RelationshipScanLimit]
	}
	repos := make([]relatedRepo, 0, len(rows))
	for _, row := range rows {
		repo := relatedRepo{id: querycontract.StringVal(row, "other_id"), name: querycontract.StringVal(row, "other_name")}
		if repo.id == "" {
			continue
		}
		edges, _ := row["edges"].([]any)
		for _, raw := range edges {
			tuple, _ := raw.([]any)
			if len(tuple) < 4 {
				continue
			}
			repo.edges = append(repo.edges, edgeFact{
				relType:      tupleString(tuple[0]),
				evidenceType: tupleString(tuple[1]),
				sourceTool:   tupleString(tuple[2]),
				ciKind:       tupleString(tuple[3]) == "ci",
			})
		}
		repos = append(repos, repo)
	}
	return repos, truncated
}

func tupleString(value any) string {
	s, _ := value.(string)
	return s
}

func platformLinksFromRows(rows []map[string]any) ([]platformLink, bool) {
	truncated := len(rows) > RelationshipScanLimit
	if truncated {
		rows = rows[:RelationshipScanLimit]
	}
	links := make([]platformLink, 0, len(rows))
	for _, row := range rows {
		link := platformLink{
			id:         querycontract.StringVal(row, "other_id"),
			name:       querycontract.StringVal(row, "other_name"),
			xrdCount:   querycontract.IntVal(row, "xrd_count"),
			claimCount: querycontract.IntVal(row, "claim_count"),
		}
		if link.id != "" {
			links = append(links, link)
		}
	}
	return links, truncated
}

func envCountsFromRows(rows []map[string]any) ([]envCounts, bool) {
	truncated := len(rows) > EnvironmentScanLimit
	if truncated {
		rows = rows[:EnvironmentScanLimit]
	}
	envs := make([]envCounts, 0, len(rows))
	for _, row := range rows {
		env := envCounts{
			name:          querycontract.StringVal(row, "environment"),
			workloadCount: querycontract.IntVal(row, "workload_count"),
			instanceCount: querycontract.IntVal(row, "instance_count"),
			evidenceCount: querycontract.IntVal(row, "evidence_count"),
		}
		if env.name != "" {
			envs = append(envs, env)
		}
	}
	return envs, truncated
}
