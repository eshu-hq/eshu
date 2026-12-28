// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestCodeCallExactCandidateNamesDartReceiverFallback is the edge-case table for the
// Dart candidate branch in ExactCandidateNames: every qualified Dart
// full_name produces [qualified, bare-trailing-name] in that order,
// regardless of how codeCallDartQualifiedClassReceiver classifies the
// receiver segment (class vs. instance-variable vs. keyword vs. multi-segment
// vs. unrecognized) — Dart fails open and always appends the bare fallback.
func TestCodeCallExactCandidateNamesDartReceiverFallback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		fullName string
		want     []string
	}{
		{
			name:     "lowercase instance receiver",
			fullName: "repository.create",
			want:     []string{"repository.create", "create"},
		},
		{
			name:     "uppercase class/named-constructor receiver",
			fullName: "Point.origin",
			want:     []string{"Point.origin", "origin"},
		},
		{
			name:     "leading underscore, lowercase receiver after strip",
			fullName: "_repository.save",
			want:     []string{"_repository.save", "save"},
		},
		{
			name:     "leading underscore, uppercase receiver after strip",
			fullName: "_PrivateCache.instance",
			want:     []string{"_PrivateCache.instance", "instance"},
		},
		{
			name:     "keyword receiver",
			fullName: "super.dispose",
			want:     []string{"super.dispose", "dispose"},
		},
		{
			name:     "multi-segment receiver",
			fullName: "a.b.c",
			want:     []string{"a.b.c", "c"},
		},
		{
			name:     "no-alpha unrecognized receiver fails open",
			fullName: "_.create",
			want:     []string{"_.create", "create"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			call := map[string]any{
				"name":      TrailingName(tt.fullName),
				"full_name": tt.fullName,
			}
			got := ExactCandidateNames(call, "dart")
			if len(got) != len(tt.want) {
				t.Fatalf("ExactCandidateNames(%q) = %#v, want %#v", tt.fullName, got, tt.want)
			}
			for i, name := range tt.want {
				if got[i] != name {
					t.Fatalf("ExactCandidateNames(%q)[%d] = %q, want %q (full: %#v)", tt.fullName, i, got[i], name, got)
				}
			}
		})
	}
}

// TestCodeCallDartQualifiedClassReceiver documents and pins the
// classification ExactCandidateNames' doc comment relies on: an
// UpperCamelCase qualifier (after stripping a leading "_" or "$") is a
// class/static/named-constructor reference; everything else (lowercase,
// keyword, multi-segment, or unrecognized) is treated as an instance-variable
// receiver. The candidate list itself does not branch on this — see
// TestCodeCallExactCandidateNamesDartReceiverFallback — but the classifier must
// still be independently correct.
func TestCodeCallDartQualifiedClassReceiver(t *testing.T) {
	t.Parallel()

	tests := []struct {
		fullName string
		want     bool
	}{
		{"repository.create", false},
		{"Point.origin", true},
		{"_repository.save", false},
		{"_PrivateCache.instance", true},
		{"super.dispose", false},
		{"this.dispose", false},
		{"a.b.c", false},
		{"_.create", false},
		{"create", false},
	}

	for _, tt := range tests {
		if got := codeCallDartQualifiedClassReceiver(tt.fullName); got != tt.want {
			t.Fatalf("codeCallDartQualifiedClassReceiver(%q) = %v, want %v", tt.fullName, got, tt.want)
		}
	}
}

func TestCodeCallFunctionIndexCandidateNamesPHPClassMethodOmitsBareName(t *testing.T) {
	t.Parallel()

	phpMethod := map[string]any{
		"name":          "is_numeric",
		"class_context": "CI_Form_validation",
	}
	gotMethod := codeCallFunctionIndexCandidateNames(phpMethod, true)
	for _, cand := range gotMethod {
		if cand == "is_numeric" {
			t.Fatalf("PHP class method candidate names %v must omit bare name is_numeric", gotMethod)
		}
	}
	foundQualified := false
	for _, cand := range gotMethod {
		if cand == "CI_Form_validation.is_numeric" {
			foundQualified = true
		}
	}
	if !foundQualified {
		t.Fatalf("PHP class method candidate names %v missing CI_Form_validation.is_numeric", gotMethod)
	}

	phpFunc := map[string]any{
		"name": "custom_php_helper",
	}
	gotFunc := codeCallFunctionIndexCandidateNames(phpFunc, false)
	if len(gotFunc) != 1 || gotFunc[0] != "custom_php_helper" {
		t.Fatalf("standalone PHP function candidate names = %v, want [custom_php_helper]", gotFunc)
	}
}

func TestBuildEntityIndexPHPClassMethodAndNonPHPClassMethod(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-shared-php",
				"relative_path": "FormValidation.php",
				"parsed_file_data": map[string]any{
					"path": "/repo/FormValidation.php",
					"functions": []any{
						map[string]any{
							"uid":           "entity:php-method",
							"name":          "is_numeric",
							"full_name":     "is_numeric",
							"class_context": "CI_Form_validation",
							"line_number":   4,
							"end_line":      6,
							"lang":          "php",
						},
						map[string]any{
							"uid":           "entity:php-method-qualified",
							"name":          "check_val",
							"full_name":     "CI_Form_validation::check_val",
							"class_context": "CI_Form_validation",
							"line_number":   8,
							"end_line":      10,
							"lang":          "php",
						},
						map[string]any{
							"uid":         "entity:php-standalone",
							"name":        "custom_php_helper",
							"full_name":   "custom_php_helper",
							"line_number": 12,
							"end_line":    14,
							"lang":        "php",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-shared-php",
				"relative_path": "worker.rb",
				"parsed_file_data": map[string]any{
					"path": "/repo/worker.rb",
					"functions": []any{
						map[string]any{
							"uid":           "entity:rb-method",
							"name":          "run_task",
							"full_name":     "run_task",
							"class_context": "Worker",
							"line_number":   2,
							"end_line":      4,
							"lang":          "ruby",
						},
					},
				},
			},
		},
	}

	index := BuildEntityIndex(envelopes)
	if !index.EntityHasClassContext("entity:php-method") {
		t.Fatal("EntityHasClassContext(php-method) = false, want true")
	}
	if index.EntityHasClassContext("entity:php-standalone") {
		t.Fatal("EntityHasClassContext(php-standalone) = true, want false")
	}
	if !index.EntityHasClassContext("entity:rb-method") {
		t.Fatal("EntityHasClassContext(rb-method) = false, want true")
	}
	if got := index.UniqueNameByRepo("repo-shared-php", "is_numeric"); got != "" {
		t.Fatalf("UniqueNameByRepo(is_numeric) = %q, want empty", got)
	}
	if got := index.UniqueNameByRepo("repo-shared-php", "CI_Form_validation.is_numeric"); got != "entity:php-method" {
		t.Fatalf("UniqueNameByRepo(CI_Form_validation.is_numeric) = %q, want entity:php-method", got)
	}
	if got := index.UniqueNameByRepo("repo-shared-php", "CI_Form_validation::check_val"); got != "entity:php-method-qualified" {
		t.Fatalf("UniqueNameByRepo(CI_Form_validation::check_val) = %q, want entity:php-method-qualified", got)
	}
	if got := index.UniqueNameByRepo("repo-shared-php", "custom_php_helper"); got != "entity:php-standalone" {
		t.Fatalf("UniqueNameByRepo(custom_php_helper) = %q, want entity:php-standalone", got)
	}
	if got := index.UniqueNameByRepo("repo-shared-php", "run_task"); got != "entity:rb-method" {
		t.Fatalf("UniqueNameByRepo(run_task) = %q, want entity:rb-method", got)
	}
}
