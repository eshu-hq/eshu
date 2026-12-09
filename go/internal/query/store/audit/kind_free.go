// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import "strings"

// Kind-free reads (R2 of the arbiter ruling on
// operator.delta_union_completeness.check, #10880). A fact_records read that
// restricts no fact_kind reads every kind, so it reads both the collector and
// the reducer store. The classifier attributes both tokens only to a pinned
// read: an unpinned read with no resolvable kind stays unresolved, so a kind
// predicate the classifier cannot see never turns into a silent pass.

// kindFreeRead pins one fact_records read that restricts no kind on purpose.
type kindFreeRead struct {
	// statement is a whitespace-normalized fragment that identifies the
	// statement, as normalizeSpace writes it. It is matched against the
	// masked statement, so it holds SQL only: no comment and no string
	// literal content.
	statement string
	// alias is the fact_records alias that carries no kind predicate; the
	// kind canary accepts it in a statement where the pin applied.
	alias string
	// reason says why the read needs rows of every kind.
	reason string
}

// kindFreeReads is the pinned list of kind-free reads. Each entry needs a
// reason, and the kind canary fails on an entry no probe exercises.
var kindFreeReads = []kindFreeRead{
	{
		// storage/postgres/delta_union_completeness.go, deltaUnionActiveFactsQuery.
		statement: "scope_generations AS g USING (scope_id, generation_id)",
		alias:     "fr",
		reason: "The delta-union completeness check compares the ACTIVE fact set to the graph and needs rows " +
			"of every fact kind of the wanted generations (assembleDeltaUnionScope in " +
			"apilib/admin/deltaunion_expectations.go), so its fact read carries no kind predicate.",
	},
	// platform_impact.cloud_resource_list (#11212 lane L4): the list read
	// buildCloudResourceIdentityListQuery builds
	// (query/cloud_resource_list_store.go:315-345). The fragment is the
	// AppSync exclusion that closes that statement's source-fact subquery, as
	// the masked statement spells it: each string literal masked to x
	// characters of its length ('resource_type' is 13, 'aws_appsync_api_key'
	// 19, 'data_type' 9). The two sibling builders of the same store
	// (runtime digest, candidate inventory) carry no such exclusion, so the
	// pin applies to the list read alone.
	{
		statement: "AND fact.payload->>'xxxxxxxxxxxxx' IS DISTINCT FROM 'xxxxxxxxxxxxxxxxxxx' " +
			"AND fact.payload->>'xxxxxxxxx' IS DISTINCT FROM 'xxxxxxxxxxxxxxxxxxx' LIMIT 1 ), FALSE)",
		alias: "fact",
		reason: "the owner-ledger liveness check re-reads the owner row's source fact by fact_id " +
			"(fact.fact_id = owner.winning_row->>'source_fact_id', cloud_resource_list_store.go:338) " +
			"to prove it is live in an active generation and visible to the caller; the fact id alone " +
			"names the row, so the read restricts no kind",
	},
	// platform_impact.cloud_resource_list (#12419, #12438): set-based JOIN
	// summary read buildCloudResourceSummaryQueryWithMatches
	// (query/cloud_runtime_drift_store.go) replaces the correlated SubPlan
	// with an active_generations JOIN while keeping the exact source_fact_id
	// liveness check and AppSync exclusion. Since #12438 this builder is the
	// pre-marker fallback: once the owner-stamp backfill marker exists the
	// stamped sibling proves liveness from winning_row stamps and reads no
	// fact_records for it, so it needs no pin; this pin covers only the
	// legacy statement the marker-absent pass still emits.
	{
		statement: "ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id " +
			"WHERE owner.winning_row->>'xxxxxxxxxxxxx' IS NOT NULL " +
			"AND owner.winning_row->>'xxxxxxxxxxxxx' <> 'xxxxxxxxxxxxxxxxxxx'",
		alias: "fact",
		reason: "the legacy (pre-#12438-marker) set-based cloud resource summary joins graph_node_owner to its source fact by fact_id " +
			"(fact.fact_id = owner.winning_row->>'source_fact_id') and active_generations to prove liveness " +
			"and authorization without a correlated SubPlan; the fact id alone names the row, so the read restricts no kind",
	},
	// platform_impact.cloud_resource_list (#12419, #12438): LATERAL source-fact
	// liveness probe used by the legacy owning-repo summary batch builder
	// (buildCloudResourceOwningRepoSummaryBatchQuery, the pre-marker
	// fallback; the stamped sibling probes ingestion_scopes by the row's
	// stamps instead) and buildCloudResourceOriginListQueryWithMatches
	// (management_origin=observed, list path, unchanged by #12438)
	// to preserve owner index order while proving active source-fact liveness.
	{
		statement: "AND fact.payload->>'xxxxxxxxxxxxx' IS DISTINCT FROM 'xxxxxxxxxxxxxxxxxxx' " +
			"AND fact.payload->>'xxxxxxxxx' IS DISTINCT FROM 'xxxxxxxxxxxxxxxxxxx' LIMIT 1 ) AS src_ok ON TRUE",
		alias: "fact",
		reason: "the index-ordered cloud resource liveness probe re-reads the owner row's source fact by fact_id " +
			"(fact.fact_id = owner.winning_row->>'source_fact_id') inside a LIMIT 1 LATERAL; the fact id alone " +
			"names the row, so the read restricts no kind",
	},
}

// everyKindEvidence marks the evidence of a pinned kind-free read.
const everyKindEvidence = " [no fact_kind restriction: every kind]"

// normalizeSpace collapses every run of whitespace in sql to one space.
func normalizeSpace(sql string) string { return strings.Join(strings.Fields(sql), " ") }

// pinnedKindFree reports whether one of pins identifies the masked statement
// and every fact_kind word in it sits in a projection, so the statement names
// no kind and restricts none. Matching the masked text keeps a fragment that
// appears only in a comment or a string literal from applying the pin. The
// caller has already found no read kind and no kind problem; a fact_kind word
// in a WHERE or ON clause (a cast, a COLLATE, any form the classifier cannot
// read) keeps the read unresolved, pinned or not.
func pinnedKindFree(pins []kindFreeRead, masked string) bool {
	for _, loc := range factKindWord.FindAllStringIndex(masked, -1) {
		if !inProjection(masked, kindColumnStart(masked, loc[0])) {
			return false
		}
	}
	normalized := normalizeSpace(masked)
	for _, pin := range pins {
		if strings.Contains(normalized, pin.statement) {
			return true
		}
	}
	return false
}

// noKindReason is the unresolved reason for a fact_records read with no
// resolvable kind. It names the two ways out.
const noKindReason = "fact_records read with no resolvable fact_kind; add a kind predicate, " +
	"or, when the read needs rows of every kind, pin it in kindFreeReads with a reason"
