// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestExtractCodeCallRowsDoesNotResolveUnqualifiedPHPBuiltinToClassMethod(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	validatorPath := filepath.Join(repoRoot, "system/libraries/Form_validation.php")
	controllerPath := filepath.Join(repoRoot, "application/controllers/Invoice.php")
	helperPath := filepath.Join(repoRoot, "application/helpers/number_helper.php")

	envelopes := []facts.Envelope{
		{
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repo-php-ci",
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-php-ci",
				"relative_path": "system/libraries/Form_validation.php",
				"parsed_file_data": map[string]any{
					"path": validatorPath,
					"functions": []any{
						map[string]any{
							"name":          "is_numeric",
							"class_context": "CI_Form_validation",
							"line_number":   10,
							"end_line":      15,
							"lang":          "php",
							"uid":           "content-entity:php-ci-form-is-numeric",
						},
						map[string]any{
							"name":          "validate",
							"class_context": "CI_Form_validation",
							"line_number":   17,
							"end_line":      22,
							"lang":          "php",
							"uid":           "content-entity:php-ci-form-validate",
						},
					},
					"function_calls": []any{
						// Same-file unqualified builtin is_numeric($val) inside CI_Form_validation.
						map[string]any{
							"name":        "is_numeric",
							"full_name":   "is_numeric",
							"line_number": 19,
							"lang":        "php",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-php-ci",
				"relative_path": "application/helpers/number_helper.php",
				"parsed_file_data": map[string]any{
					"path": helperPath,
					"functions": []any{
						map[string]any{
							"name":        "format_amount",
							"line_number": 3,
							"end_line":    6,
							"lang":        "php",
							"uid":         "content-entity:php-helper-format-amount",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-php-ci",
				"relative_path": "application/controllers/Invoice.php",
				"parsed_file_data": map[string]any{
					"path": controllerPath,
					"functions": []any{
						map[string]any{
							"name":          "create",
							"class_context": "Invoice",
							"line_number":   5,
							"end_line":      15,
							"lang":          "php",
							"uid":           "content-entity:php-invoice-create",
						},
					},
					"function_calls": []any{
						// Cross-file unqualified builtin is_numeric($total): must NOT bind to CI_Form_validation::is_numeric.
						map[string]any{
							"name":        "is_numeric",
							"full_name":   "is_numeric",
							"line_number": 7,
							"lang":        "php",
						},
						// Positive: unqualified standalone PHP function DOES still resolve.
						map[string]any{
							"name":        "format_amount",
							"full_name":   "format_amount",
							"line_number": 9,
							"lang":        "php",
						},
						// Positive: qualified receiver method call DOES still resolve.
						map[string]any{
							"name":              "is_numeric",
							"full_name":         "$validator.is_numeric",
							"inferred_obj_type": "CI_Form_validation",
							"line_number":       11,
							"lang":              "php",
						},
					},
				},
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2 (format_amount + qualified CI_Form_validation::is_numeric); got rows=%#v", len(rows), rows)
	}

	var sawHelper, sawQualifiedMethod bool
	for _, row := range rows {
		callerID, _ := row["caller_entity_id"].(string)
		calleeID, _ := row["callee_entity_id"].(string)
		refLine, _ := row["ref_line"].(int)
		if callerID == "content-entity:php-ci-form-validate" {
			t.Fatalf("unexpected same-file unqualified builtin edge: %#v", row)
		}
		if callerID == "content-entity:php-invoice-create" && refLine == 7 {
			t.Fatalf("unexpected cross-file unqualified builtin edge to class method: %#v", row)
		}
		if callerID == "content-entity:php-invoice-create" && calleeID == "content-entity:php-helper-format-amount" && refLine == 9 {
			sawHelper = true
		}
		if callerID == "content-entity:php-invoice-create" && calleeID == "content-entity:php-ci-form-is-numeric" && refLine == 11 {
			sawQualifiedMethod = true
		}
	}
	if !sawHelper {
		t.Fatalf("missing expected standalone PHP function edge to format_amount; rows=%#v", rows)
	}
	if !sawQualifiedMethod {
		t.Fatalf("missing expected qualified PHP method edge to CI_Form_validation::is_numeric; rows=%#v", rows)
	}
}

func TestExtractCodeCallRowsPHPClassMethodDoesNotShadowStandaloneFunction(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	envelopes := []facts.Envelope{
		{
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repo-php-shadow"},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-php-shadow",
				"relative_path": "lib/Config.php",
				"parsed_file_data": map[string]any{
					"path": filepath.Join(repoRoot, "lib/Config.php"),
					"functions": []any{
						map[string]any{
							"name":          "parse_flag",
							"class_context": "Config",
							"line_number":   4,
							"end_line":      6,
							"lang":          "php",
							"uid":           "content-entity:php-config-parse-flag",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-php-shadow",
				"relative_path": "lib/helpers.php",
				"parsed_file_data": map[string]any{
					"path": filepath.Join(repoRoot, "lib/helpers.php"),
					"functions": []any{
						map[string]any{
							"name":        "parse_flag",
							"line_number": 2,
							"end_line":    4,
							"lang":        "php",
							"uid":         "content-entity:php-standalone-parse-flag",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-php-shadow",
				"relative_path": "app/run.php",
				"parsed_file_data": map[string]any{
					"path": filepath.Join(repoRoot, "app/run.php"),
					"functions": []any{
						map[string]any{
							"name":        "run",
							"line_number": 2,
							"end_line":    6,
							"lang":        "php",
							"uid":         "content-entity:php-run",
						},
					},
					"function_calls": []any{
						map[string]any{
							"name":        "parse_flag",
							"full_name":   "parse_flag",
							"line_number": 4,
							"lang":        "php",
						},
					},
				},
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1; rows=%#v", len(rows), rows)
	}
	if got, want := rows[0]["callee_entity_id"], "content-entity:php-standalone-parse-flag"; got != want {
		t.Fatalf("callee_entity_id = %#v, want %#v", got, want)
	}
}

func TestExtractCodeCallRowsPHPBlocksCrossLanguageClassMethodWhileNonPHPResolves(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	envelopes := []facts.Envelope{
		{
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repo-poly-guard"},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-poly-guard",
				"relative_path": "lib/worker.rb",
				"parsed_file_data": map[string]any{
					"path": filepath.Join(repoRoot, "lib/worker.rb"),
					"functions": []any{
						map[string]any{
							"name":          "is_numeric",
							"class_context": "RubyValidator",
							"line_number":   2,
							"end_line":      4,
							"lang":          "ruby",
							"uid":           "content-entity:rb-is-numeric",
						},
						map[string]any{
							"name":          "run_task",
							"class_context": "Worker",
							"line_number":   6,
							"end_line":      8,
							"lang":          "ruby",
							"uid":           "content-entity:rb-run-task",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-poly-guard",
				"relative_path": "app/check.php",
				"parsed_file_data": map[string]any{
					"path": filepath.Join(repoRoot, "app/check.php"),
					"functions": []any{
						map[string]any{
							"name":        "check_php",
							"line_number": 2,
							"end_line":    5,
							"lang":        "php",
							"uid":         "content-entity:php-check",
						},
					},
					"function_calls": []any{
						map[string]any{
							"name":        "is_numeric",
							"full_name":   "is_numeric",
							"line_number": 3,
							"lang":        "php",
						},
					},
				},
			},
		},
		{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-poly-guard",
				"relative_path": "app/main.rb",
				"parsed_file_data": map[string]any{
					"path": filepath.Join(repoRoot, "app/main.rb"),
					"functions": []any{
						map[string]any{
							"name":        "main_rb",
							"line_number": 2,
							"end_line":    5,
							"lang":        "ruby",
							"uid":         "content-entity:rb-main",
						},
					},
					"function_calls": []any{
						map[string]any{
							"name":        "run_task",
							"full_name":   "run_task",
							"line_number": 3,
							"lang":        "ruby",
						},
					},
				},
			},
		},
	}

	_, rows := ExtractRows(envelopes)
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (ruby resolves, php blocked); rows=%#v", len(rows), rows)
	}
	if got, want := rows[0]["caller_entity_id"], "content-entity:rb-main"; got != want {
		t.Fatalf("caller_entity_id = %#v, want %#v", got, want)
	}
	if got, want := rows[0]["callee_entity_id"], "content-entity:rb-run-task"; got != want {
		t.Fatalf("callee_entity_id = %#v, want %#v", got, want)
	}
}
