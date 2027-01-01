// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"crypto/sha1" // #nosec G505 -- non-cryptographic stable artifact ID digest, not a security primitive
	"encoding/hex"
	"fmt"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	codecall "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/call"

	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
)

// copyRepoRelationshipMetadata preserves durable evidence pointers on graph
// edge writes while keeping the full evidence payload in Postgres.
//
// #5441 widens this narrow allowlist by exactly two fields — source_revision
// and first_party_ref_version, answering "which git revision / which module
// version is declared for env Y" directly from the edge instead of a
// Postgres round trip at query time. Every other Details key still stays out
// of the graph. A third field, destination_namespace, was deliberately
// removed before merge (#5441 review round 2): it has no evidence producer
// on any of the five widened relationship types — see the Candidate doc
// comment in go/internal/relationships/evidence_canonical.go. Absent values copy as ""
// (never omitted, never Cypher null), matching every other optional field
// here (resolution_source, rationale, #5441).
// Cypher's remove-on-null semantics — "" is the only value this shared
// writer treats uniformly across both backends.
func copyRepoRelationshipMetadata(rowMap map[string]any, payload map[string]any, rowGenerationID string) {
	rowMap["resolved_id"] = sourcecypher.PayloadString(payload, "resolved_id")
	generationID := sourcecypher.PayloadString(payload, "generation_id")
	if generationID == "" {
		generationID = rowGenerationID
	}
	rowMap["generation_id"] = generationID
	rowMap["evidence_count"] = sourcecypher.PayloadInt(payload, "evidence_count")
	rowMap["evidence_kinds"] = sourcecypher.PayloadStringSlice(payload, "evidence_kinds")
	rowMap["resolution_source"] = sourcecypher.PayloadString(payload, "resolution_source")
	rowMap["confidence"] = sourcecypher.RepoRelationshipConfidence(sourcecypher.PayloadFloat(payload, "confidence"))
	rationale := sourcecypher.PayloadString(payload, "rationale")
	rowMap["rationale"] = rationale
	rowMap["reason"] = sourcecypher.RepoRelationshipReason(
		sourcecypher.PayloadString(payload, "reason"),
		rationale,
		sourcecypher.PayloadString(payload, "evidence_type"),
		sourcecypher.PayloadString(payload, "relationship_type"),
	)
	rowMap["source_revision"] = sourcecypher.PayloadString(payload, "source_revision")
	rowMap["first_party_ref_version"] = sourcecypher.PayloadString(payload, "first_party_ref_version")
}

// repoEvidenceArtifactRowsFromIntent builds bounded graph nodes from reducer
// evidence summaries while preserving raw detail ownership in Postgres.
// ref_value/ref_pinned (issue #5372) are carried through unchanged when the
// reducer computed them (GitHub Actions evidence only); this function is not
// the place that classifies a ref as pinned.
func repoEvidenceArtifactRowsFromIntent(
	row sharedintent.Row,
	evidenceSource string,
) []map[string]any {
	payload := row.Payload
	repoID := sourcecypher.PayloadString(payload, "repo_id")
	targetRepoID := sourcecypher.PayloadString(payload, "target_repo_id")
	if repoID == "" || targetRepoID == "" {
		return nil
	}
	artifacts := sourcecypher.PayloadMapSlice(payload, "evidence_artifacts")
	if len(artifacts) == 0 {
		return nil
	}

	relationshipType := sourcecypher.PayloadString(payload, "relationship_type")
	resolvedID := sourcecypher.PayloadString(payload, "resolved_id")
	generationID := sourcecypher.PayloadString(payload, "generation_id")
	if generationID == "" {
		generationID = row.GenerationID
	}
	rows := make([]map[string]any, 0, len(artifacts))
	for _, artifact := range artifacts {
		evidenceKind := sourcecypher.PayloadString(artifact, "evidence_kind")
		path := sourcecypher.PayloadString(artifact, "path")
		matchedValue := sourcecypher.PayloadString(artifact, "matched_value")
		fluxName := sourcecypher.PayloadString(artifact, "flux_git_repository_name")
		fluxNamespace := sourcecypher.PayloadString(artifact, "flux_git_repository_namespace")
		name := path
		if name == "" {
			name = evidenceKind
		}
		identitySuffix := []string(nil)
		if evidenceKind == "FLUX_GIT_REPOSITORY_SOURCE" {
			identitySuffix = []string{fluxNamespace, fluxName}
		}
		artifactID := repoEvidenceArtifactID(resolvedID, evidenceKind, path, matchedValue, identitySuffix...)
		row := map[string]any{
			"artifact_id":                   artifactID,
			"name":                          name,
			"repo_id":                       repoID,
			"target_repo_id":                targetRepoID,
			"relationship_type":             relationshipType,
			"resolved_id":                   resolvedID,
			"generation_id":                 generationID,
			"evidence_kind":                 evidenceKind,
			"artifact_family":               sourcecypher.PayloadString(artifact, "artifact_family"),
			"path":                          path,
			"extractor":                     sourcecypher.PayloadString(artifact, "extractor"),
			"environment":                   sourcecypher.PayloadString(artifact, "environment"),
			"runtime_platform_kind":         sourcecypher.PayloadString(artifact, "runtime_platform_kind"),
			"matched_alias":                 sourcecypher.PayloadString(artifact, "matched_alias"),
			"matched_value":                 matchedValue,
			"flux_git_repository_name":      fluxName,
			"flux_git_repository_namespace": fluxNamespace,
			"confidence":                    sourcecypher.PayloadFloat(artifact, "confidence"),
			"evidence_source":               evidenceSource,
		}
		// Propagate byte-level citation fields when the artifact carries them so
		// the EvidenceArtifact graph node exposes start_line/end_line/commit_sha
		// to the query surface. Every key the artifact upsert reads is always
		// sent, nil when absent so Neo4j leaves the property unset (#6782).
		row["start_line"] = nil
		if sl := sourcecypher.PayloadInt(artifact, "start_line"); sl > 0 {
			row["start_line"] = sl
		}
		row["end_line"] = nil
		if el := sourcecypher.PayloadInt(artifact, "end_line"); el > 0 {
			row["end_line"] = el
		}
		sourcecypher.SetOptionalRowString(row, artifact, "commit_sha")
		// GitHub Actions @ref pin signal (issue #5372). The reducer
		// (resolvedRelationshipEvidenceArtifacts) is the sole place
		// ref_value/ref_pinned are computed, scoped there to
		// GITHUB_ACTIONS_* evidence kinds; this builder only carries the
		// widens the scope. Both are nil together when the artifact carries
		// no ref_value (local ./ workflow, docker action, or a
		// non-GitHub-Actions evidence kind).
		row["ref_value"] = nil
		row["ref_pinned"] = nil
		if refValue := sourcecypher.PayloadString(artifact, "ref_value"); refValue != "" {
			row["ref_value"] = refValue
			row["ref_pinned"] = sourcecypher.PayloadBool(artifact, "ref_pinned")
		}
		rows = append(rows, row)
	}
	return rows
}

func repoEvidenceArtifactID(resolvedID string, evidenceKind string, path string, matchedValue string, identitySuffix ...string) string {
	identity := append([]string{resolvedID, evidenceKind, path, matchedValue}, identitySuffix...)
	hash := sha1.Sum([]byte(strings.Join(identity, "\x00"))) // #nosec G401 -- non-cryptographic stable evidence artifact ID, not a security primitive
	return "evidence-artifact:" + hex.EncodeToString(hash[:8])
}

func annotateEdgeStatementSummaries(domain string, cypher string, stmts []sourcecypher.Statement) {
	for index := range stmts {
		rowCount, _ := sourcecypher.StatementRowsCount(stmts[index])
		summary := edgeStatementSummary(domain, cypher, rowCount)
		if summary == "" {
			continue
		}
		if stmts[index].Parameters == nil {
			stmts[index].Parameters = make(map[string]any)
		}
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = summary
	}
}

func edgeStatementSummary(domain string, cypher string, rowCount int) string {
	switch domain {
	case "code_calls":
		relationship := codecall.RelationshipSummary(cypher)
		source := edgeEndpointSummary(cypher, "source")
		target := edgeEndpointSummary(cypher, "target")
		return fmt.Sprintf(
			"domain=code_calls relationship=%s source=%s target=%s rows=%d",
			relationship,
			source,
			target,
			rowCount,
		)
	case "inheritance_edges":
		relationship := inheritanceRelationshipSummary(cypher)
		child := edgeEndpointSummary(cypher, "child")
		parent := edgeEndpointSummary(cypher, "parent")
		return fmt.Sprintf(
			"domain=inheritance_edges relationship=%s child=%s parent=%s rows=%d",
			relationship,
			child,
			parent,
			rowCount,
		)
	default:
		return ""
	}
}

func inheritanceRelationshipSummary(cypher string) string {
	switch {
	case strings.Contains(cypher, "rel:OVERRIDES"):
		return "OVERRIDES"
	case strings.Contains(cypher, "rel:ALIASES"):
		return "ALIASES"
	case strings.Contains(cypher, "rel:IMPLEMENTS"):
		return "IMPLEMENTS"
	default:
		return "INHERITS"
	}
}

func edgeEndpointSummary(cypher string, endpoint string) string {
	marker := "MATCH (" + endpoint + ":"
	start := strings.Index(cypher, marker)
	if start < 0 {
		return "unknown"
	}
	start += len(marker)
	remainder := cypher[start:]
	end := strings.Index(remainder, " ")
	if end < 0 {
		end = strings.Index(remainder, "{")
	}
	if end < 0 {
		return "unknown"
	}
	return remainder[:end]
}
