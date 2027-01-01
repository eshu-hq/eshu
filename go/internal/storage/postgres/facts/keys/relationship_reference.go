// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	scopestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope"
)

const relationshipReferenceCandidateKeyBatchSize = 500

const columnsPerRelationshipReferenceCandidateKeyRow = 19

// ColumnsPerRelationshipReferenceCandidateKeyRow is the batch INSERT column count.
const ColumnsPerRelationshipReferenceCandidateKeyRow = columnsPerRelationshipReferenceCandidateKeyRow

// RelationshipReferenceCandidateKeysVersion is the sidecar row contract (#10875, #12019, #12533).
// v2 carries the full um_* scanner; v3 adds deduplicated exact reference_tokens TEXT[]
// extracted from decoded payload values so keyed Query B avoids trigram false positives.
// salt_gitfs_nonempty is an additive column with DEFAULT FALSE. During the
// bounded merge window when eshu-collector-git rolls out eshu-parser v0.5.0
// ahead of core admission, pre-existing sidecar rows stay FALSE even if the
// fact payload already carries parsed_file_data.salt_gitfs_remotes. This
// writer sets the flag on the next source repository generation commit, so
// the version stays 3. A bump would invalidate the v3 token GIN
// (WHERE keys_version >= 3) and the keys_version < 3 cutover.
const RelationshipReferenceCandidateKeysVersion = 3

// RelationshipReferenceCandidateKeyRow is one row written to relationship_reference_candidate_keys.
type RelationshipReferenceCandidateKeyRow struct {
	FactID                  string
	ScopeID                 string
	GenerationID            string
	SourceRepoID            string
	ReferenceKey            string
	ReferenceTokens         []string
	KeysVersion             int
	FactKind                string
	ArtifactTypeNorm        string
	PathNorm                string
	ContentArgoCDKind       bool
	ContentSaltGitfs        bool
	FluxGitNonEmpty         bool
	SaltGitfsNonEmpty       bool
	UMKindApplication       bool
	UMArtifactArgoCD        bool
	UMArgoCDApplications    bool
	UMArgoCDApplicationsets bool
	UMFluxGitRepositories   bool
}

// RelationshipReferenceCandidateKeyRows derives key rows for eligible envelopes, skipping errors.
func RelationshipReferenceCandidateKeyRows(envelopes []facts.Envelope) []RelationshipReferenceCandidateKeyRow {
	if len(envelopes) == 0 {
		return nil
	}

	rows := make([]RelationshipReferenceCandidateKeyRow, 0, len(envelopes))
	for _, envelope := range envelopes {
		row, ok, err := DeriveRelationshipReferenceCandidateKeyRow(envelope)
		if err != nil || !ok {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

// DeriveRelationshipReferenceCandidateKeyRow derives one version-3 sidecar
// row from a single fact envelope. It reports ok=false for tombstones and
// ineligible kinds (no row, legacy behavior), and returns the MarshalPayload
// error instead of silently skipping: the fact insert marshals the same
// payload, so an accepted envelope cannot fail here, and a failure must
// surface rather than leave the fact without its key row (#10861 D2).
//
// Every stored value derives from the envelope alone: the payload map, the
// fact kind, and the scope-derived source repo id. Catalog aliases, repo_id
// values, and the unconditional marker list stay query-time inputs, so a
// catalog change never needs a rebuild.
func DeriveRelationshipReferenceCandidateKeyRow(envelope facts.Envelope) (RelationshipReferenceCandidateKeyRow, bool, error) {
	if envelope.IsTombstone || !RelationshipReferenceFactKind(envelope.FactKind) {
		return RelationshipReferenceCandidateKeyRow{}, false, nil
	}
	payloadJSON, err := payloadstore.MarshalPayload(envelope.Payload)
	if err != nil {
		return RelationshipReferenceCandidateKeyRow{}, false, fmt.Errorf("marshal relationship reference payload for fact %s: %w", envelope.FactID, err)
	}
	refTokens, err := relationships.CatalogReferenceTokensFromJSON(payloadJSON)
	if err != nil {
		return RelationshipReferenceCandidateKeyRow{}, false, fmt.Errorf("extract relationship reference tokens for fact %s: %w", envelope.FactID, err)
	}
	payload := envelope.Payload
	content := RelationshipReferenceContentText(payload)
	row := RelationshipReferenceCandidateKeyRow{
		FactID:                  envelope.FactID,
		ScopeID:                 envelope.ScopeID,
		GenerationID:            envelope.GenerationID,
		SourceRepoID:            RelationshipReferenceSourceRepoID(envelope),
		ReferenceKey:            relationships.CatalogReferenceTokenStream(string(payloadJSON)),
		ReferenceTokens:         refTokens,
		KeysVersion:             RelationshipReferenceCandidateKeysVersion,
		FactKind:                envelope.FactKind,
		ArtifactTypeNorm:        strings.ToLower(RelationshipReferencePayloadText(payload, "artifact_type")),
		PathNorm:                strings.ToLower(RelationshipReferencePathText(payload)),
		ContentArgoCDKind:       strings.Contains(strings.ToLower(content), "kind: application"),
		ContentSaltGitfs:        RelationshipReferenceSaltGitfsMatch(content),
		FluxGitNonEmpty:         RelationshipReferenceFluxGitNonEmpty(payload),
		SaltGitfsNonEmpty:       RelationshipReferenceSaltGitfsNonEmpty(payload),
		UMKindApplication:       false,
		UMArtifactArgoCD:        false,
		UMArgoCDApplications:    false,
		UMArgoCDApplicationsets: false,
		UMFluxGitRepositories:   false,
	}
	scanRelationshipReferenceMarkers(payload, &row)
	return row, true, nil
}

// RelationshipReferenceContentText mirrors the SQL COALESCE over the content
// columns: the first present non-null content/content_body value. A
// non-string value is never content the SQL marker arms could match (they
// read ->> text, which renders scalars without the marker quotes), so only
// strings qualify.
func RelationshipReferenceContentText(payload map[string]any) string {
	for _, key := range []string{"content", "content_body"} {
		if value, ok := payload[key].(string); ok {
			return value
		}
	}
	return ""
}

// RelationshipReferencePayloadText mirrors payload->> for one key: missing
// or null is empty, strings pass through, and other scalars render as the
// SQL text extraction would.
func RelationshipReferencePayloadText(payload map[string]any, key string) string {
	value, ok := payload[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// RelationshipReferencePathText mirrors the DeferredRelationshipFamilyPathSQL
// COALESCE order: the first present non-null of relative_path,
// content_path, file_path, path.
func RelationshipReferencePathText(payload map[string]any) string {
	for _, key := range []string{"relative_path", "content_path", "file_path", "path"} {
		if _, ok := payload[key]; !ok {
			continue
		}
		if payload[key] == nil {
			continue
		}
		return RelationshipReferencePayloadText(payload, key)
	}
	return ""
}

// relationshipReferenceSaltGitfsLine matches a line-anchored 'gitfs_remotes:'
// entry: the Go form of the SQL conjunction (content LIKE
// '%gitfs_remotes:%' AND content ~ E'(^|\n)gitfs_remotes[[:space:]]*:').
// The Contains check is the LIKE arm, the anchored regex the ~ arm; a space
// before the colon passes the regex but fails LIKE, so the conjunction is
// false there exactly as in SQL.
var relationshipReferenceSaltGitfsLine = regexp.MustCompile(`(?m)^gitfs_remotes[[:space:]]*:`)

// RelationshipReferenceSaltGitfsMatch checks the gitfs_remotes predicate.
func RelationshipReferenceSaltGitfsMatch(content string) bool {
	return strings.Contains(content, "gitfs_remotes:") &&
		relationshipReferenceSaltGitfsLine.MatchString(content)
}

// RelationshipReferenceFluxGitNonEmpty mirrors the SQL jsonb_typeof array
// plus non-empty length guard: only a non-empty array counts, never the
// empty array the parser serializes into every YAML file.
func RelationshipReferenceFluxGitNonEmpty(payload map[string]any) bool {
	parsed, ok := payload["parsed_file_data"].(map[string]any)
	if !ok {
		return false
	}
	raw, ok := parsed["flux_git_repositories"]
	if !ok || raw == nil {
		return false
	}
	switch repos := raw.(type) {
	case []any:
		return len(repos) > 0
	case []map[string]any:
		return len(repos) > 0
	default:
		rv := reflect.ValueOf(raw)
		return rv.Kind() == reflect.Slice && rv.Len() > 0
	}
}

// RelationshipReferenceSaltGitfsNonEmpty mirrors the SQL jsonb_typeof array
// plus non-empty length guard for parsed_file_data.salt_gitfs_remotes.
// Structured Salt extraction covers YAML-admitted Salt configs (*.yaml /
// *.yml). Non-YAML master.d/*.conf and extensionless master files remain
// raw_text in eshu-parser and never populate this bucket. The YAML parser
// serializes an empty salt_gitfs_remotes: [] into every YAML file, so only a
// non-empty array counts.
func RelationshipReferenceSaltGitfsNonEmpty(payload map[string]any) bool {
	parsed, ok := payload["parsed_file_data"].(map[string]any)
	if !ok {
		return false
	}
	raw, ok := parsed["salt_gitfs_remotes"]
	if !ok || raw == nil {
		return false
	}
	switch repos := raw.(type) {
	case []any:
		return len(repos) > 0
	case []map[string]any:
		return len(repos) > 0
	default:
		rv := reflect.ValueOf(raw)
		return rv.Kind() == reflect.Slice && rv.Len() > 0
	}
}

func isNonEmptyObjectSlice(value any) bool {
	if value == nil {
		return false
	}
	switch items := value.(type) {
	case []any:
		if len(items) == 0 {
			return false
		}
		switch items[0].(type) {
		case map[string]any, map[string]string:
			return true
		default:
			rv := reflect.ValueOf(items[0])
			for rv.IsValid() && (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface) {
				rv = rv.Elem()
			}
			return rv.IsValid() && (rv.Kind() == reflect.Map || rv.Kind() == reflect.Struct)
		}
	case []map[string]any:
		return len(items) > 0
	case []map[string]string:
		return len(items) > 0
	default:
		rv := reflect.ValueOf(value)
		if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) || rv.Len() == 0 {
			return false
		}
		first := rv.Index(0)
		for first.IsValid() && (first.Kind() == reflect.Pointer || first.Kind() == reflect.Interface) {
			first = first.Elem()
		}
		return first.IsValid() && (first.Kind() == reflect.Map || first.Kind() == reflect.Struct)
	}
}

// scanRelationshipReferenceMarkers walks the fact's own payload once and
// sets the five unconditional-marker bits to the semantic equivalent of the
// jsonb-print substrings the $1 LIKE arm matches: any string value or map key
// containing `kind: application`, and the key-shaped equivalent of the
// quote-bearing markers (a case-insensitive artifact_type key with value
// 'argocd', a non-empty object-first array under the bucket keys). A string
// that only quotes a quote-bearing marker is not a match, because jsonb text
// escapes those quotes. Handles both JSONB-decoded shapes
// ([]any, map[string]any) and in-memory typed shapes ([]string,
// map[string]string, []map[string]any) so live ingest writes match
// lower(payload::text) LIKE ANY(...) prior to JSONB round-trip.
func scanRelationshipReferenceMarkers(payload map[string]any, row *RelationshipReferenceCandidateKeyRow) {
	// Only the quote-free marker is a text match. jsonb text escapes the
	// quotes inside a string value or key, so the four quote-bearing markers
	// (`"artifact_type": "argocd"` and the three `"<bucket>": [{` shapes) can
	// only match through the real key and shape, which walkValue handles. A
	// string that merely quotes that text must not set the bit (#13722).
	checkString := func(s string) {
		if strings.Contains(strings.ToLower(s), "kind: application") {
			row.UMKindApplication = true
		}
	}
	walkValue := func(key string, value any) {
		switch key {
		case "artifact_type":
			if text, ok := value.(string); ok && strings.ToLower(text) == "argocd" {
				row.UMArtifactArgoCD = true
			}
		case "argocd_applications", "argocd_applicationsets", "flux_git_repositories":
			if isNonEmptyObjectSlice(value) {
				switch key {
				case "argocd_applications":
					row.UMArgoCDApplications = true
				case "argocd_applicationsets":
					row.UMArgoCDApplicationsets = true
				default:
					row.UMFluxGitRepositories = true
				}
			}
		}
	}
	var walk func(value any)
	walk = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, item := range typed {
				checkString(key)
				walkValue(strings.ToLower(key), item)
				walk(item)
			}
		case map[string]string:
			for key, item := range typed {
				checkString(key)
				walkValue(strings.ToLower(key), item)
				checkString(item)
			}
		case []any:
			for _, item := range typed {
				walk(item)
			}
		case []string:
			for _, item := range typed {
				checkString(item)
			}
		case []map[string]any:
			for _, item := range typed {
				walk(item)
			}
		case []map[string]string:
			for _, item := range typed {
				walk(item)
			}
		case string:
			checkString(typed)
		case json.RawMessage:
			var decoded any
			if err := json.Unmarshal(typed, &decoded); err == nil {
				walk(decoded)
			} else {
				checkString(string(typed))
			}
		}
	}
	walk(payload)
}

// RelationshipReferenceFactKind reports whether factKind carries relationship reference keys.
func RelationshipReferenceFactKind(factKind string) bool {
	switch factKind {
	case "content", "file", cloud.GCPCloudRelationshipFactKind:
		return true
	default:
		return false
	}
}

// RelationshipReferenceSourceRepoID resolves the lowercased source repo ID for envelope.
func RelationshipReferenceSourceRepoID(envelope facts.Envelope) string {
	if repoID, _ := envelope.Payload["repo_id"].(string); strings.TrimSpace(repoID) != "" {
		return strings.ToLower(strings.TrimSpace(repoID))
	}
	return strings.ToLower(strings.TrimSpace(scopestore.RepoIDFromScopeID(envelope.ScopeID)))
}

// RefreshRelationshipReferenceCandidateKeys replaces the batch's sidecar rows.
func RefreshRelationshipReferenceCandidateKeys(
	ctx context.Context,
	database db.ExecQueryer,
	envelopes []facts.Envelope,
) error {
	if database == nil || len(envelopes) == 0 {
		return nil
	}

	factIDs := AcceptedFactIDs(envelopes)
	if len(factIDs) == 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, deleteRelationshipReferenceCandidateKeysSQL, array.StringArray(factIDs)); err != nil {
		return fmt.Errorf("delete relationship reference candidate keys: %w", err)
	}

	rows, err := RelationshipReferenceCandidateKeyRowsStrict(envelopes)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	for start := 0; start < len(rows); start += relationshipReferenceCandidateKeyBatchSize {
		end := start + relationshipReferenceCandidateKeyBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		if err := insertRelationshipReferenceCandidateKeyBatch(ctx, database, rows[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// RelationshipReferenceCandidateKeyRowsStrict derives every eligible row and
// propagates the first marshal failure.
func RelationshipReferenceCandidateKeyRowsStrict(envelopes []facts.Envelope) ([]RelationshipReferenceCandidateKeyRow, error) {
	if len(envelopes) == 0 {
		return nil, nil
	}
	rows := make([]RelationshipReferenceCandidateKeyRow, 0, len(envelopes))
	for _, envelope := range envelopes {
		row, ok, err := DeriveRelationshipReferenceCandidateKeyRow(envelope)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func insertRelationshipReferenceCandidateKeyBatch(
	ctx context.Context,
	database db.ExecQueryer,
	rows []RelationshipReferenceCandidateKeyRow,
) error {
	if len(rows) == 0 {
		return nil
	}
	args := make([]any, 0, len(rows)*columnsPerRelationshipReferenceCandidateKeyRow)
	var values strings.Builder
	for i, row := range rows {
		if i > 0 {
			values.WriteString(", ")
		}
		offset := i * columnsPerRelationshipReferenceCandidateKeyRow
		fmt.Fprintf(
			&values,
			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
			offset+1, offset+2, offset+3, offset+4, offset+5, offset+6, offset+7, offset+8, offset+9,
			offset+10, offset+11, offset+12, offset+13, offset+14, offset+15, offset+16, offset+17, offset+18, offset+19,
		)
		args = append(args,
			row.FactID, row.ScopeID, row.GenerationID, row.SourceRepoID, row.ReferenceKey,
			row.KeysVersion, row.FactKind, row.ArtifactTypeNorm, row.PathNorm,
			row.ContentArgoCDKind, row.ContentSaltGitfs, row.FluxGitNonEmpty,
			row.SaltGitfsNonEmpty,
			row.UMKindApplication, row.UMArtifactArgoCD, row.UMArgoCDApplications,
			row.UMArgoCDApplicationsets, row.UMFluxGitRepositories, array.StringArray(row.ReferenceTokens),
		)
	}
	if _, err := database.ExecContext(ctx, insertRelationshipReferenceCandidateKeyPrefix+values.String()+insertRelationshipReferenceCandidateKeySuffix, args...); err != nil {
		return fmt.Errorf("insert relationship reference candidate key batch (%d rows): %w", len(rows), err)
	}
	return nil
}

// AcceptedFactIDs returns deduplicated non-blank fact IDs from envelopes.
func AcceptedFactIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	seen := make(map[string]struct{}, len(envelopes))
	for _, envelope := range envelopes {
		if strings.TrimSpace(envelope.FactID) == "" {
			continue
		}
		if _, ok := seen[envelope.FactID]; ok {
			continue
		}
		seen[envelope.FactID] = struct{}{}
		ids = append(ids, envelope.FactID)
	}
	return ids
}

const deleteRelationshipReferenceCandidateKeysSQL = `
DELETE FROM relationship_reference_candidate_keys
WHERE fact_id = ANY($1::text[])
`

const insertRelationshipReferenceCandidateKeyPrefix = `
INSERT INTO relationship_reference_candidate_keys (
    fact_id, scope_id, generation_id, source_repo_id, reference_key,
    keys_version, fact_kind, artifact_type_norm, path_norm,
    content_argocd_kind, content_salt_gitfs, flux_git_nonempty,
    salt_gitfs_nonempty,
    um_kind_application, um_artifact_argocd, um_argocd_applications,
    um_argocd_applicationsets, um_flux_git_repositories, reference_tokens
) VALUES `

const insertRelationshipReferenceCandidateKeySuffix = `
ON CONFLICT (fact_id) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id,
    source_repo_id = EXCLUDED.source_repo_id,
    reference_key = EXCLUDED.reference_key,
    keys_version = EXCLUDED.keys_version,
    fact_kind = EXCLUDED.fact_kind,
    artifact_type_norm = EXCLUDED.artifact_type_norm,
    path_norm = EXCLUDED.path_norm,
    content_argocd_kind = EXCLUDED.content_argocd_kind,
    content_salt_gitfs = EXCLUDED.content_salt_gitfs,
    flux_git_nonempty = EXCLUDED.flux_git_nonempty,
    salt_gitfs_nonempty = EXCLUDED.salt_gitfs_nonempty,
    um_kind_application = EXCLUDED.um_kind_application,
    um_artifact_argocd = EXCLUDED.um_artifact_argocd,
    um_argocd_applications = EXCLUDED.um_argocd_applications,
    um_argocd_applicationsets = EXCLUDED.um_argocd_applicationsets,
    um_flux_git_repositories = EXCLUDED.um_flux_git_repositories,
    reference_tokens = EXCLUDED.reference_tokens
`
