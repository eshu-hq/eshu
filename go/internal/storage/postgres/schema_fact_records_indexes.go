// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

const documentationFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_documentation_sources_observed_idx ON fact_records (observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_source' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_findings_read_idx ON fact_records (observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_finding' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_findings_filter_idx ON fact_records ((payload->>'finding_type'), (payload->>'source_id'), (payload->>'document_id'), (payload->>'status'), (payload->>'truth_level'), (payload->>'freshness_state'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_finding' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_findings_visible_idx ON fact_records ((payload->>'finding_type'), (payload->>'source_id'), (payload->>'document_id'), (payload->>'status'), (payload->>'truth_level'), (payload->>'freshness_state'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_finding' AND is_tombstone = FALSE AND (payload->'permissions'->>'viewer_can_read_source') = 'true' AND LOWER(COALESCE(payload->'permissions'->>'source_acl_evaluated', 'true')) <> 'false' AND LOWER(COALESCE(payload->'states'->>'permission_decision', '')) <> 'denied';

CREATE INDEX IF NOT EXISTS fact_records_documentation_packets_finding_idx ON fact_records (COALESCE(payload->>'finding_id', payload->'finding'->>'finding_id'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_evidence_packet' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_packets_packet_idx ON fact_records ((payload->>'packet_id'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_evidence_packet' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_target_refs_idx ON fact_records USING GIN (payload jsonb_path_ops) WHERE fact_kind IN ('documentation_entity_mention', 'documentation_claim_candidate', 'documentation_finding') AND is_tombstone = FALSE;
`

// terraformBackendsFactRecordReadIndexesSQL serves the backend_generations
// CTE of the canonical terraform-backends reader
// (backend_canonical.go) and the
// matching_backend_generations CTE of the backend-filter reader
// (tfstate/backend_queries.go). The CASE predicate is byte-aligned with
// those queries' load-bearing array-length filter (modulo table alias) so
// the planner can prove the implication; keep the three in lockstep. The key
// covers the CTE's (scope_id, generation_id, repo_id) output for an
// index-only probe. No is_tombstone term: the served query does not filter
// tombstones, and an extra predicate term would make the index unusable.
const terraformBackendsFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_terraform_backends_active_idx
    ON fact_records (scope_id, generation_id, (payload->>'repo_id'))
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_backends') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_backends')
            ELSE 0
          END > 0;
`

// terraformBackendsOuterLegFactRecordReadIndexesSQL serves the outer leg of
// the canonical terraform-backends reader (backend_canonical.go): the join
// to backend_generations on (scope_id, generation_id, repo_id) filtered by
// the three-way (backends + variables + locals) array-length CASE sum.
// The CASE predicate is byte-aligned with that query's load-bearing filter
// (modulo table alias) so the planner can prove the implication; keep the
// query, the migration 276 predicate, and this DDL in lockstep. No
// is_tombstone term: the served query does not filter tombstones, and an
// extra predicate term would make the index unusable.
const terraformBackendsOuterLegFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_terraform_backends_outer_leg_idx
    ON fact_records (scope_id, generation_id, (payload->>'repo_id'))
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND (
          CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_backends') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_backends')
            ELSE 0
          END
        + CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_variables') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_variables')
            ELSE 0
          END
        + CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_locals') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_locals')
            ELSE 0
          END
      ) > 0;
`

// terraformRemoteStateReadersFactRecordReadIndexesSQL serves the
// terraform_remote_state reader scan (tfstate
// listActiveTerraformRemoteStateReadersQuery, issue #12701) the deferred
// relationship backfill runs once per pass. The predicate is byte-aligned
// with that query's filters (modulo table alias) and with migration 496;
// keep the three in lockstep
// (TestTerraformRemoteStateReadersIndexDDLMatchesMigration).
const terraformRemoteStateReadersFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_terraform_remote_state_readers_idx
    ON fact_records (scope_id, generation_id)
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND (payload->'parsed_file_data'->'terraform_data_sources') @> '[{"data_type": "terraform_remote_state"}]'
      AND is_tombstone = FALSE;
`

// crossplaneXRDFactRecordReadIndexesSQL serves the Crossplane SATISFIED_BY
// XRD read (listActiveCrossplaneXRDFactsQuery) and its derived delta-base
// read (#10005): the (scope_id, generation_id) prefix both join on, then the
// (observed_at, fact_id) keyset order, over XRD content entities only. The
// predicate is the reader text's load-bearing filter modulo the table alias,
// so the planner can prove the implication for both texts; keep the reader
// text, migration 280, and this DDL in lockstep
// (TestCrossplaneXRDIndexPredicateMatchesTheReader).
const crossplaneXRDFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_crossplane_xrd_entity_idx
    ON fact_records (scope_id, generation_id, observed_at, fact_id)
    WHERE fact_kind = 'content_entity'
      AND source_system = 'git'
      AND is_tombstone = FALSE
      AND (
          payload->>'entity_type' = 'CrossplaneXRD'
          OR payload->>'entity_kind' = 'CrossplaneXRD'
      );
`

const vulnerabilityFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_cve_lookup_v2_idx ON fact_records ((payload->>'cve_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_advisory_lookup_v2_idx ON fact_records ((payload->>'advisory_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_ghsa_lookup_v2_idx ON fact_records ((payload->>'ghsa_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_package_purl_lookup_idx ON fact_records ((payload->>'purl'), (payload->>'cve_id'), fact_id ASC, generation_id) WHERE fact_kind = 'vulnerability.affected_package' AND is_tombstone = FALSE;
-- #9474: the package legs of the advisory-evidence read (ListEvidenceQuery)
-- probe package_id/purl across all advisory kinds, not only
-- vulnerability.affected_package (GitLab CVE envelopes carry package_id).
-- Each package OR leg is split into an affected_package slice and a
-- five-kind slice; these two partial indexes give the five-kind slices the
-- same v2 leader shape as the cve/advisory/ghsa lookups above so the
-- planner proves the partial predicate per leg instead of keyset-scanning.
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_package_lookup_v2_idx ON fact_records ((payload->>'package_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_purl_lookup_v2_idx ON fact_records ((payload->>'purl'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
-- #3389: the advisory catalog (GET /api/v0/supply-chain/advisories) enumerates
-- every active vulnerability.cve fact (the catalog spine), every active
-- vulnerability.affected_package fact (the affected/affected_rollup CTE), and
-- every active vulnerability.known_exploited fact (the KEV CTE) with no cve_id
-- anchor. The payload-leading vulnerability indexes above cannot bound that
-- no-anchor enumeration, so the planner scans all of fact_records at collector
-- scale. These per-fact_kind partial indexes' predicates bound the scan to
-- exactly one kind's active tuples, and their (scope_id, generation_id) leading
-- keys resolve the active-generation join straight from the index (index-only
-- when the heap is vacuum-fresh, a bounded index scan otherwise).
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_cve_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.cve'
      AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_affected_package_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.affected_package'
      AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_known_exploited_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.known_exploited'
      AND is_tombstone = FALSE;
-- #12445: the EPSS twin of the KEV scan anchor above, serving the readiness
-- read's unanchored exploitability arm. Migration 477 builds it concurrently.
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_epss_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.epss_score'
      AND is_tombstone = FALSE;
-- #11492: canonical advisory_key and GHSA advisory_norm partial expression
-- indexes serving incremental advisory_catalog_rollup recomputation
-- (RecomputeKeysQuery and ExpandNormsFromActiveFactsSQL) in O(touched keys).
-- Migrations 376 and 377 build both concurrently on existing deployments.
CREATE INDEX IF NOT EXISTS fact_records_vuln_advisory_key_active_idx
    ON fact_records (
        (UPPER(BTRIM(COALESCE(
            NULLIF(BTRIM(payload->>'cve_id'), ''),
            NULLIF(BTRIM(payload->>'advisory_id'), ''),
            NULLIF(BTRIM(payload->>'ghsa_id'), '')
        )))),
        fact_kind,
        scope_id,
        generation_id
    )
    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited')
      AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vuln_ghsa_norm_active_idx
    ON fact_records (
        (UPPER(BTRIM(COALESCE(
            NULLIF(BTRIM(payload->>'advisory_id'), ''),
            NULLIF(BTRIM(payload->>'ghsa_id'), ''),
            NULLIF(BTRIM(payload->>'cve_id'), '')
        )))),
        fact_kind,
        scope_id,
        generation_id
    )
    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
      AND is_tombstone = FALSE
      AND LOWER(BTRIM(payload->>'source')) = 'ghsa';
`

const incidentFactRecordReadIndexesSQL = `CREATE INDEX IF NOT EXISTS fact_records_incident_context_record_lookup_idx ON fact_records (source_system, (payload->>'provider_incident_id'), scope_id, observed_at DESC, fact_id ASC) WHERE fact_kind = 'incident.record' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_context_record_source_record_idx ON fact_records (source_system, source_record_id, scope_id, observed_at DESC, fact_id ASC) WHERE fact_kind = 'incident.record' AND is_tombstone = FALSE AND source_record_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS fact_records_incident_context_timeline_lookup_idx ON fact_records (scope_id, generation_id, (payload->>'provider_incident_id'), (payload->>'created_at'), fact_id ASC) WHERE fact_kind = 'incident.lifecycle_event' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_context_change_services_idx ON fact_records USING GIN (payload jsonb_path_ops) WHERE fact_kind = 'change.record' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_repository_correlation_service_idx ON fact_records ((payload->>'repository_id'), (payload->>'provider'), (payload->>'provider_service_id'), fact_id ASC, generation_id) WHERE fact_kind = 'reducer_incident_repository_correlation' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_record_provider_service_idx ON fact_records ((COALESCE(payload->'service'->>'id', payload->>'service_id', '')), (payload->>'provider'), fact_id ASC, generation_id) WHERE fact_kind = 'incident.record' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_routing_applied_service_idx ON fact_records ((payload->>'provider_object_id'), stable_fact_key, fact_id ASC, generation_id) WHERE fact_kind = 'incident_routing.applied_pagerduty_resource' AND is_tombstone = FALSE AND payload->>'resource_class' = 'service';
CREATE INDEX IF NOT EXISTS fact_records_incident_routing_observed_service_idx ON fact_records ((COALESCE(NULLIF(payload->>'provider_object_id', ''), payload->>'service_id', '')), stable_fact_key, fact_id ASC, generation_id) WHERE fact_kind = 'incident_routing.observed_pagerduty_service' AND is_tombstone = FALSE;
`

const incidentRuntimeFactRecordReadIndexesSQL = `CREATE INDEX IF NOT EXISTS fact_records_service_catalog_operational_link_url_idx ON fact_records ((payload->>'url'), (payload->>'provider'), (payload->>'entity_ref'), fact_id ASC) WHERE fact_kind = 'service_catalog.operational_link' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_kubernetes_correlation_image_lookup_idx ON fact_records ((payload->>'source_digest'), (payload->>'image_ref'), (payload->>'outcome'), fact_id ASC) WHERE fact_kind = 'reducer_kubernetes_correlation' AND is_tombstone = FALSE;
`

const incidentWorkItemFactRecordReadIndexesSQL = `CREATE INDEX IF NOT EXISTS fact_records_work_item_record_key_idx ON fact_records ((payload->>'work_item_key'), fact_id ASC) WHERE fact_kind = 'work_item.record' AND is_tombstone = FALSE;
`

// codeFlowFactRecordReadIndexesSQL indexes the cumulative-active code-flow read
// (query.listActiveCodeFlowFactsSQL, serving POST /api/v0/code/flow/*): it
// filters fact_records by `fact_kind IN (code-flow kinds)` and
// `payload->>'repo_id' = $repo`, joined to the active scope generation.
//
// Without this index the planner can satisfy the fact_kind + scope_id join via
// fact_records_scope_generation_idx, but `payload->>'repo_id'` remains a
// residual heap filter: the read heap-fetches every code-flow fact in every
// scope and discards the non-target rows. Measured on a seeded corpus of
// ~110k code-flow facts, a single-repo read fetched ~91k buffers and removed
// ~108k rows by filter (~68 ms); with this partial index the same read used
// ~2.3k buffers (~8 ms), because the leading `payload->>'repo_id'` expression
// key makes the target repo directly seekable within the code-flow partition.
// The cost is otherwise linear in total corpus code-flow volume rather than the
// target repo's fact count.
//
// The partial predicate deliberately does NOT exclude tombstones: the read's
// ranked_candidates CTE must rank retracted facts alongside live ones to pick
// the newest generation per stable_fact_key, then drops rn=1 tombstones in its
// outer filter. Excluding tombstones here would let an older live fact win the
// ranking over a newer retraction and resurface deleted code-flow evidence.
//
// For this partial index to be usable the read carries a LITERAL
// `fact_kind IN ('code_taint_evidence','code_interproc_evidence','code_dataflow_function')`
// conjunct alongside its parameterized `fact_kind = ANY($1)` filter (see
// query.listActiveCodeFlowFactsSQL). PostgreSQL only matches a partial-index
// predicate it can prove at plan time; under a generic prepared plan it cannot
// prove `$1` is limited to these kinds, so without the literal conjunct the
// planner falls back to fact_records_scope_generation_idx and the old
// all-scope over-fetch. Proven under plan_cache_mode=force_generic_plan: the
// literal-conjunct read uses this index (728 buffers) while the $1-only read
// does not (10,137 buffers).
//
// The kind set in this predicate, the read's literal conjunct, and
// query.codeFlowFactKinds all derive from one canonical source,
// code.FlowReadFactKinds. Cross-package lockstep guards
// (TestFactRecordSchemaIncludesCodeFlowRepoIndex here,
// TestCodeFlowSQLKeepsLiteralKindConjunctForPartialIndex in the query package)
// extract each site's IN(...) list and assert set-equality with that source, so
// adding a code-flow kind cannot land unless this predicate, the read literal,
// and the read's kind selector all cover it — the index can never silently miss
// a queried kind.
const codeFlowFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_code_flow_repo_idx ON fact_records ((payload->>'repo_id'), scope_id, generation_id, fact_id) WHERE fact_kind IN ('code_taint_evidence', 'code_interproc_evidence', 'code_dataflow_function');
`

const supplyChainImpactFactRecordReadIndexesSQL = `
-- #11376: the ecosystem arm of the package-keyed holder read
-- (FindPackageHolderCandidatesQuery). The folded ecosystem expression leads
-- so the requested spellings ride as an Index Cond instead of a heap
-- filter; scope_id and generation_id ride along for the active-generation
-- join. Migration 347 builds it concurrently on existing deployments; the
-- expressions must stay byte-identical to the query predicate or the
-- planner cannot use it.
CREATE INDEX IF NOT EXISTS fact_records_vuln_pkg_eco_scope_gen_active_idx
    ON fact_records (
        ((LOWER(BTRIM(payload->>'ecosystem') COLLATE "C")) COLLATE "default"),
        scope_id,
        generation_id
    )
    WHERE fact_kind = 'vulnerability.affected_package'
      AND is_tombstone = FALSE;

-- #11743: the CPE 2.3 (part:vendor:product) key index backing NVD-to-SBOM
-- arrival-order convergence (FindSBOMProductHolderCandidatesQuery). Migration
-- 374 builds it concurrently on existing deployments; the expression and
-- predicate must stay byte-identical to SBOMComponentCPEProductKeyExpr or the
-- planner cannot prove the partial index under generic plans.
CREATE INDEX IF NOT EXISTS fact_records_sbom_component_cpe_product_idx
    ON fact_records (
        ((CASE
            WHEN strpos(payload->>'cpe', '\') = 0 THEN
                CASE WHEN lower(left(btrim(payload->>'cpe'), 8) COLLATE "C") = 'cpe:2.3:'
                     THEN lower(split_part(btrim(payload->>'cpe'), ':', 3) || ':' || split_part(btrim(payload->>'cpe'), ':', 4) || ':' || split_part(btrim(payload->>'cpe'), ':', 5) COLLATE "C")
                END
            ELSE substring(lower(btrim(payload->>'cpe') COLLATE "C") FROM '^cpe:2\.3:((?:\\.|[^:\\])+:(?:\\.|[^:\\])+:(?:\\.|[^:\\])+):')
        END) COLLATE "default"),
        scope_id,
        generation_id
    )
    WHERE fact_kind = 'sbom.component'
      AND is_tombstone = FALSE
      AND COALESCE(payload->>'cpe', '') <> '';
` + supplyChainImpactForeignMemberTokensFunctionSQL

// SupplyChainImpactForeignMemberTokensFunction is the versioned name of the
// foreign-member token function (#10643 PR 2).
// #nosec G101 -- the constant names a Postgres function or index, not a credential; the word token is the GIN lookup token.
const SupplyChainImpactForeignMemberTokensFunction = "eshu_sci_foreign_member_tokens_v4"

// SupplyChainImpactForeignMemberTokensIndex is the GIN index on
// SupplyChainImpactForeignMemberTokensFunction (#10643 PR 2).
const SupplyChainImpactForeignMemberTokensIndex = "fact_records_sci_foreign_member_tokens_v4_idx"

// supplyChainImpactForeignMemberTokensFunctionSQL is the foreign-member token
// function (#10643 PR 2), function v4 of
// #10643 (retired evidence record). For a finding
// row it returns one token, bucket || ':' || member, for every string the
// jsonb ?| operator matches on
// provenance.advisory_group_members (the string elements of a top-level
// array, the keys of a top-level object, a top-level string scalar) that is
// not the row's own cve_id or advisory_id, and NULL when none remains.
// bucket is strpos('0123456789abcdef', right(fact_id, 1)): 1 to 16 for a
// lower-case hex last character, 0 for any other. The members value is read
// once; missing, JSON null, number and boolean return NULL before any
// subquery (the CASE has no ELSE), which keeps the per-row write cost low.
//
// The function is total: it tokenizes a string only when octet_length is at
// most HolderMemberTokenMaxBytes (1,024 bytes; arbiter ruling 10643m). A GIN
// array_ops entry cannot exceed 2,712 bytes, so an untruncated token of a
// longer member would fail the finding insert ("index row size ... exceeds
// maximum 2712"). It mirrors jsonb ?| for strings up to 1,024 bytes; longer
// strings are not tokenized, and a read whose lookup ids include one uses the
// shipped statement (HolderLookupExceedsTokenBytes). No hash and no
// truncation: either would need a recheck against the payload.
//
// The body is frozen once released: an index is built on it, so altering it
// would leave stored entries that the new body no longer produces. A change
// is a new versioned function, a new index and a new migration, proven again
// with the F1 shape matrix and a whole-fixture identity scan. CREATE OR REPLACE with
// the same body keeps the migration re-runnable; the body digest is pinned
// by TestForeignMemberTokensFunctionIsTheFrozenV4 and, as stored in
// pg_proc, by TestHolderKeyRangeTokenIndexValidFromMigrationsLive.
// Migration 336 applies it on existing deployments.
// #nosec G101 -- the SQL text names a Postgres function or index, not a credential; the word token is the GIN lookup token.
const supplyChainImpactForeignMemberTokensFunctionSQL = `
CREATE OR REPLACE FUNCTION eshu_sci_foreign_member_tokens_v4(p_fact_id text, p_payload jsonb) RETURNS text[]
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT CASE jsonb_typeof(m.v)
    WHEN 'array' THEN (
      SELECT array_agg(DISTINCT o.b || ':' || (e #>> '{}'))
      FROM (SELECT p_payload->>'cve_id' AS c, p_payload->>'advisory_id' AS a,
                   strpos('0123456789abcdef', right(p_fact_id, 1))::text AS b) AS o,
           jsonb_array_elements(m.v) AS e
      WHERE jsonb_typeof(e) = 'string'
        AND octet_length(e #>> '{}') <= 1024
        AND (e #>> '{}') IS DISTINCT FROM o.c
        AND (e #>> '{}') IS DISTINCT FROM o.a)
    WHEN 'object' THEN (
      SELECT array_agg(DISTINCT o.b || ':' || k)
      FROM (SELECT p_payload->>'cve_id' AS c, p_payload->>'advisory_id' AS a,
                   strpos('0123456789abcdef', right(p_fact_id, 1))::text AS b) AS o,
           jsonb_object_keys(m.v) AS k
      WHERE octet_length(k) <= 1024
        AND k IS DISTINCT FROM o.c
        AND k IS DISTINCT FROM o.a)
    WHEN 'string' THEN (
      SELECT CASE WHEN octet_length(z.s) <= 1024
                   AND z.s IS DISTINCT FROM (p_payload->>'cve_id') AND z.s IS DISTINCT FROM (p_payload->>'advisory_id')
                  THEN ARRAY[strpos('0123456789abcdef', right(p_fact_id, 1))::text || ':' || z.s] END
      FROM (SELECT m.v #>> '{}' AS s) AS z)
  END
  FROM (SELECT p_payload #> '{provenance,advisory_group_members}' AS v) AS m
$$;
`

// secretsIAMTrustChainExpansionIndexName is the partial index backing the
// secrets/IAM trust-chain cross-scope expansion read (#12614).
const secretsIAMTrustChainExpansionIndexName = "fact_records_secrets_iam_trust_chain_idx"

// secretsIAMTrustChainFactRecordReadIndexesSQL serves the expansion query in
// secrets_iam_trust_chain_evidence_loader.go. The partial predicate covers
// only the 18 secrets/IAM kinds below with is_tombstone = FALSE, while
// the (observed_at, fact_id) key matches the query's ORDER BY and keyset
// cursor, letting a page start from this index instead of driving a nested
// loop over every active generation through
// fact_records_scope_generation_keyset_idx with the kind
// and payload predicates demoted to heap filters. The index carries no
// INCLUDE columns, because the query selects payload, so no index-only
// scan is possible and extra columns would only widen every entry. The
// kind list must stay in sorted-set lockstep with
// secretsIAMTrustChainExpansionFactKinds, the query's literal IN list, and
// migration 495, which builds the index concurrently on existing
// deployments (TestSecretsIAMTrustChainKindListsMatchExactly enforces
// sorted set equality, not byte identity); drift in any one of them makes
// the index unusable.
// #nosec G101 -- partial-index DDL naming fact kinds, not a credential.
const secretsIAMTrustChainFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_secrets_iam_trust_chain_idx
    ON fact_records (observed_at ASC, fact_id ASC)
    WHERE fact_kind IN (
        'aws_iam_principal',
        'aws_iam_trust_policy',
        'aws_iam_permission_policy',
        'aws_iam_policy_attachment',
        'aws_iam_permission_boundary',
        'gcp_iam_principal',
        'gcp_iam_trust_policy',
        'gcp_iam_permission_policy',
        'k8s_service_account',
        'k8s_workload_identity_use',
        'k8s_gcp_workload_identity_binding',
        'k8s_service_account_token_posture',
        'eks_irsa_annotation',
        'eks_pod_identity_association',
        'vault_auth_role',
        'vault_acl_policy',
        'vault_kv_metadata',
        'secrets_iam_coverage_warning'
    )
      AND is_tombstone = FALSE;
`
