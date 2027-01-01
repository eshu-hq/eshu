// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repodepfixture

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

const (
	// ConcurrencyOduName is the canonical Odù name for the eight-source
	// repository-dependency concurrency scenario.
	ConcurrencyOduName = "odu:repo-dependency-concurrency"
	// BackfillProofOduName is the canonical Odù name for the retained-shape
	// relationship-backfill proof scenario.
	BackfillProofOduName = "odu:repo-dependency-backfill-proof"

	repositoryFactKind       = "repository"
	contentFactKind          = "content"
	sharedFollowupFactKind   = "shared_followup"
	sourceCount              = 8
	contentPath              = "env/ifa-prod-proof/main.tf"
	candidateStableKeyPrefix = "backfill-family-candidate:"
	genericStableKeyPrefix   = "backfill-generic-distractor:"
	genericPayloadBytes      = 3072
)

type fixtureEdge struct {
	sourceAlias string
	targetAlias string
}

var fixtureEdges = []fixtureEdge{
	{sourceAlias: "source-01", targetAlias: "target-hub"},
	{sourceAlias: "source-02", targetAlias: "target-hub"},
	{sourceAlias: "source-03", targetAlias: "target-hub"},
	{sourceAlias: "source-04", targetAlias: "target-hub"},
	{sourceAlias: "source-05", targetAlias: "source-06"},
	{sourceAlias: "source-06", targetAlias: "source-05"},
	{sourceAlias: "source-07", targetAlias: "target-07"},
	{sourceAlias: "source-08", targetAlias: "target-08"},
}

type backfillScopeShape struct {
	alias      string
	sourceRows int
	candidates int
}

var backfillScopeShapes = []backfillScopeShape{
	{alias: "source-01", sourceRows: 14190, candidates: 12},
	{alias: "source-02", sourceRows: 11322, candidates: 24},
	{alias: "source-03", sourceRows: 4818, candidates: 4},
	{alias: "source-04", sourceRows: 164, candidates: 2},
	{alias: "source-05", sourceRows: 14190, candidates: 12},
	{alias: "source-06", sourceRows: 11322, candidates: 24},
	{alias: "source-07", sourceRows: 4818, candidates: 4},
	{alias: "source-08", sourceRows: 164, candidates: 2},
}

// ConcurrencyFacts returns the eight-source repository dependency concurrency
// fixture facts (four-way fan-in, reciprocal pair, disjoint targets, self
// reference, and prefix collision).
func ConcurrencyFacts() []facts.Envelope {
	out := make([]facts.Envelope, 0, sourceCount*3+5)
	for _, edge := range fixtureEdges {
		out = append(out, sourceFacts(edge)...)
	}
	out = append(
		out,
		contentFact("source-01", "env/ifa-prod-proof/self.tf", "source-01"),
		contentFact("source-07", "env/ifa-prod-proof/prefix.tf", "target-07-extra"),
	)
	for _, alias := range []string{"target-hub", "target-07", "target-08"} {
		out = append(out, repositoryFact(alias))
	}
	return out
}

// BackfillProofFacts returns the retained-shape relationship-backfill proof
// fixture facts built by expanding ConcurrencyFacts to the measured worst-scope
// cardinalities (60,988 source rows including 84 relationship-family candidates
// and one dual-arm fact).
func BackfillProofFacts() []facts.Envelope {
	out := ConcurrencyFacts()
	markDualArmFact(out)

	targets := make(map[string]string, len(fixtureEdges))
	for _, edge := range fixtureEdges {
		targets[edge.sourceAlias] = edge.targetAlias
	}
	for _, shape := range backfillScopeShapes {
		currentSourceRows := sourceRowCount(out, shape.alias)
		for candidate := currentSourceRows; candidate < shape.candidates; candidate++ {
			out = append(out, backfillCandidateFact(shape.alias, candidate))
		}
		genericCount := shape.sourceRows - shape.candidates
		for generic := 0; generic < genericCount; generic++ {
			out = append(out, backfillGenericFact(shape.alias, targets[shape.alias], generic))
		}
	}
	return out
}

// RepositoryCatalog derives the production repository catalog from "repository"
// facts, deduping by RepoID keeping the first occurrence.
func RepositoryCatalog(envelopes []facts.Envelope) []relationships.CatalogEntry {
	seen := map[string]struct{}{}
	var catalog []relationships.CatalogEntry
	for _, envelope := range envelopes {
		if envelope.FactKind != repositoryFactKind {
			continue
		}
		entry, ok := relationships.RepositoryCatalogEntry(envelope.Payload)
		if !ok {
			continue
		}
		if _, dup := seen[entry.RepoID]; dup {
			continue
		}
		seen[entry.RepoID] = struct{}{}
		catalog = append(catalog, entry)
	}
	return catalog
}

// DiscoveredEvidence runs relationships.DiscoverEvidence over envelopes using
// the catalog derived by RepositoryCatalog.
func DiscoveredEvidence(envelopes []facts.Envelope) []relationships.EvidenceFact {
	return relationships.DiscoverEvidence(envelopes, RepositoryCatalog(envelopes))
}

func sourceFacts(edge fixtureEdge) []facts.Envelope {
	repoID := repoIDFor(edge.sourceAlias)
	scopeID := scopeIDFor(edge.sourceAlias)
	generationID := generationIDFor(edge.sourceAlias)
	rootURI := "synthetic/" + edge.sourceAlias

	return []facts.Envelope{
		repositoryFact(edge.sourceAlias),
		contentFact(edge.sourceAlias, contentPath, edge.targetAlias),
		factEnvelope(
			sharedFollowupFactKind,
			scopeID,
			generationID,
			"shared_followup:"+repoID+":deployment_mapping",
			map[string]any{
				"entity_key":     "deployment:" + edge.sourceAlias,
				"reason":         "repository snapshot emitted deployment mapping follow-up",
				"reducer_domain": "deployment_mapping",
				"repo_id":        repoID,
			},
			rootURI,
		),
	}
}

func contentFact(sourceAlias, path, targetAlias string) facts.Envelope {
	repoID := repoIDFor(sourceAlias)
	return factEnvelope(
		contentFactKind,
		scopeIDFor(sourceAlias),
		generationIDFor(sourceAlias),
		"content:"+repoID+":"+path,
		map[string]any{
			"artifact_type":    "terraform_hcl",
			"commit_sha":       "0123456789abcdef0123456789abcdef01234567",
			"content_body":     fmt.Sprintf("app_repo = %q\n", targetAlias),
			"content_path":     path,
			"parsed_file_data": terraformAppRepoParsedFileData(targetAlias),
			"repo_id":          repoID,
		},
		"synthetic/"+sourceAlias+"/"+path,
	)
}

// terraformAppRepoParsedFileData is the eshu-parser v0.5.0 (d8dc9f4c)
// terraform_repo_references bucket for `app_repo = "<alias>"`. Discovery is
// structured-only and ignores content_body.
func terraformAppRepoParsedFileData(alias string) map[string]any {
	return map[string]any{
		"terraform_repo_references": []any{
			map[string]any{
				"name":     alias,
				"ref_kind": "app_repo",
				"value":    alias,
			},
		},
	}
}

func repositoryFact(alias string) facts.Envelope {
	repoID := repoIDFor(alias)
	generationID := generationIDFor(alias)
	return factEnvelope(
		repositoryFactKind,
		scopeIDFor(alias),
		generationID,
		"repository:"+repoID,
		map[string]any{
			"name":          alias,
			"repo_id":       repoID,
			"repo_slug":     "synthetic/" + alias,
			"source_run_id": generationID,
		},
		"synthetic/"+alias,
	)
}

func factEnvelope(
	factKind string,
	scopeID string,
	generationID string,
	stableFactKey string,
	payload map[string]any,
	sourceURI string,
) facts.Envelope {
	return facts.Envelope{
		FactID: facts.StableID(
			"IfaRepoDependencyFact",
			map[string]any{
				"fact_kind":     factKind,
				"generation_id": generationID,
				"scope_id":      scopeID,
				"stable_key":    stableFactKey,
			},
		),
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         factKind,
		StableFactKey:    stableFactKey,
		CollectorKind:    "git",
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		Payload:          payload,
		SourceRef: facts.Ref{
			SourceSystem:   "git",
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        stableFactKey,
			SourceURI:      sourceURI,
			SourceRecordID: stableFactKey,
		},
	}
}

func sourceRowCount(input []facts.Envelope, alias string) int {
	repoID := repoIDFor(alias)
	count := 0
	for _, fact := range input {
		if fact.FactKind != contentFactKind && fact.FactKind != "file" && fact.FactKind != cloud.GCPCloudRelationshipFactKind {
			continue
		}
		if fact.Payload["repo_id"] == repoID {
			count++
		}
	}
	return count
}

func markDualArmFact(input []facts.Envelope) {
	wantStableKey := "content:" + repoIDFor("source-05") + ":" + contentPath
	for i := range input {
		if input[i].StableFactKey == wantStableKey {
			input[i].Payload["linked_repo_id"] = repoIDFor("source-06")
			return
		}
	}
}

func backfillCandidateFact(alias string, index int) facts.Envelope {
	repoID := repoIDFor(alias)
	path := fmt.Sprintf("env/ifa-backfill-proof/candidate-%05d.tf", index)
	stableKey := fmt.Sprintf("%s%s:%05d", candidateStableKeyPrefix, repoID, index)
	return factEnvelope(
		contentFactKind,
		scopeIDFor(alias),
		generationIDFor(alias),
		stableKey,
		map[string]any{
			"artifact_type": "terraform_hcl",
			"commit_sha":    "0123456789abcdef0123456789abcdef01234567",
			"content_body":  "# relationship-family candidate without a catalog reference\n",
			"content_path":  path,
			"repo_id":       repoID,
		},
		"synthetic/"+alias+"/"+path,
	)
}

func backfillGenericFact(alias, targetAlias string, index int) facts.Envelope {
	repoID := repoIDFor(alias)
	path := fmt.Sprintf("src/ifa-backfill-proof/distractor-%05d.go", index)
	stableKey := fmt.Sprintf("%s%s:%05d", genericStableKeyPrefix, repoID, index)
	content := "// documentation mentions " + targetAlias + " but is not relationship configuration\n" +
		backfillNoise(stableKey, genericPayloadBytes)
	return factEnvelope(
		contentFactKind,
		scopeIDFor(alias),
		generationIDFor(alias),
		stableKey,
		map[string]any{
			"artifact_type":          "text",
			"commit_sha":             "0123456789abcdef0123456789abcdef01234567",
			"content_body":           content,
			"content_path":           path,
			"mentions_catalog_alias": true,
			"repo_id":                repoID,
		},
		"synthetic/"+alias+"/"+path,
	)
}

func backfillNoise(key string, size int) string {
	if size <= 0 {
		return ""
	}
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"
	state := uint64(1469598103934665603)
	for i := 0; i < len(key); i++ {
		state ^= uint64(key[i])
		state *= 1099511628211
	}
	if state == 0 {
		state = 1
	}
	var builder strings.Builder
	builder.Grow(size)
	for i := 0; i < size; i++ {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		builder.WriteByte(alphabet[state&63])
	}
	return builder.String()
}

func repoIDFor(alias string) string {
	return "repository:" + alias
}

func scopeIDFor(alias string) string {
	return scope.GitRepositoryScopePrefix + repoIDFor(alias)
}

func generationIDFor(alias string) string {
	return "generation:repo-dependency:" + alias
}
