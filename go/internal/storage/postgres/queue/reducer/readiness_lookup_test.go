// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"strings"
	"testing"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// queryHasBoundedReadinessRequirement reports whether the claim query enrolls
// domain in the materialized readiness gate. Since #11941 the gate collapses
// per-keyspace requirements into domain_readiness_gates, and since #12918 the
// claim composes only reducer_claim_readiness_domains, so enrollment is the
// domain row in that CTE; keyspace and phase stay in the signature for the
// per-domain callers that still name the requirement they mean.
func queryHasBoundedReadinessRequirement(query, domain, keyspace, phase string) bool {
	claimShape := strings.Contains(query, "reducer_claim_readiness_domains(") &&
		strings.Contains(query, "('"+domain+"', '"+keyspace+"',")
	blockageShape := strings.Contains(query, "reducer_claim_readiness_requirements(") &&
		strings.Contains(query, "('"+domain+"', '"+keyspace+"', '"+phase+"'")
	return claimShape || blockageShape
}

func queryHasPayloadReadinessLookup(query, workAlias, requirementAlias, phaseAlias string) bool {
	// The batch claim reads both tables through base's 1-to-0/1 LEFT JOINs
	// (with scope_id guarded on readiness_req.domain IS NOT NULL to avoid
	// detoasting non-gated rows); the stale gate and older callers read them
	// in FROM position. Either shape is the same bounded lookup keyed on the
	// same predicates below.
	hasScopeJoin := strings.Contains(query, phaseAlias+".scope_id = "+workAlias+".scope_id") ||
		strings.Contains(query, phaseAlias+".scope_id = CASE WHEN "+requirementAlias+".domain IS NOT NULL THEN "+workAlias+".scope_id END")
	return (strings.Contains(query, "FROM reducer_claim_readiness_domains AS "+requirementAlias) ||
		strings.Contains(query, "JOIN reducer_claim_readiness_domains AS "+requirementAlias)) &&
		(strings.Contains(query, "FROM domain_readiness_gates AS "+phaseAlias) ||
			strings.Contains(query, "JOIN domain_readiness_gates AS "+phaseAlias)) &&
		hasScopeJoin &&
		strings.Contains(query, phaseAlias+".gate_class = "+requirementAlias+".gate_class") &&
		strings.Contains(query, phaseAlias+".ready = TRUE") &&
		strings.Contains(query, "COALESCE(NULLIF("+workAlias+".payload->>'entity_key', ''), "+workAlias+".scope_id)")
}

func queryHasScopePrefixReadinessRequirement(query, domain, keyspace, phase, prefix string) bool {
	return strings.Contains(query, "('"+domain+"', '"+keyspace+"', '"+phase+"', 'scope_prefix', '"+prefix+"')")
}

// queryHasRankOnceRepresentativeReadinessGate verifies the same property
// queryHasPayloadReadinessLookup(query, "same", "same_readiness_req",
// "same_readiness_phase") used to verify for the batch claim query's "same"
// conflict-key representative — that the representative is readiness-gated —
// re-expressed for the rank-once window rewrite (#3624 Track 2) and the
// precomputed-gate rewrite (#10565 step 1). Readiness used to be re-evaluated
// by a second, independent reducerClaimReadinessGateSQL("same",
// "same_readiness_req", "same_readiness_phase") call inside the per-row
// "same" representative picker subquery; the rank-once rewrite computed
// readiness exactly once per row as base.readiness_ok, and #10565 step 1
// computes it from the single shipped gate in 1-to-0/1 LEFT JOIN form in
// base (the predicates this helper checks via
// queryHasPayloadReadinessLookup, with base's own work alias). The downstream
// representative CTEs (reps_ranked, reps) derive from `FROM base WHERE
// readiness_ok`, and the conflict-key representative is the reps.same_rn = 1
// row — there is no separate `same` CTE (the rank-once rewrite removed it), so
// the representative can only ever be a row that already passed the shared
// readiness gate.
func queryHasRankOnceRepresentativeReadinessGate(query, workAlias, requirementAlias, phaseAlias string) bool {
	// The representative is the reps.same_rn = 1 row: the rank-once rewrite has no
	// separate `same` CTE and no correlated same-representative subquery (those
	// were the O(N^2) source #3624 removed). Because reps_ranked derives from
	// `FROM base WHERE readiness_ok`, the representative is readiness-gated once
	// upstream instead of re-checked per candidate row.
	return queryHasPayloadReadinessLookup(query, workAlias, requirementAlias, phaseAlias) &&
		strings.Contains(query, "AS readiness_ok") &&
		strings.Contains(query, "reps_ranked AS MATERIALIZED (") &&
		strings.Contains(query, "FROM base\n") &&
		strings.Contains(query, "WHERE readiness_ok\n") &&
		strings.Contains(query, "reps.same_rn = 1")
}

func TestReducerClaimQueriesUseBoundedReadinessRequirements(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"batch": reducerqueue.ClaimReducerWorkBatchQuery,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, want := range []string{
				"reducer_claim_readiness_domains(",
				"LEFT JOIN reducer_claim_readiness_domains AS readiness_req",
				"LEFT JOIN domain_readiness_gates AS readiness_phase",
				"readiness_phase.scope_id",
				"readiness_phase.ready = TRUE",
				"CASE readiness_req.acceptance_unit_source",
			} {
				if !strings.Contains(query, want) {
					t.Fatalf("claim query missing bounded readiness lookup %q:\n%s", want, query)
				}
			}
			for _, forbidden := range []string{
				"graph_projection_phase_state AS aws_nodes",
				"graph_projection_phase_state AS iam_permission_nodes",
				"graph_projection_phase_state AS ec2_uses_profile_instance_node",
				"graph_projection_phase_state AS sg_rule_nodes",
			} {
				if strings.Contains(query, forbidden) {
					t.Fatalf("claim query still has per-domain readiness predicate %q:\n%s", forbidden, query)
				}
			}
		})
	}
}

func TestReducerClaimReadinessRequirementsCoverMultiPhaseDomains(t *testing.T) {
	t.Parallel()

	requirements := reducerClaimReadinessRequirementsSQL()
	for _, want := range []string{
		"aws_relationship_materialization",
		"iam_can_perform_materialization",
		"kubernetes_correlation_materialization",
		"security_group_rule_uid",
		"security_group_endpoint_uid",
		"ec2_instance_node_materialization:",
		"aws_resource_materialization:",
		"ec2_instance_identity_materialization",
	} {
		if !strings.Contains(requirements, want) {
			t.Fatalf("readiness requirements missing %q:\n%s", want, requirements)
		}
	}
}

func TestReducerStatusBlockagesUseBoundedReadinessRequirements(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"reducer_claim_readiness_requirements AS",
		"JOIN reducer_claim_readiness_requirements AS readiness_req",
		"CASE readiness_req.acceptance_unit_source",
	} {
		if !strings.Contains(reducerConflictBlockageQuery, want) {
			t.Fatalf("status blockage query missing bounded readiness lookup %q:\n%s", want, reducerConflictBlockageQuery)
		}
	}
	for _, forbidden := range []string{
		"security_group_reachability_readiness_blocked AS",
		"ec2_uses_profile_readiness_blocked AS",
		"ec2_block_device_kms_posture_readiness_blocked AS",
		"graph_projection_phase_state AS aws_nodes",
	} {
		if strings.Contains(reducerConflictBlockageQuery, forbidden) {
			t.Fatalf("status blockage query still has per-domain readiness predicate %q:\n%s", forbidden, reducerConflictBlockageQuery)
		}
	}
}
