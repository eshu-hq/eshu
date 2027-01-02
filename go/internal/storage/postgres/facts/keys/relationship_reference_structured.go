// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import "reflect"

// RelationshipReferenceFluxGitNonEmpty mirrors the SQL jsonb_typeof array
// plus non-empty length guard: only a non-empty array counts, never the
// empty array the parser serializes into every YAML file.
func RelationshipReferenceFluxGitNonEmpty(payload map[string]any) bool {
	return relationshipReferenceParsedBucketNonEmpty(payload, "flux_git_repositories")
}

// RelationshipReferenceSaltGitfsNonEmpty mirrors the SQL jsonb_typeof array
// plus non-empty length guard for parsed_file_data.salt_gitfs_remotes.
// Structured Salt extraction covers YAML-admitted Salt configs (*.yaml /
// *.yml). Non-YAML master.d/*.conf and extensionless master files remain
// raw_text in eshu-parser and never populate this bucket. The YAML parser
// serializes an empty salt_gitfs_remotes: [] into every YAML file, so only a
// non-empty array counts.
func RelationshipReferenceSaltGitfsNonEmpty(payload map[string]any) bool {
	return relationshipReferenceParsedBucketNonEmpty(payload, "salt_gitfs_remotes")
}

// RelationshipReferenceCrossplanePackagesNonEmpty reports whether
// parsed_file_data.crossplane_packages is a non-empty array. The YAML parser
// serializes an empty crossplane_packages: [] into every YAML file, so only a
// non-empty array counts.
func RelationshipReferenceCrossplanePackagesNonEmpty(payload map[string]any) bool {
	return relationshipReferenceParsedBucketNonEmpty(payload, "crossplane_packages")
}

// RelationshipReferenceCloudFormationNonEmpty reports whether any structured
// CloudFormation bucket that deferred discovery consumes is a non-empty array:
// resources (TemplateURL), cross-stack imports/exports, or outputs.
func RelationshipReferenceCloudFormationNonEmpty(payload map[string]any) bool {
	return relationshipReferenceParsedBucketNonEmpty(payload, "cloudformation_resources") ||
		relationshipReferenceParsedBucketNonEmpty(payload, "cloudformation_cross_stack_imports") ||
		relationshipReferenceParsedBucketNonEmpty(payload, "cloudformation_cross_stack_exports") ||
		relationshipReferenceParsedBucketNonEmpty(payload, "cloudformation_outputs")
}

func relationshipReferenceParsedBucketNonEmpty(payload map[string]any, bucket string) bool {
	parsed, ok := payload["parsed_file_data"].(map[string]any)
	if !ok {
		return false
	}
	raw, ok := parsed[bucket]
	if !ok || raw == nil {
		return false
	}
	switch items := raw.(type) {
	case []any:
		return len(items) > 0
	case []map[string]any:
		return len(items) > 0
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
