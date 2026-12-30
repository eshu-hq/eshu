// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"path"
	"sort"
	"strings"

	documentationv1 "github.com/eshu-hq/eshu-sdk/factschema/documentation/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

type documentationDeltaScope struct {
	documentIDs []string
	sectionUIDs []string
	hasDelta    bool
}

// documentationMaterializationFactKinds is the single source for the kind set
// loadDocumentationMaterializationFacts requests; the bench corpus guard in
// factload_materialization_bench_test.go reads the same slice.
var documentationMaterializationFactKinds = []string{
	factload.FactKindRepository,
	docs.DocumentFactKind,
	docs.EntityMentionFactKind,
	docs.LinkFactKind,
}

func loadDocumentationMaterializationFacts(
	ctx context.Context,
	loader factload.FactLoader,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return factload.LoadFactsForKinds(
		ctx,
		loader,
		scopeID,
		generationID,
		documentationMaterializationFactKinds,
	)
}

// buildDocumentationDeltaScope keeps its pre-typing signature (no quarantine
// slice, no error) because it is the entry point
// documentation_edge_materialization_test.go exercises directly; it
// delegates to buildDocumentationDeltaScopeWithQuarantine and discards the
// quarantine/error results, mirroring ExtractDocumentationEdgeRows's
// identical delegation pattern.
//
// TEST-ONLY SHIM — no production caller (this identifier is unexported and
// used only by TestBuildDocumentationDeltaScopeIgnoresExternalDocumentPathMetadata).
// The reducer intent path (DocumentationEdgeMaterializationHandler.Handle)
// calls buildDocumentationDeltaScopeWithQuarantine directly so it can
// propagate a fatal decode error and record quarantines. Do NOT wire this
// into a production path: it drops the error, so a fatal decode failure (an
// unsupported schema major, escalated by factdecode.PartitionDecodeFailures) would
// surface as a silently empty delta scope. A production consumer MUST call
// the WithQuarantine variant and handle its error.
func buildDocumentationDeltaScope(envelopes []facts.Envelope, scopeID string) documentationDeltaScope {
	scope, _, _ := buildDocumentationDeltaScopeWithQuarantine(envelopes, scopeID)
	return scope
}

// buildDocumentationDeltaScopeWithQuarantine is the typed-decode counterpart
// of buildDocumentationDeltaScope (Contract System v1 Wave 4e): it decodes
// each documentation_document envelope through the sdk/go/factschema seam
// (schemadecode.DecodeDocumentationDocument) instead of raw payloadcore.SemanticPayloadString map
// lookups. A document fact missing its required document_id field is
// quarantined per-fact via factdecode.PartitionDecodeFailures rather than the
// pre-typing behavior of silently excluding it from delta tracking via the
// `if documentID == "" { continue }` check (a missing key and a
// present-but-empty key were indistinguishable, and neither produced any
// operator signal). An unsupported schema major is classified input_invalid
// by the contracts module (decodeLatestMajor), but factdecode.PartitionDecodeFailures
// escalates the ErrUnsupportedSchemaMajor sentinel to a FATAL error, so
// version skew fails the whole intent for durable triage rather than being
// quarantined per-fact and silently skipped.
func buildDocumentationDeltaScopeWithQuarantine(
	envelopes []facts.Envelope,
	scopeID string,
) (documentationDeltaScope, []factdecode.QuarantinedFact, error) {
	scope := documentationDeltaScope{}
	var quarantined []factdecode.QuarantinedFact
	changedPathsByRepoID := make(map[string]map[string]struct{})
	deletedPathsByRepoID := make(map[string]map[string]struct{})
	changedCandidateDocumentIDs := make(map[string]struct{})
	changedDocumentIDs := make(map[string]struct{})
	seenDocumentIDs := make(map[string]struct{})

	addDocumentID := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seenDocumentIDs[value]; ok {
			return
		}
		seenDocumentIDs[value] = struct{}{}
		scope.documentIDs = append(scope.documentIDs, value)
	}

	for _, env := range envelopes {
		if env.FactKind != factload.FactKindRepository || !payloadcore.DeltaPayloadBool(env.Payload, "delta_generation") {
			continue
		}
		repositoryID := payloadcore.SemanticPayloadString(env.Payload, "repo_id")
		if repositoryID == "" {
			repositoryID = payloadcore.SemanticPayloadString(env.Payload, "graph_id")
		}
		if repositoryID == "" {
			continue
		}
		scope.hasDelta = true
		for _, relativePath := range documentationDeltaRelativePaths(env.Payload, "delta_relative_paths") {
			cleaned := cleanDocumentationDeltaRelativePath(relativePath)
			if cleaned == "" {
				continue
			}
			addDocumentationDeltaPath(changedPathsByRepoID, repositoryID, cleaned)
			changedCandidateDocumentIDs[documentationGitDocumentID(repositoryID, cleaned)] = struct{}{}
		}
		for _, relativePath := range documentationDeltaRelativePaths(env.Payload, "delta_deleted_relative_paths") {
			cleaned := cleanDocumentationDeltaRelativePath(relativePath)
			if cleaned == "" {
				continue
			}
			addDocumentationDeltaPath(deletedPathsByRepoID, repositoryID, cleaned)
			addDocumentID(documentationGitDocumentID(repositoryID, cleaned))
		}
	}
	if !scope.hasDelta {
		return documentationDeltaScope{}, nil, nil
	}

	for _, env := range envelopes {
		if env.FactKind != docs.DocumentFactKind || env.IsTombstone {
			continue
		}
		document, err := schemadecode.DecodeDocumentationDocument(env)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return documentationDeltaScope{}, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		// Trim document_id exactly where the pre-typing raw path did:
		// payloadcore.SemanticPayloadString returned strings.TrimSpace(str)
		// (the shared-payload-delta stanza of compat_decode.go), so a
		// surrounding-whitespace document_id was trimmed before the empty
		// check and before it flowed into the changedDocumentIDs map keys and
		// the documentationGitDocumentIDPrefix HasPrefix comparisons below.
		// Preserving the trim keeps delta-scope selection byte-identical to
		// pre-typing.
		documentID := strings.TrimSpace(document.DocumentID)
		if documentID == "" {
			continue
		}
		relativePath := documentSourceMetadataString(document, "path")
		if relativePath == "" {
			continue
		}
		repositoryID := documentSourceMetadataString(document, "repo_id")
		if repositoryID != "" {
			if documentationDeltaPathMatches(changedPathsByRepoID[repositoryID], relativePath) &&
				strings.HasPrefix(documentID, documentationGitDocumentIDPrefix(repositoryID)) {
				changedDocumentIDs[documentID] = struct{}{}
				addDocumentID(documentID)
			}
			continue
		}
		for candidateRepoID, paths := range changedPathsByRepoID {
			if !strings.HasPrefix(documentID, documentationGitDocumentIDPrefix(candidateRepoID)) {
				continue
			}
			if documentationDeltaPathMatches(paths, relativePath) {
				changedDocumentIDs[documentID] = struct{}{}
				addDocumentID(documentID)
			}
		}
		for candidateRepoID, paths := range deletedPathsByRepoID {
			if !strings.HasPrefix(documentID, documentationGitDocumentIDPrefix(candidateRepoID)) {
				continue
			}
			if documentationDeltaPathMatches(paths, relativePath) {
				addDocumentID(documentID)
			}
		}
	}

	for documentID := range changedCandidateDocumentIDs {
		if _, ok := changedDocumentIDs[documentID]; !ok {
			changedDocumentIDs[documentID] = struct{}{}
		}
		addDocumentID(documentID)
	}

	sort.Strings(scope.documentIDs)
	sort.Strings(scope.sectionUIDs)
	return scope, quarantined, nil
}

// documentSourceMetadataString reads a key out of a decoded
// documentationv1.Document's optional SourceMetadata map, returning "" for a
// nil map or an absent key. It mirrors the pre-typing sourceMetadataString
// helper's behavior over the raw payload map, now reading the typed
// map[string]string field instead of a map[string]any/map[string]string
// type-switch.
func documentSourceMetadataString(document documentationv1.Document, key string) string {
	if document.SourceMetadata == nil {
		return ""
	}
	return strings.TrimSpace(document.SourceMetadata[key])
}

func documentationDeltaRelativePaths(payload map[string]any, key string) []string {
	seen := make(map[string]struct{})
	var paths []string
	for _, relativePath := range payloadcore.SemanticPayloadStringSlice(payload, key) {
		if _, ok := seen[relativePath]; ok {
			continue
		}
		seen[relativePath] = struct{}{}
		paths = append(paths, relativePath)
	}
	return paths
}

func addDocumentationDeltaPath(pathsByRepoID map[string]map[string]struct{}, repositoryID string, relativePath string) {
	seen := pathsByRepoID[repositoryID]
	if seen == nil {
		seen = make(map[string]struct{})
		pathsByRepoID[repositoryID] = seen
	}
	seen[relativePath] = struct{}{}
}

func cleanDocumentationDeltaRelativePath(relativePath string) string {
	relativePath = strings.TrimSpace(relativePath)
	if relativePath == "" {
		return ""
	}
	cleaned := path.Clean(relativePath)
	if cleaned == "" || cleaned == "." || cleaned == ".." ||
		path.IsAbs(cleaned) || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func documentationDeltaPathMatches(paths map[string]struct{}, relativePath string) bool {
	cleaned := cleanDocumentationDeltaRelativePath(relativePath)
	if cleaned == "" {
		return false
	}
	_, ok := paths[cleaned]
	return ok
}

func documentationGitDocumentID(repositoryID string, relativePath string) string {
	return documentationGitDocumentIDPrefix(repositoryID) + relativePath
}

func documentationGitDocumentIDPrefix(repositoryID string) string {
	return "doc:git:" + repositoryID + ":"
}

func buildDocumentationRetractRows(
	scopeIDs []string,
	deltaScope documentationDeltaScope,
) []sharedintent.Row {
	if len(scopeIDs) == 0 {
		return nil
	}
	if deltaScope.hasDelta {
		return buildDocumentationDeltaRetractRows(scopeIDs, deltaScope.documentIDs, deltaScope.sectionUIDs)
	}
	return buildDocumentationScopeRetractRows(scopeIDs)
}

// buildDocumentationScopeRetractRows builds one whole-scope DOCUMENTS and
// DOCUMENTS_REPO retract row per non-blank scope id. Repository retirement
// reuses it over the tombstone scopes (G3), and so does every non-delta
// documentation refresh. That shared use is why it retracts edges only: a
// DocumentationDocument node delete here would also delete live documents and
// their DOCUMENTED_IN bridge on each full refresh. Retired-scope
// DocumentationDocument and WorkItem nodes go through the retirement-only G5s
// cascade (storage/cypher BuildRetirementScopeNodeRetractStatements).
func buildDocumentationScopeRetractRows(scopeIDs []string) []sharedintent.Row {
	rows := make([]sharedintent.Row, 0, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		scopeID = strings.TrimSpace(scopeID)
		if scopeID == "" {
			continue
		}
		rows = append(rows, sharedintent.Row{
			ScopeID:      scopeID,
			RepositoryID: scopeID,
			Payload:      map[string]any{"scope_id": scopeID},
		})
	}
	return rows
}

func buildDocumentationDeltaRetractRows(
	scopeIDs []string,
	documentIDs []string,
	sectionUIDs []string,
) []sharedintent.Row {
	rows := make([]sharedintent.Row, 0, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		scopeID = strings.TrimSpace(scopeID)
		if scopeID == "" {
			continue
		}
		rows = append(rows, sharedintent.Row{
			ScopeID:      scopeID,
			RepositoryID: scopeID,
			Payload: map[string]any{
				"scope_id":          scopeID,
				"delta_projection":  true,
				"document_ids":      append([]string(nil), documentIDs...),
				"section_uids":      append([]string(nil), sectionUIDs...),
				"scope_granularity": "document_section",
			},
		})
	}
	return rows
}
