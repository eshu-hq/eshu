// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCodeScanningAlertWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"repository_id":"repository_id-v",
		"rule_id":"rule_id-v",
		"provider":"provider-v",
		"provider_repository_id":"provider_repository_id-v",
		"repository_name":"repository_name-v",
		"provider_alert_id":"provider_alert_id-v",
		"provider_alert_number":7,
		"provider_state":"provider_state-v",
		"rule_name":"rule_name-v",
		"rule_severity":"rule_severity-v",
		"severity":"severity-v",
		"cwes":["cwes-v"],
		"tool_name":"tool_name-v",
		"tool_version":"tool_version-v",
		"file_path":"file_path-v",
		"start_line":16,
		"end_line":17,
		"start_column":18,
		"end_column":19,
		"ref":"ref-v",
		"commit_sha":"commit_sha-v",
		"category":"category-v",
		"dismissed_reason":"dismissed_reason-v",
		"source_url":"source_url-v",
		"created_at":"created_at-v",
		"updated_at":"updated_at-v",
		"dismissed_at":"dismissed_at-v",
		"fixed_at":"fixed_at-v",
		"source_freshness":"source_freshness-v",
		"collection_coverage_state":"collection_coverage_state-v",
		"collection_truncated":true,
		"collection_pages_fetched":20,
		"collection_state_filter":"collection_state_filter-v",
		"collection_incomplete_reasons":["collection_incomplete_reasons-v"],
		"correlation_anchors":["correlation_anchors-v"],
		"collector_instance_id":"collector_instance_id-v"}`,
		CodeScanningAlert{
			RepositoryID:                "repository_id-v",
			RuleID:                      "rule_id-v",
			Provider:                    new("provider-v"),
			ProviderRepositoryID:        new("provider_repository_id-v"),
			RepositoryName:              new("repository_name-v"),
			ProviderAlertID:             new("provider_alert_id-v"),
			ProviderAlertNumber:         new(int64(7)),
			ProviderState:               new("provider_state-v"),
			RuleName:                    new("rule_name-v"),
			RuleSeverity:                new("rule_severity-v"),
			Severity:                    new("severity-v"),
			CWEs:                        []string{"cwes-v"},
			ToolName:                    new("tool_name-v"),
			ToolVersion:                 new("tool_version-v"),
			FilePath:                    new("file_path-v"),
			StartLine:                   new(int64(16)),
			EndLine:                     new(int64(17)),
			StartColumn:                 new(int64(18)),
			EndColumn:                   new(int64(19)),
			Ref:                         new("ref-v"),
			CommitSHA:                   new("commit_sha-v"),
			Category:                    new("category-v"),
			DismissedReason:             new("dismissed_reason-v"),
			SourceURL:                   new("source_url-v"),
			CreatedAt:                   new("created_at-v"),
			UpdatedAt:                   new("updated_at-v"),
			DismissedAt:                 new("dismissed_at-v"),
			FixedAt:                     new("fixed_at-v"),
			SourceFreshness:             new("source_freshness-v"),
			CollectionCoverageState:     new("collection_coverage_state-v"),
			CollectionTruncated:         new(true),
			CollectionPagesFetched:      new(int64(20)),
			CollectionStateFilter:       new("collection_state_filter-v"),
			CollectionIncompleteReasons: []string{"collection_incomplete_reasons-v"},
			CorrelationAnchors:          []string{"correlation_anchors-v"},
			CollectorInstanceID:         new("collector_instance_id-v"),
		})
	assertEncodes(t, CodeScanningAlert{}, `{"repository_id":"","rule_id":""}`)
}

func TestSecretScanningAlertWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"repository_id":"repository_id-v",
		"secret_type":"secret_type-v",
		"provider":"provider-v",
		"provider_repository_id":"provider_repository_id-v",
		"repository_name":"repository_name-v",
		"provider_alert_id":"provider_alert_id-v",
		"provider_alert_number":7,
		"provider_state":"provider_state-v",
		"secret_type_display_name":"secret_type_display_name-v",
		"validity":"validity-v",
		"resolution":"resolution-v",
		"push_protection_bypassed":true,
		"publicly_leaked":true,
		"multi_repo":true,
		"location_type":"location_type-v",
		"commit_sha":"commit_sha-v",
		"file_path":"file_path-v",
		"start_line":18,
		"end_line":19,
		"start_column":20,
		"end_column":21,
		"source_url":"source_url-v",
		"created_at":"created_at-v",
		"updated_at":"updated_at-v",
		"resolved_at":"resolved_at-v",
		"source_freshness":"source_freshness-v",
		"collection_coverage_state":"collection_coverage_state-v",
		"collection_truncated":true,
		"collection_pages_fetched":22,
		"collection_state_filter":"collection_state_filter-v",
		"collection_incomplete_reasons":["collection_incomplete_reasons-v"],
		"correlation_anchors":["correlation_anchors-v"],
		"collector_instance_id":"collector_instance_id-v"}`,
		SecretScanningAlert{
			RepositoryID:                "repository_id-v",
			SecretType:                  "secret_type-v",
			Provider:                    new("provider-v"),
			ProviderRepositoryID:        new("provider_repository_id-v"),
			RepositoryName:              new("repository_name-v"),
			ProviderAlertID:             new("provider_alert_id-v"),
			ProviderAlertNumber:         new(int64(7)),
			ProviderState:               new("provider_state-v"),
			SecretTypeDisplayName:       new("secret_type_display_name-v"),
			Validity:                    new("validity-v"),
			Resolution:                  new("resolution-v"),
			PushProtectionBypassed:      new(true),
			PubliclyLeaked:              new(true),
			MultiRepo:                   new(true),
			LocationType:                new("location_type-v"),
			CommitSHA:                   new("commit_sha-v"),
			FilePath:                    new("file_path-v"),
			StartLine:                   new(int64(18)),
			EndLine:                     new(int64(19)),
			StartColumn:                 new(int64(20)),
			EndColumn:                   new(int64(21)),
			SourceURL:                   new("source_url-v"),
			CreatedAt:                   new("created_at-v"),
			UpdatedAt:                   new("updated_at-v"),
			ResolvedAt:                  new("resolved_at-v"),
			SourceFreshness:             new("source_freshness-v"),
			CollectionCoverageState:     new("collection_coverage_state-v"),
			CollectionTruncated:         new(true),
			CollectionPagesFetched:      new(int64(22)),
			CollectionStateFilter:       new("collection_state_filter-v"),
			CollectionIncompleteReasons: []string{"collection_incomplete_reasons-v"},
			CorrelationAnchors:          []string{"correlation_anchors-v"},
			CollectorInstanceID:         new("collector_instance_id-v"),
		})
	assertEncodes(t, SecretScanningAlert{}, `{"repository_id":"","secret_type":""}`)
}

func TestKnownSecretValidities(t *testing.T) {
	t.Parallel()

	want := []string{"active", "inactive", "unknown"}
	if !reflect.DeepEqual(KnownSecretValidities, want) {
		t.Fatalf("KnownSecretValidities = %v, want %v", KnownSecretValidities, want)
	}
}

func TestKnownSecretResolutions(t *testing.T) {
	t.Parallel()

	want := []string{"false_positive", "wont_fix", "revoked", "used_in_tests", "pattern_deleted", "pattern_edited"}
	if !reflect.DeepEqual(KnownSecretResolutions, want) {
		t.Fatalf("KnownSecretResolutions = %v, want %v", KnownSecretResolutions, want)
	}
}

// TestSecretScanningAlertHasNoRawSecretField pins the security invariant that
// the contract is metadata only. The key set is closed: any new field fails
// here until a reviewer confirms it cannot carry the secret or quote it. Every
// field must also be a scalar or a string list, so no nested object or open map
// can hide a value.
func TestSecretScanningAlertHasNoRawSecretField(t *testing.T) {
	t.Parallel()

	reviewed := map[string]bool{}
	for _, key := range []string{
		"repository_id",
		"secret_type",
		"provider",
		"provider_repository_id",
		"repository_name",
		"provider_alert_id",
		"provider_alert_number",
		"provider_state",
		"secret_type_display_name",
		"validity",
		"resolution",
		"push_protection_bypassed",
		"publicly_leaked",
		"multi_repo",
		"location_type",
		"commit_sha",
		"file_path",
		"start_line",
		"end_line",
		"start_column",
		"end_column",
		"source_url",
		"created_at",
		"updated_at",
		"resolved_at",
		"source_freshness",
		"collection_coverage_state",
		"collection_truncated",
		"collection_pages_fetched",
		"collection_state_filter",
		"collection_incomplete_reasons",
		"correlation_anchors",
		"collector_instance_id",
	} {
		reviewed[key] = true
	}
	allowedTypes := map[reflect.Type]bool{
		reflect.TypeFor[string]():   true,
		reflect.TypeFor[*string]():  true,
		reflect.TypeFor[*int64]():   true,
		reflect.TypeFor[*bool]():    true,
		reflect.TypeFor[[]string](): true,
	}
	forbidden := []string{"secret", "secret_value", "raw_secret", "match", "snippet", "token", "resolution_comment"}

	seen := 0
	for field := range reflect.TypeFor[SecretScanningAlert]().Fields() {
		seen++
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !reviewed[key] {
			t.Errorf("field %s has unreviewed JSON key %q", field.Name, key)
		}
		if slices.Contains(forbidden, key) {
			t.Errorf("field %s uses forbidden raw-secret key %q", field.Name, key)
		}
		if !allowedTypes[field.Type] {
			t.Errorf("field %s has type %s, which could carry nested content", field.Name, field.Type)
		}
	}
	if seen != len(reviewed) {
		t.Errorf("struct has %d fields, reviewed list has %d", seen, len(reviewed))
	}
}

// assertWireShape decodes wire into T, requires every field to land on the
// struct field want names, and requires want to encode back to exactly wire.
func assertWireShape[T any](t *testing.T, wire string, want T) {
	t.Helper()
	var got T
	if err := json.Unmarshal([]byte(wire), &got); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %#v, want %#v", got, want)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var gotWire, wantWire map[string]any
	if err := json.Unmarshal(encoded, &gotWire); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	if err := json.Unmarshal([]byte(wire), &wantWire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(gotWire, wantWire) {
		t.Fatalf("encoded = %s, want %s", encoded, wire)
	}
}

// assertEncodes requires value to encode to exactly want, which pins the
// omitempty behavior of its optional fields.
func assertEncodes(t *testing.T, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal = %s, want %s", got, want)
	}
}
