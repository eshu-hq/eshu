// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package factimpact is the supply-chain impact active-evidence branch
// catalog (#8880). One Go table generates every id-resolution statement
// FactStore.ListActiveSupplyChainImpactFacts issues, the fact_records index
// each statement plans on, the foreign-key guard predicate, and the text of
// migrations 217 to 229 and 405, so the statements, the index predicates, and
// the migrations cannot disagree.
//
// The catalog replaces one statement that walked every active generation's
// facts on every 500-row page. Every anchored branch derives its
// fact.domain_family partition-pruning predicate from
// facts.DomainFamilyForFactKind (#13035), reads fact_records only through a
// key-leading or kind-partial anchor in a MATERIALIZED candidate CTE, applies
// the pre-#8880 active-generation join once per distinct (scope, generation)
// pair, and returns (fact_id, fact_kind). The sole exception is file_repo_id
// (#11990), which runs a recursive loose index scan (repo_scopes) over
// fact_records_jsts_reachability_repo_file_idx (with fact.domain_family =
// 'code' on all three fact_records subqueries), resolves active generations in
// a MATERIALIZED active_pairs CTE, and probes all three leading columns
// (payload->>'repo_id', scope_id, generation_id) to skip retained superseded
// generations. The loader dedupes and orders the IDs in Go and fetches payloads
// by composite primary key (domain_family, fact_id) grouped per domain_family.
// Post-cutover rollout precondition: /readyz requires migration
// 524_fact_records_partition_cutover.sql (NOT NULL domain_family on the 8-leaf
// LIST-partitioned fact_records table, zero NULL rows; see
// schema_bootstrap_files_test.go and fact_key_partition_index_schema_test.go).
//
// Kinds are classed by the #8880 census (Kinds): growth kinds get one key
// probe per contract-carried key, with every other key cell routed to the
// foreign-key guard; bounded kinds get one full-filter statement; file gets
// the JS/TS repo_id probe and a resolved-scope probe. The one exception is
// reducer_kubernetes_correlation (#13543), which joined after the retired
// statement: its exact source_digest and ambiguous candidate_source_digests
// arms are both served by dedicated probes on the existing image lookup
// index, and it carries no guard arm, so GuardPredicate stays identical to
// the baseline leaf guard indexes. The union over every statement the
// loader issues equals the pre-#8880 row set plus those Kubernetes rows;
// the live differential in the parent package pins that against the frozen
// statement.
//
// The package is a leaf: it imports no storage package and runs no SQL.
package factimpact
