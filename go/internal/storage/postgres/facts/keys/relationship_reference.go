// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	scopestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope"
)

const relationshipReferenceCandidateKeyBatchSize = 500

const columnsPerRelationshipReferenceCandidateKeyRow = 21

// ColumnsPerRelationshipReferenceCandidateKeyRow is the batch INSERT column count.
const ColumnsPerRelationshipReferenceCandidateKeyRow = columnsPerRelationshipReferenceCandidateKeyRow

// RelationshipReferenceCandidateKeysVersion is the sidecar row contract (#10875, #12019, #12533).
// v2 carries the full um_* scanner; v3 adds deduplicated exact reference_tokens TEXT[]
// extracted from decoded payload values so keyed Query B avoids trigram false positives.
// salt_gitfs_nonempty, crossplane_packages_nonempty, and
// cloudformation_nonempty are additive columns with DEFAULT FALSE. During the
// bounded merge window when eshu-collector-git rolls out eshu-parser v0.5.0
// ahead of core admission, pre-existing sidecar rows stay FALSE even if the
// fact payload already carries the matching structured bucket. This writer
// sets the flags on the next source repository generation commit, so the
// version stays 3. A bump would invalidate the v3 token GIN
// (WHERE keys_version >= 3) and the keys_version < 3 cutover.
const RelationshipReferenceCandidateKeysVersion = 3

// RelationshipReferenceCandidateKeyRow is one row written to relationship_reference_candidate_keys.
type RelationshipReferenceCandidateKeyRow struct {
	FactID                     string
	ScopeID                    string
	GenerationID               string
	SourceRepoID               string
	ReferenceKey               string
	ReferenceTokens            []string
	KeysVersion                int
	FactKind                   string
	ArtifactTypeNorm           string
	PathNorm                   string
	ContentArgoCDKind          bool
	ContentSaltGitfs           bool
	FluxGitNonEmpty            bool
	SaltGitfsNonEmpty          bool
	CrossplanePackagesNonEmpty bool
	CloudFormationNonEmpty     bool
	UMKindApplication          bool
	UMArtifactArgoCD           bool
	UMArgoCDApplications       bool
	UMArgoCDApplicationsets    bool
	UMFluxGitRepositories      bool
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
		FactID:                     envelope.FactID,
		ScopeID:                    envelope.ScopeID,
		GenerationID:               envelope.GenerationID,
		SourceRepoID:               RelationshipReferenceSourceRepoID(envelope),
		ReferenceKey:               relationships.CatalogReferenceTokenStream(string(payloadJSON)),
		ReferenceTokens:            refTokens,
		KeysVersion:                RelationshipReferenceCandidateKeysVersion,
		FactKind:                   envelope.FactKind,
		ArtifactTypeNorm:           strings.ToLower(RelationshipReferencePayloadText(payload, "artifact_type")),
		PathNorm:                   strings.ToLower(RelationshipReferencePathText(payload)),
		ContentArgoCDKind:          strings.Contains(strings.ToLower(content), "kind: application"),
		ContentSaltGitfs:           RelationshipReferenceSaltGitfsMatch(content),
		FluxGitNonEmpty:            RelationshipReferenceFluxGitNonEmpty(payload),
		SaltGitfsNonEmpty:          RelationshipReferenceSaltGitfsNonEmpty(payload),
		CrossplanePackagesNonEmpty: RelationshipReferenceCrossplanePackagesNonEmpty(payload),
		CloudFormationNonEmpty:     RelationshipReferenceCloudFormationNonEmpty(payload),
		UMKindApplication:          false,
		UMArtifactArgoCD:           false,
		UMArgoCDApplications:       false,
		UMArgoCDApplicationsets:    false,
		UMFluxGitRepositories:      false,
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

// RelationshipReferenceCrossplanePackagesNonEmpty reports whether
// parsed_file_data.crossplane_packages is a non-empty array.
func RelationshipReferenceCrossplanePackagesNonEmpty(payload map[string]any) bool {
	parsed, ok := payload["parsed_file_data"].(map[string]any)
	if !ok {
		return false
	}
	raw, ok := parsed["crossplane_packages"]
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

// RelationshipReferenceCloudFormationNonEmpty reports whether any structured
// CloudFormation bucket deferred discovery consumes is a non-empty array.
func RelationshipReferenceCloudFormationNonEmpty(payload map[string]any) bool {
	parsed, ok := payload["parsed_file_data"].(map[string]any)
	if !ok {
		return false
	}
	for _, bucket := range []string{
		"cloudformation_resources",
		"cloudformation_cross_stack_imports",
		"cloudformation_cross_stack_exports",
		"cloudformation_outputs",
	} {
		raw, ok := parsed[bucket]
		if !ok || raw == nil {
			continue
		}
		switch items := raw.(type) {
		case []any:
			if len(items) > 0 {
				return true
			}
		case []map[string]any:
			if len(items) > 0 {
				return true
			}
		default:
			rv := reflect.ValueOf(raw)
			if rv.Kind() == reflect.Slice && rv.Len() > 0 {
				return true
			}
		}
	}
	return false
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
