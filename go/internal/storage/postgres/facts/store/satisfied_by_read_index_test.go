// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"regexp"
	"strings"
	"testing"
)

// crossplaneXRDIndexName is the partial index migration 280 adds (#10005).
const crossplaneXRDIndexName = "fact_records_crossplane_xrd_entity_idx"

// sqlWhitespace collapses runs of whitespace for text comparisons.
var sqlWhitespace = regexp.MustCompile(`\s+`)

// sqlLineComment matches a -- comment through end of line.
var sqlLineComment = regexp.MustCompile(`--[^\n]*`)

func normalizeSQL(text string) string {
	return strings.TrimSpace(sqlWhitespace.ReplaceAllString(sqlLineComment.ReplaceAllString(text, ""), " "))
}

// TestCrossplaneCompositionReaderShapeRidesTheKeysetIndex pins the
// composition reader's shape to what the existing scope-generation
// indexes serve (#13461): scope-anchored
// at $1, pruned to the fact_records_code leaf by domain_family, and in
// (scope_id, generation_id, observed_at, fact_id) keyset order, on the
// active text and its derived delta-base text alike. It also pins the
// #12922 outcome for this reader: no selective payload-partial composition
// index exists in the static corpus or in any bootstrap definition, so the
// banned index cannot silently return through a path the sqlguard
// migration scan does not cover.
func TestCrossplaneCompositionReaderShapeRidesTheKeysetIndex(t *testing.T) {
	t.Parallel()

	base, err := deriveDeltaOverlayBaseQuery(listActiveCrossplaneCompositionCandidateFactsQuery, crossplaneCompositionDeltaOverlayScopeParam)
	if err != nil {
		t.Fatal(err)
	}
	for name, reader := range map[string]string{"active": listActiveCrossplaneCompositionCandidateFactsQuery, "base": base} {
		normalized := normalizeSQL(reader)
		for _, term := range []string{
			"fact.scope_id = $1",
			"fact.domain_family = 'code'",
			"fact.fact_kind = 'content_entity'",
			"fact.source_system = 'git'",
			"fact.is_tombstone = FALSE",
			"ORDER BY fact.observed_at ASC, fact.fact_id ASC",
		} {
			if !strings.Contains(normalized, term) {
				t.Fatalf("%s reader lacks keyset-shape term %q:\n%s", name, term, normalized)
			}
		}
	}
	if containsSQLForTest(factRecordSchemaSourceForTest, "fact_records_crossplane_composition_entity_idx") {
		t.Fatal("factRecordSchemaSourceForTest carries the #12922-banned composition payload index")
	}
	for _, def := range BootstrapDefinitions() {
		if containsSQLForTest(def.SQL, "fact_records_crossplane_composition_entity_idx") {
			t.Fatalf("bootstrap definition %s carries the #12922-banned composition payload index", def.Name)
		}
	}
}
