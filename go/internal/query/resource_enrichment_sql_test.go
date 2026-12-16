// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"regexp"
	"strings"
	"testing"
)

// cloudResourceEnrichmentCTEBody returns the text of one named CTE: from its
// "name AS (" header up to the next CTE header or the final UNION ALL body.
func cloudResourceEnrichmentCTEBody(t *testing.T, query, name string) string {
	t.Helper()
	start := strings.Index(query, name+" AS (")
	if start < 0 {
		t.Fatalf("query has no CTE %s:\n%s", name, query)
	}
	rest := query[start+len(name):]
	end := len(rest)
	for _, next := range []string{
		"identity_facts AS (", "drift_multi_facts AS (", "source_facts AS (", "target_arns AS (",
		"identity_raw_facts AS (", "state_matches AS (", "drift_aws_facts AS (", "\nSELECT * FROM identity_facts",
	} {
		if i := strings.Index(rest, next); i >= 0 && i < end {
			end = i
		}
	}
	return rest[:end]
}

// TestBuildCloudResourceEnrichmentFactsQueryDrivesKeyedFactsFirst pins the
// #12489 enrichment shape: every page-keyed fact CTE selects its candidate
// facts by the indexed key inside an OFFSET 0 fence BEFORE joining the active
// scope generation, so the cost follows the page size instead of every
// active fact of that kind across every scope. The active-generation,
// tombstone, and caller-grant predicates still apply to the fenced rows.
func TestBuildCloudResourceEnrichmentFactsQueryDrivesKeyedFactsFirst(t *testing.T) {
	t.Parallel()

	for _, scoped := range []bool{false, true} {
		var repos, scopes []string
		if scoped {
			repos, scopes = []string{"repository:allowed"}, []string{"scope:allowed"}
		}
		query, args := buildCloudResourceEnrichmentFactsQuery(
			[]string{"uid-1"}, []string{"src-1"}, []string{"arn:aws:ec2:r:1:instance/i-1"}, !scoped, repos, scopes,
		)
		// Bind order: uids, then the grant arrays when scoped, then source
		// fact ids, then ARNs.
		srcArg, arnArg := "$2", "$3"
		if scoped {
			srcArg, arnArg = "$4", "$5"
		}
		if got, want := len(args), map[bool]int{false: 3, true: 5}[scoped]; got != want {
			t.Fatalf("scoped=%v args=%d, want %d", scoped, got, want)
		}
		for _, tc := range []struct {
			cte       string
			keySource string
			keys      []string
		}{
			{"identity_facts", "(SELECT DISTINCT unnest($1::text[]) AS key) AS page_key", []string{"keyed.fact_kind = 'reducer_cloud_resource_identity'", "keyed.payload->>'cloud_resource_uid' = page_key.key"}},
			{"drift_multi_facts", "(SELECT DISTINCT unnest($1::text[]) AS key) AS page_key", []string{"keyed.fact_kind = 'reducer_multi_cloud_runtime_drift_finding'", "keyed.payload->>'cloud_resource_uid' = page_key.key"}},
			{"source_facts", "(SELECT DISTINCT unnest(" + srcArg + "::text[]) AS key) AS page_key", []string{"keyed.fact_kind IN ('aws_resource', 'ec2_instance_posture', 's3_bucket_posture', 'rds_instance_posture')", "keyed.fact_id = page_key.key"}},
			{"identity_raw_facts", "(SELECT arn AS key FROM target_arns) AS page_key", []string{
				"keyed.fact_kind = 'reducer_cloud_resource_identity'",
				"btrim(COALESCE(keyed.payload->>'raw_identity', '')) <> ''",
				cloudResourceIdentityRawIdentityExpr("keyed.") + " = page_key.key",
			}},
			{"drift_aws_facts", "(SELECT DISTINCT unnest(" + arnArg + "::text[]) AS key) AS page_key", []string{"keyed.fact_kind = 'reducer_aws_cloud_runtime_drift_finding'", "keyed.payload->>'arn' = page_key.key"}},
		} {
			body := cloudResourceEnrichmentCTEBody(t, query, tc.cte)
			keysAt := strings.Index(body, "FROM "+tc.keySource+" CROSS JOIN LATERAL ")
			const wantColumns = "keyed.fact_id, keyed.scope_id, keyed.generation_id, keyed.fact_kind, keyed.is_tombstone, keyed.observed_at, keyed.payload"
			fenceAt := strings.Index(body, "CROSS JOIN LATERAL (SELECT "+wantColumns+" FROM fact_records AS keyed WHERE ")
			if keysAt < 0 || fenceAt < keysAt {
				t.Fatalf("scoped=%v %s must drive from the page keys %q:\n%s", scoped, tc.cte, tc.keySource, body)
			}
			closeAt := strings.Index(body, " OFFSET 0) AS fact")
			if fenceAt < 0 || closeAt < fenceAt {
				t.Fatalf("scoped=%v %s must select keyed facts inside an OFFSET 0 fence:\n%s", scoped, tc.cte, body)
			}
			if scopeAt := strings.Index(body, "ingestion_scopes AS scope"); scopeAt >= 0 && scopeAt < fenceAt {
				t.Fatalf("scoped=%v %s must not drive from ingestion_scopes:\n%s", scoped, tc.cte, body)
			}
			fence := body[fenceAt:closeAt]
			for _, want := range append([]string{"keyed.is_tombstone = FALSE"}, tc.keys...) {
				if !strings.Contains(fence, want) {
					t.Errorf("scoped=%v %s fence missing %q:\n%s", scoped, tc.cte, want, fence)
				}
			}
			for _, want := range []string{"scope.active_generation_id = fact.generation_id", "generation.status = 'active'", "fact.is_tombstone = FALSE"} {
				if !strings.Contains(body, want) {
					t.Errorf("scoped=%v %s lost active-fact predicate %q:\n%s", scoped, tc.cte, want, body)
				}
			}
			if scoped && !strings.Contains(body, "scope.source_key = ANY(") {
				t.Errorf("%s lost the caller grant:\n%s", tc.cte, body)
			}
		}
	}
}

var factRecordsFromRe = regexp.MustCompile(`\bfrom\s+(?:public\.)?fact_records\b`)

// inspectFactRecordsSelects counts every `FROM [public.]fact_records` clause
// in query and reports whether any of their SELECT lists (at the matching
// parenthesis depth) projects `*` or `<alias>.*`.
func inspectFactRecordsSelects(query string) (clauses int, hasWildcard bool) {
	normalized := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	for _, loc := range factRecordsFromRe.FindAllStringIndex(normalized, -1) {
		clauses++
		prefix := normalized[:loc[0]]
		depth := 0
		selectStart := -1
		for i := len(prefix) - 1; i >= 0; i-- {
			switch prefix[i] {
			case ')':
				depth++
			case '(':
				if depth > 0 {
					depth--
				}
			}
			if depth == 0 && strings.HasPrefix(prefix[i:], "select ") && (i == 0 || prefix[i-1] == ' ' || prefix[i-1] == '(') {
				selectStart = i + len("select ")
				break
			}
		}
		if selectStart < 0 {
			continue
		}
		selectList := prefix[selectStart:]
		depth = 0
		for i := 0; i < len(selectList); i++ {
			switch selectList[i] {
			case '(':
				depth++
			case ')':
				if depth > 0 {
					depth--
				}
			case '*':
				if depth == 0 {
					hasWildcard = true
				}
			}
		}
	}
	return clauses, hasWildcard
}

// TestBuildCloudResourceEnrichmentFactsQueryNoFactRecordsWildcard guards
// against reintroducing wildcard selects (`*` or `<alias>.*`) or ungranted
// columns (such as domain_family) over fact_records, which break
// least-privilege column-granted read roles with SQLSTATE 42501 (#12900).
func TestBuildCloudResourceEnrichmentFactsQueryNoFactRecordsWildcard(t *testing.T) {
	t.Parallel()

	// Self-test the detector against single-line, multiline, function-mixed,
	// DISTINCT, and schema-qualified wildcard bypasses.
	for _, bad := range []string{
		"SELECT keyed.* FROM fact_records AS keyed",
		"SELECT f.*\n      FROM fact_records AS f",
		"SELECT COALESCE(sf.payload->>'k', ''), sf.*\n  FROM fact_records AS sf",
		"SELECT DISTINCT * FROM public.fact_records",
	} {
		clauses, hasWildcard := inspectFactRecordsSelects(bad)
		if clauses != 1 || !hasWildcard {
			t.Fatalf("wildcard detector failed to catch %q (clauses=%d hasWildcard=%v)", bad, clauses, hasWildcard)
		}
	}

	for _, scoped := range []bool{false, true} {
		var repos, scopes []string
		if scoped {
			repos, scopes = []string{"repository:allowed"}, []string{"scope:allowed"}
		}
		query, _ := buildCloudResourceEnrichmentFactsQuery(
			[]string{"uid-1"}, []string{"src-1"}, []string{"arn:aws:ec2:r:1:instance/i-1"}, !scoped, repos, scopes,
		)
		clauses, hasWildcard := inspectFactRecordsSelects(query)
		if clauses != 8 {
			t.Fatalf("scoped=%v fact_records clauses = %d, want 8:\n%s", scoped, clauses, query)
		}
		if hasWildcard {
			t.Fatalf("scoped=%v query must not project wildcard columns from fact_records:\n%s", scoped, query)
		}
		if strings.Contains(strings.ToLower(query), "domain_family") {
			t.Fatalf("scoped=%v query must not reference ungranted fact_records.domain_family:\n%s", scoped, query)
		}
	}
}
