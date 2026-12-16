// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11825 disposable PostgreSQL proof that the 4-branch UNION ALL active_join target-ref query returns identical pages to the legacy 7-kind IN query, engages all 4 partial indexes under literal and force_generic_plan plans, and resolves unambiguous bare repository IDs
//eshu:readiness:env ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// legacyDocumentationFactsActiveJoinSQL builds the pre-#11825 single-statement
// 7-kind IN (...) read for active_join target-ref queries. It exists solely as
// the differential and plan baseline against buildDocumentationFactsSQL.
func legacyDocumentationFactsActiveJoinSQL(filter documentationFactFilter) (string, []any) {
	args := []any{}
	clauses := []string{
		"fact_records.is_tombstone = FALSE",
		"fact_records.fact_kind IN (" + documentationCollectedFactKindSQLList() + ")",
	}
	clauses, args = appendDocumentationTargetClause(
		clauses,
		args,
		"fact_records.payload",
		querycontract.DocumentationTargetRefsFromFactFilter(filter),
	)
	addPayloadFilter := func(field, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("fact_records.payload->>'%s' = $%d", field, len(args)))
	}
	addPayloadFilter("source_id", filter.SourceID)
	addPayloadFilter("document_id", filter.DocumentID)
	addPayloadFilter("section_id", filter.SectionID)
	if strings.TrimSpace(filter.Query) != "" {
		args = append(args, "%"+strings.ToLower(strings.TrimSpace(filter.Query))+"%")
		clauses = append(clauses, fmt.Sprintf(`LOWER(
			COALESCE(fact_records.payload->>'display_name', '') || ' ' ||
			COALESCE(fact_records.payload->>'title', '') || ' ' ||
			COALESCE(fact_records.payload->>'heading_text', '') || ' ' ||
			COALESCE(fact_records.payload->>'content', '') || ' ' ||
			COALESCE(fact_records.payload->>'target_uri', '')
		) LIKE $%d`, len(args)))
	}
	if filter.UpdatedSince != nil {
		args = append(args, *filter.UpdatedSince)
		clauses = append(clauses, fmt.Sprintf("fact_records.observed_at >= $%d", len(args)))
	}
	clauses, args = appendDocumentationAuthorizationClause(
		clauses,
		args,
		"fact_records",
		"ingestion_scopes",
		filter.AllowedRepositoryIDs,
		filter.AllowedScopeIDs,
	)
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	args = append(args, limit+1, filter.Offset)
	return fmt.Sprintf(`
SELECT %s AS payload
FROM fact_records
%s
WHERE %s
ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
LIMIT $%d OFFSET $%d
`, documentationTargetFactSelect, documentationFactActiveScopeJoinSQL, strings.Join(clauses, " AND "), len(args)-1, len(args)), args
}

// TestDocumentationFactsUnionMatchesLegacyAndUsesIndexesLive proves #11825
// against disposable PostgreSQL with the real bootstrap schema:
//  1. Differential equivalence: the 4-branch UNION ALL matches the legacy
//     7-kind IN (...) read row-for-row across all 7 kinds (including
//     documentation_source), ties, tombstones, superseded generations, grants,
//     and offset pagination.
//  2. Query plans (literal + force_generic_plan) at scale: all three partial
//     GIN indexes and the documentation_source partial index are used, with
//     dramatically fewer buffers than the legacy 7-kind IN (...) scan.
//  3. Bare repository ID resolution (r_<hash>) end-to-end: unambiguous match,
//     scope-only fallback, ambiguous fail-closed, and missing fail-closed.
func TestDocumentationFactsUnionMatchesLegacyAndUsesIndexesLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"),
		15*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	seedDocumentationFactsCollectedScale(t, ctx, db)
	seedDocumentationFactsUnionExtras(t, ctx, db)

	t.Run("differential equivalence across all 7 kinds and pagination", func(t *testing.T) {
		updatedSince := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
		for _, tc := range []struct {
			name        string
			filter      documentationFactFilter
			wantMinRows int
			wantMaxRows int
		}{
			{"repo full page", documentationFactFilter{Repository: docFactsCollectedTarget, Limit: 100}, 51, 51},
			{"repo limit 5 offset 0", documentationFactFilter{Repository: docFactsCollectedTarget, Limit: 5, Offset: 0}, 6, 6},
			{"repo limit 5 offset 3", documentationFactFilter{Repository: docFactsCollectedTarget, Limit: 5, Offset: 3}, 6, 6},
			{"repo limit 5 offset 10", documentationFactFilter{Repository: docFactsCollectedTarget, Limit: 5, Offset: 10}, 6, 6},
			{"repo limit 5 offset 45", documentationFactFilter{Repository: docFactsCollectedTarget, Limit: 5, Offset: 45}, 6, 6},
			{"repo with source_id", documentationFactFilter{Repository: docFactsCollectedTarget, SourceID: "doc-source:union-target", Limit: 20}, 5, 5},
			{"repo with query", documentationFactFilter{Repository: docFactsCollectedTarget, Query: "runbook", Limit: 20}, 5, 5},
			{"repo with updated_since", documentationFactFilter{Repository: docFactsCollectedTarget, UpdatedSince: &updatedSince, Limit: 20}, 5, 5},
			{"repo with granted scope", documentationFactFilter{Repository: docFactsCollectedTarget, AllowedScopeIDs: []string{docFactsCollectedScope}, Limit: 20}, 21, 21},
			{"repo with denied scope", documentationFactFilter{Repository: docFactsCollectedTarget, AllowedScopeIDs: []string{"scope:docfacts-collected-0002"}, Limit: 20}, 0, 0},
			{"repo with granted repository id", documentationFactFilter{Repository: docFactsCollectedTarget, AllowedRepositoryIDs: []string{docFactsCollectedTarget}, Limit: 20}, 21, 21},
			{"repo with denied repository id", documentationFactFilter{Repository: docFactsCollectedTarget, AllowedRepositoryIDs: []string{"repository:decoy-9999"}, Limit: 20}, 0, 0},
			{"service target", documentationFactFilter{ServiceID: "service:union-payments", Limit: 20}, 1, 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				newSQL, newArgs := buildDocumentationFactsSQL(tc.filter)
				if !strings.Contains(newSQL, "UNION ALL") {
					t.Fatalf("expected UNION ALL for %s:\n%s", tc.name, newSQL)
				}
				legacySQL, legacyArgs := legacyDocumentationFactsActiveJoinSQL(tc.filter)
				got := queryTargetFactPayloads(t, ctx, db, newSQL, newArgs)
				want := queryTargetFactPayloads(t, ctx, db, legacySQL, legacyArgs)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s differs from legacy 7-kind read\n got  (%d): %v\n want (%d): %v",
						tc.name, len(got), factIDs(got), len(want), factIDs(want))
				}
				if len(got) < tc.wantMinRows || len(got) > tc.wantMaxRows {
					t.Fatalf("%s returned %d rows, want [%d, %d]", tc.name, len(got), tc.wantMinRows, tc.wantMaxRows)
				}
			})
		}

		// Confirm every one of the 7 collected kinds is represented in the full result.
		fullSQL, fullArgs := buildDocumentationFactsSQL(documentationFactFilter{
			Repository: docFactsCollectedTarget,
			Limit:      200,
		})
		rows := queryTargetFactPayloads(t, ctx, db, fullSQL, fullArgs)
		seenKinds := map[string]int{}
		for _, row := range rows {
			seenKinds[fmt.Sprint(row["fact_kind"])]++
		}
		for _, kind := range []string{
			docs.SourceFactKind,
			docs.DocumentFactKind,
			docs.SectionFactKind,
			docs.LinkFactKind,
			docs.EntityMentionFactKind,
			docs.ClaimCandidateFactKind,
			semantic.SemanticDocumentationObservationFactKind,
		} {
			if seenKinds[kind] == 0 {
				t.Fatalf("full union read missed kind %q; seen=%v", kind, seenKinds)
			}
		}
		if seenKinds[docs.FindingFactKind] != 0 {
			t.Fatalf("full union read leaked finding kind; seen=%v", seenKinds)
		}
	})

	t.Run("all partial indexes used in literal and generic plans", func(t *testing.T) {
		filter := documentationFactFilter{
			Repository: docFactsCollectedTarget,
			Limit:      10,
			Offset:     0,
		}
		newSQL, newArgs := buildDocumentationFactsSQL(filter)
		legacySQL, legacyArgs := legacyDocumentationFactsActiveJoinSQL(filter)

		afterLiteral := explainDocumentationFactsLiteral(t, ctx, db, newSQL, newArgs)
		afterGeneric := explainDocumentationFactsGeneric(t, ctx, db, newSQL, newArgs)
		beforeLiteral := explainDocumentationFactsLiteral(t, ctx, db, legacySQL, legacyArgs)

		wantIndexes := []string{
			docFactsCollectedIndexName,
			docFactsCollectedMentionIndexName,
			"fact_records_documentation_semantic_target_refs_idx",
			"fact_records_documentation_sources_observed_idx",
		}
		for mode, plan := range map[string]docFactsPlan{"literal": afterLiteral, "generic": afterGeneric} {
			for _, idx := range wantIndexes {
				if !planUsesIndex(plan, idx) {
					t.Fatalf("%s plan did not use %s:\n%s", mode, idx, plan.raw)
				}
			}
		}

		beforeBuf := beforeLiteral.Plan.SharedHit + beforeLiteral.Plan.SharedRead
		afterLitBuf := afterLiteral.Plan.SharedHit + afterLiteral.Plan.SharedRead
		afterGenBuf := afterGeneric.Plan.SharedHit + afterGeneric.Plan.SharedRead
		t.Logf("DOCFACTS_UNION_PLAN before_buffers=%d before_ms=%.3f after_literal_buffers=%d after_literal_ms=%.3f after_generic_buffers=%d after_generic_ms=%.3f",
			beforeBuf, beforeLiteral.ExecutionTime,
			afterLitBuf, afterLiteral.ExecutionTime,
			afterGenBuf, afterGeneric.ExecutionTime)
		if beforeBuf <= afterLitBuf || beforeBuf <= afterGenBuf {
			t.Fatalf("expected legacy 7-kind scan (%d buffers) to touch far more buffers than union (literal=%d, generic=%d)",
				beforeBuf, afterLitBuf, afterGenBuf)
		}
	})

	t.Run("bare repo ID resolves end to end and stays fail-closed on ambiguity", func(t *testing.T) {
		reader := NewContentReader(db)

		// Unambiguous bare ID with payload repo_id + source_key.
		got, err := reader.DocumentationFacts(ctx, documentationFactFilter{
			Repository: "r_deadbeef",
			Limit:      20,
		})
		if err != nil {
			t.Fatalf("bare repo ID read: %v", err)
		}
		if len(got.Facts) != 2 {
			t.Fatalf("bare repo ID returned %d facts, want 2 (source + document): %v", len(got.Facts), factIDs(got.Facts))
		}
		if got.Binding.GenerationID != "generation:r_deadbeef:active" || !got.Binding.IsActive {
			t.Fatalf("bare repo ID binding = %+v, want active generation:r_deadbeef:active", got.Binding)
		}

		// Bare ID where scope row has empty payload/source_key (canonicalized via scope_id prefix strip).
		gotBare, err := reader.DocumentationFacts(ctx, documentationFactFilter{
			Repository: "r_bareonly",
			Limit:      20,
		})
		if err != nil {
			t.Fatalf("scope-only bare repo ID read: %v", err)
		}
		if len(gotBare.Facts) != 1 || gotBare.Facts[0]["fact_id"] != "fact:bareonly:doc" {
			t.Fatalf("scope-only bare repo ID facts = %v, want [fact:bareonly:doc]", factIDs(gotBare.Facts))
		}

		// Ambiguous bare ID (2 scopes: default branch + @release) must NOT resolve to one scope.
		resolvedFilter, ok := resolveDocumentationRepositoryScope(ctx, reader.db, documentationFactFilter{
			Repository: "r_ambig001",
			Limit:      10,
		})
		if ok || resolvedFilter.ScopeID != "" {
			t.Fatalf("ambiguous bare repo ID resolved to %+v (ok=%v), want fail-closed", resolvedFilter, ok)
		}

		// Missing bare ID stays unresolved and returns 0 facts cleanly.
		missing, err := reader.DocumentationFacts(ctx, documentationFactFilter{
			Repository: "r_missing0",
			Limit:      10,
		})
		if err != nil {
			t.Fatalf("missing bare repo ID read: %v", err)
		}
		if len(missing.Facts) != 0 {
			t.Fatalf("missing bare repo ID returned %d facts, want 0", len(missing.Facts))
		}

		// Scoped-token isolation: an ungranted existing bare repo ID (and its
		// canonical form) must NOT resolve or disclose scope_not_found, and
		// must return the byte-identical label/states response as a nonexistent
		// bare repo ID.
		handler := &DocumentationHandler{Content: reader, Profile: ProfileProduction}
		scopedToken := &AuthContext{
			Mode:            AuthModeScoped,
			TenantID:        "tenant-a",
			WorkspaceID:     "workspace-a",
			AllowedScopeIDs: []string{docFactsCollectedScope},
		}
		encodeLabel := func(target string) string {
			t.Helper()
			data, resp, _ := documentationFactsScopedGET(t, handler, target, scopedToken)
			if n := len(data["facts"].([]any)); n != 0 {
				t.Fatalf("%s returned %d facts to ungranted token, want 0", target, n)
			}
			raw, err := json.Marshal(map[string]any{
				"states":             data["states"],
				"generation_binding": data["generation_binding"],
				"freshness":          resp.Truth.Freshness,
			})
			if err != nil {
				t.Fatalf("marshal label for %s: %v", target, err)
			}
			return string(raw)
		}
		wantMissing := encodeLabel("/api/v0/documentation/facts?repo=r_missing0")
		for _, target := range []string{
			"/api/v0/documentation/facts?repo=r_deadbeef",
			"/api/v0/documentation/facts?repo=repository:r_deadbeef",
		} {
			if gotLabel := encodeLabel(target); gotLabel != wantMissing {
				t.Fatalf("ungranted %s label differs from nonexistent bare repo ID\n got  %s\n want %s",
					target, gotLabel, wantMissing)
			}
		}

		// Granted bare repo ID resolves cleanly even when an ungranted sibling
		// scope (@release) exists for the same repository.
		grantedAmbig, ok := resolveDocumentationRepositoryScope(ctx, reader.db, documentationFactFilter{
			Repository:      "r_ambig001",
			AllowedScopeIDs: []string{"git-repository-scope:repository:r_ambig001"},
			Limit:           10,
		})
		if !ok || grantedAmbig.ScopeID != "git-repository-scope:repository:r_ambig001" {
			t.Fatalf("granted bare repo ID with ungranted sibling = %+v (ok=%v), want resolved git-repository-scope:repository:r_ambig001",
				grantedAmbig, ok)
		}
	})
}

func seedDocumentationFactsUnionExtras(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	execProofStatements(t, ctx, db, []proofStatement{
		// Add 1 documentation_source per scope/gen + decoy semantic & mention rows
		// so every partial index has realistic selectivity on the scale corpus.
		{`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:union-decoy-source:' || s || ':' || g,
  'scope:docfacts-collected-' || lpad(s::text, 4, '0'),
  'generation:docfacts-collected-' || lpad(s::text, 4, '0') || ':' || g,
  'documentation_source', 'stable:union-src:' || s || ':' || g, 'proof', 'proof', 'key:union-src:' || s || ':' || g,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + (s * interval '1 second'),
  clock_timestamp(),
  jsonb_build_object(
    'source_id', 'doc-source:decoy:' || s,
    'linked_entities', jsonb_build_array(jsonb_build_object(
      'entity_type', 'repository', 'entity_id', 'repository:decoy-' || s))), fact_domain_family('documentation_source')
FROM generate_series(1, $1::int) AS s
CROSS JOIN generate_series(1, $2::int) AS g`, []any{docFactsCollectedScopes, docFactsCollectedGens}},
		{`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT 'fact:union-decoy-sem:' || s || ':' || n,
  'scope:docfacts-collected-' || lpad(s::text, 4, '0'),
  'generation:docfacts-collected-' || lpad(s::text, 4, '0') || ':2',
  CASE WHEN n % 2 = 0 THEN 'semantic.documentation_observation' ELSE 'documentation_claim_candidate' END,
  'stable:union-sem:' || s || ':' || n, 'proof', 'proof', 'key:union-sem:' || s || ':' || n,
  TIMESTAMPTZ '2026-09-01 00:00:00+00' + ((s * 37 + n) * interval '1 second'),
  clock_timestamp(),
  jsonb_build_object(
    'document_id', 'doc:sem:' || n,
    'candidate_refs', jsonb_build_array(jsonb_build_object(
      'kind', 'repository', 'id', 'repository:decoy-' || ((s * 13 + n) % 2000))),
    'body', (SELECT string_agg(md5('sem:' || s || ':' || n || ':' || b), '')
             FROM generate_series(1, ` + strconv.Itoa(docFactsCollectedBodyRepeat) + `) AS b)), fact_domain_family(CASE WHEN n % 2 = 0 THEN 'semantic.documentation_observation' ELSE 'documentation_claim_candidate' END)
FROM generate_series(1, $1::int) AS s
CROSS JOIN generate_series(1, 6) AS n`, []any{docFactsCollectedScopes}},
		// Probe target rows covering the remaining kinds: source, section, link, claim, semantic,
		// plus a tombstoned row, a superseded-generation row, an out-of-allowlist finding, and a service target row.
		{`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES
  ('fact:union-target:source', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'documentation_source', 'stable:ut:src', 'proof', 'proof', 'key:ut:src',
   TIMESTAMPTZ '2026-09-02 00:00:00+00', clock_timestamp(), FALSE,
   jsonb_build_object('source_id', 'doc-source:union-target', 'display_name', 'Runbook Source',
     'linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', '` + docFactsCollectedTarget + `'))), fact_domain_family('documentation_source')),
  ('fact:union-target:section', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'documentation_section', 'stable:ut:sec', 'proof', 'proof', 'key:ut:sec',
   TIMESTAMPTZ '2026-09-02 00:00:00+00', clock_timestamp(), FALSE,
   jsonb_build_object('source_id', 'doc-source:union-target', 'heading_text', 'Payments Runbook',
     'linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', '` + docFactsCollectedTarget + `'))), fact_domain_family('documentation_section')),
  ('fact:union-target:link', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'documentation_link', 'stable:ut:lnk', 'proof', 'proof', 'key:ut:lnk',
   TIMESTAMPTZ '2026-09-02 00:00:00+00', clock_timestamp(), FALSE,
   jsonb_build_object('source_id', 'doc-source:union-target', 'target_uri', 'https://example.invalid/runbook',
     'linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', '` + docFactsCollectedTarget + `'))), fact_domain_family('documentation_link')),
  ('fact:union-target:claim', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'documentation_claim_candidate', 'stable:ut:clm', 'proof', 'proof', 'key:ut:clm',
   TIMESTAMPTZ '2026-09-02 00:00:00+00', clock_timestamp(), FALSE,
   jsonb_build_object('source_id', 'doc-source:union-target', 'content', 'Runbook claim',
     'evidence_refs', jsonb_build_array(jsonb_build_object('kind', 'repository', 'id', '` + docFactsCollectedTarget + `'))), fact_domain_family('documentation_claim_candidate')),
  ('fact:union-target:semantic', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'semantic.documentation_observation', 'stable:ut:sem', 'proof', 'proof', 'key:ut:sem',
   TIMESTAMPTZ '2026-09-02 00:00:00+00', clock_timestamp(), FALSE,
   jsonb_build_object('source_id', 'doc-source:union-target', 'content', 'Runbook semantic note',
     'candidate_refs', jsonb_build_array(jsonb_build_object('kind', 'repository', 'id', '` + docFactsCollectedTarget + `'))), fact_domain_family('semantic.documentation_observation')),
  ('fact:union-target:tombstone', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'documentation_document', 'stable:ut:tomb', 'proof', 'proof', 'key:ut:tomb',
   TIMESTAMPTZ '2026-09-03 00:00:00+00', clock_timestamp(), TRUE,
   jsonb_build_object('linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', '` + docFactsCollectedTarget + `'))), fact_domain_family('documentation_document')),
  ('fact:union-target:superseded', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:1',
   'documentation_document', 'stable:ut:old', 'proof', 'proof', 'key:ut:old',
   TIMESTAMPTZ '2026-09-03 00:00:00+00', clock_timestamp(), FALSE,
   jsonb_build_object('linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', '` + docFactsCollectedTarget + `'))), fact_domain_family('documentation_document')),
  ('fact:union-target:finding', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'documentation_finding', 'stable:ut:find', 'proof', 'proof', 'key:ut:find',
   TIMESTAMPTZ '2026-09-03 00:00:00+00', clock_timestamp(), FALSE,
   jsonb_build_object('candidate_refs', jsonb_build_array(jsonb_build_object('kind', 'repository', 'id', '` + docFactsCollectedTarget + `'))), fact_domain_family('documentation_finding')),
  ('fact:union-target:svc-sem', '` + docFactsCollectedScope + `', 'generation:docfacts-collected-0001:2',
   'semantic.documentation_observation', 'stable:ut:svc', 'proof', 'proof', 'key:ut:svc',
   TIMESTAMPTZ '2026-09-02 00:00:05+00', clock_timestamp(), FALSE,
   jsonb_build_object('candidate_refs', jsonb_build_array(jsonb_build_object('kind', 'service', 'id', 'service:union-payments'))), fact_domain_family('semantic.documentation_observation'))`, nil},
		// Bare repo ID scopes: unambiguous (r_deadbeef), scope-only fallback (r_bareonly), ambiguous (r_ambig001).
		{`
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES
  ('git-repository-scope:repository:r_deadbeef', 'repository', 'git', 'repository:r_deadbeef', 'git',
   'repository:r_deadbeef', clock_timestamp(), clock_timestamp(), 'active',
   jsonb_build_object('repo_id', 'repository:r_deadbeef')),
  ('git-repository-scope:repository:r_bareonly', 'repository', 'git', '', 'git',
   'repository:r_bareonly', clock_timestamp(), clock_timestamp(), 'active', '{}'::jsonb),
  ('git-repository-scope:repository:r_ambig001', 'repository', 'git', 'repository:r_ambig001', 'git',
   'repository:r_ambig001', clock_timestamp(), clock_timestamp(), 'active',
   jsonb_build_object('repo_id', 'repository:r_ambig001')),
  ('git-repository-scope:repository:r_ambig001@release', 'repository_ref', 'git', 'repository:r_ambig001', 'git',
   'repository:r_ambig001', clock_timestamp(), clock_timestamp(), 'active',
   jsonb_build_object('repo_id', 'repository:r_ambig001'))`, nil},
		{`
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
) VALUES
  ('generation:r_deadbeef:active', 'git-repository-scope:repository:r_deadbeef', 'proof', clock_timestamp(), clock_timestamp(), 'active', clock_timestamp()),
  ('generation:r_bareonly:active', 'git-repository-scope:repository:r_bareonly', 'proof', clock_timestamp(), clock_timestamp(), 'active', clock_timestamp())`, nil},
		{`
UPDATE ingestion_scopes SET active_generation_id = 'generation:r_deadbeef:active'
WHERE scope_id = 'git-repository-scope:repository:r_deadbeef'`, nil},
		{`
UPDATE ingestion_scopes SET active_generation_id = 'generation:r_bareonly:active'
WHERE scope_id = 'git-repository-scope:repository:r_bareonly'`, nil},
		{`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES
  ('fact:deadbeef:source', 'git-repository-scope:repository:r_deadbeef', 'generation:r_deadbeef:active',
   'documentation_source', 'stable:db:src', 'git', 'git', 'key:db:src',
   TIMESTAMPTZ '2026-09-02 01:00:00+00', clock_timestamp(),
   jsonb_build_object('linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', 'repository:r_deadbeef'))), fact_domain_family('documentation_source')),
  ('fact:deadbeef:doc', 'git-repository-scope:repository:r_deadbeef', 'generation:r_deadbeef:active',
   'documentation_document', 'stable:db:doc', 'git', 'git', 'key:db:doc',
   TIMESTAMPTZ '2026-09-02 01:00:01+00', clock_timestamp(),
   jsonb_build_object('linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', 'repository:r_deadbeef'))), fact_domain_family('documentation_document')),
  ('fact:bareonly:doc', 'git-repository-scope:repository:r_bareonly', 'generation:r_bareonly:active',
   'documentation_document', 'stable:bo:doc', 'git', 'git', 'key:bo:doc',
   TIMESTAMPTZ '2026-09-02 01:00:02+00', clock_timestamp(),
   jsonb_build_object('linked_entities', jsonb_build_array(jsonb_build_object('entity_type', 'repository', 'entity_id', 'repository:r_bareonly'))), fact_domain_family('documentation_document'))`, nil},
		{"VACUUM (ANALYZE) fact_records", nil},
		{"VACUUM (ANALYZE) ingestion_scopes", nil},
		{"VACUUM (ANALYZE) scope_generations", nil},
	})
}
