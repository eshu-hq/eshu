// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"strings"
	"testing"
)

func TestDocumentationReadIndexContractRejectsEveryMissingKey(t *testing.T) {
	t.Parallel()

	findingsDDL := indexStatementForTest(
		t,
		documentationFactRecordReadIndexesSQL,
		"fact_records_documentation_findings_read_idx",
	)
	for _, term := range documentationFindingReadIndexOrderedTermsForTest() {
		term := term
		t.Run(term, func(t *testing.T) {
			t.Parallel()
			normalized := strings.ToLower(findingsDDL)
			mutated := strings.Replace(normalized, term, "'removed_index_term'", 1)
			if mutated == normalized {
				t.Fatalf("test fixture does not contain ordered term %q", term)
			}
			if err := validateDocumentationFindingReadIndexForTest(mutated); err == nil {
				t.Fatalf("index contract accepted definition without %q", term)
			}
		})
	}
}

func TestDocumentationFilterIndexContractRejectsEveryMissingKey(t *testing.T) {
	t.Parallel()

	filterDDL := indexStatementForTest(
		t,
		documentationFactRecordReadIndexesSQL,
		"fact_records_documentation_findings_filter_idx",
	)
	for _, term := range documentationFindingFilterIndexOrderedTermsForTest() {
		term := term
		t.Run(term, func(t *testing.T) {
			t.Parallel()
			normalized := strings.ToLower(filterDDL)
			mutated := strings.Replace(normalized, term, "'removed_index_term'", 1)
			if mutated == normalized {
				t.Fatalf("test fixture does not contain ordered term %q", term)
			}
			if err := validateDocumentationFindingFilterIndexForTest(mutated); err == nil {
				t.Fatalf("filter index contract accepted definition without %q", term)
			}
		})
	}
}

func containsNormalizedSQLForTest(sqlText string, fragment string) bool {
	return strings.Contains(
		strings.Join(strings.Fields(sqlText), " "),
		strings.Join(strings.Fields(fragment), " "),
	)
}

func documentationFindingACLIndexPredicatesForTest() []string {
	return []string{
		"viewer_can_read_source",
		"source_acl_evaluated",
		"permission_decision",
	}
}

func documentationFindingReadIndexOrderedTermsForTest() []string {
	return []string{
		"observed_at desc",
		"fact_id desc",
	}
}

func documentationFindingFilterIndexOrderedTermsForTest() []string {
	return []string{
		"'finding_type'",
		"'source_id'",
		"'document_id'",
		"'status'",
		"'truth_level'",
		"'freshness_state'",
		"observed_at desc",
		"fact_id desc",
	}
}

func validateDocumentationFindingAggregateVisibleIndexForTest(definition string) error {
	if err := validateDocumentationFindingFilterIndexForTest(definition); err != nil {
		return err
	}
	normalized := strings.ToLower(strings.Join(strings.Fields(definition), " "))
	for _, predicate := range []string{
		"viewer_can_read_source",
		"source_acl_evaluated",
		"permission_decision",
	} {
		if !strings.Contains(normalized, predicate) {
			return fmt.Errorf("missing aggregate ACL predicate %q", predicate)
		}
	}
	return nil
}

func validateDocumentationFindingReadIndexForTest(definition string) error {
	return validateDocumentationFindingIndexTermsForTest(
		definition,
		documentationFindingReadIndexOrderedTermsForTest(),
	)
}

func validateDocumentationFindingFilterIndexForTest(definition string) error {
	return validateDocumentationFindingIndexTermsForTest(
		definition,
		documentationFindingFilterIndexOrderedTermsForTest(),
	)
}

func validateDocumentationFindingIndexTermsForTest(definition string, terms []string) error {
	normalized := strings.ToLower(strings.Join(strings.Fields(definition), " "))
	previous := -1
	for _, term := range terms {
		position := strings.Index(normalized, term)
		if position < 0 {
			return fmt.Errorf("missing ordered term %q", term)
		}
		if position <= previous {
			return fmt.Errorf("ordered term %q appears out of order", term)
		}
		previous = position
	}
	for _, predicate := range []string{
		"fact_kind = 'documentation_finding'",
		"is_tombstone = false",
	} {
		if !strings.Contains(normalized, predicate) {
			return fmt.Errorf("missing partial-index predicate %q", predicate)
		}
	}
	return nil
}

func documentationFindingReadIndexShapeForTest(definition string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(definition), " "))
	start := strings.Index(normalized, " on fact_records ")
	if start < 0 {
		return normalized
	}
	shape := strings.TrimSuffix(normalized[start:], ";")
	return strings.NewReplacer(
		"( ", "(",
		" )", ")",
		", ", ",",
	).Replace(shape)
}

func indexStatementForTest(t *testing.T, ddl string, indexName string) string {
	t.Helper()
	start := strings.Index(ddl, indexName)
	if start < 0 {
		t.Fatalf("index %q is missing from final schema", indexName)
	}
	end := strings.Index(ddl[start:], ";")
	if end < 0 {
		t.Fatalf("index %q statement is not terminated", indexName)
	}
	return ddl[start : start+end]
}

func definitionByPathForTest(definitions []Definition, path string) (Definition, bool) {
	for _, definition := range definitions {
		if definition.Path == path {
			return definition, true
		}
	}
	return Definition{}, false
}
