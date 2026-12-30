// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import "strings"

// SupplyChainImpactForeignMemberTokensFunction is the versioned name of
// the foreign-member token function (migration 336). It mirrors the root
// schema constant byte for byte.
// #nosec G101 -- the constant names a Postgres function or index, not a credential; the word token is the GIN lookup token.
const SupplyChainImpactForeignMemberTokensFunction = "eshu_sci_foreign_member_tokens_v4"

// SupplyChainImpactCanonicalKeyArgs renders the CONCAT_WS argument list
// that derives canonical_key from a payload expression. It mirrors the
// root winners store helper byte for byte.
func SupplyChainImpactCanonicalKeyArgs(payload, indent string) string {
	return indent + `COALESCE(NULLIF(` + payload + `->>'cve_id', ''), NULLIF(` + payload + `->>'advisory_id', ''), ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'advisory_id', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'package_id', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'purl', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'product_criteria', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'match_criteria_id', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'observed_version', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'requested_range', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'impact_status', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'repository_id', ''),` + "\n" +
		indent + `COALESCE(` + payload + `->>'subject_digest', ''),` + "\n" +
		indent + SupplyChainImpactCanonicalKeyHostExpr(payload)
}

// SupplyChainImpactCanonicalKeyConcat renders the canonical_key CONCAT_WS
// over a payload expression, with its argument lines led by argIndent and
// the closing parenthesis at closeIndent.
func SupplyChainImpactCanonicalKeyConcat(payload, argIndent, closeIndent string) string {
	return `CONCAT_WS('|',` + "\n" +
		SupplyChainImpactCanonicalKeyArgs(payload, argIndent) + "\n" +
		closeIndent + `)`
}

// SupplyChainImpactCanonicalKeyHostExpr renders the host-instance arm of
// the canonical key: subject/host ids from the payload or its provenance
// object when subject_digest is empty.
func SupplyChainImpactCanonicalKeyHostExpr(payload string) string {
	field := func(key string) string {
		prov := `NULLIF((CASE WHEN pg_input_is_valid(` + payload + `->>'provenance', 'jsonb') AND jsonb_typeof((` + payload + `->>'provenance')::jsonb) = 'object' THEN ((` + payload + `->>'provenance')::jsonb)->>'` + key + `' END), '')`
		return `COALESCE(NULLIF(` + payload + `->>'` + key + `', ''), ` + prov + `, '')`
	}
	return `CASE WHEN COALESCE(` + payload + `->>'subject_digest', '') = '' THEN NULLIF(CONCAT_WS(':', ` + field("subject_id") + `, ` + field("host_instance_id") + `), ':') END`
}

// SupplyChainImpactFindingIDCoalesce renders the finding_id fallback over
// a payload expression: the payload finding_id when present, else the
// canonical key.
func SupplyChainImpactFindingIDCoalesce(payload string) string {
	return `COALESCE(` + "\n" +
		`            NULLIF(` + payload + `->>'finding_id', ''),` + "\n" +
		`            ` + SupplyChainImpactCanonicalKeyConcat(payload, "                ", "            ") + "\n" +
		`        )`
}

// SupplyChainImpactPriorityScoreExpr renders the priority_score default
// over a payload expression.
func SupplyChainImpactPriorityScoreExpr(payload string) string {
	return `COALESCE(NULLIF(` + payload + `->>'priority_score', '')::int, 0)`
}

// SupplyChainImpactHasPayloadFindingIDExpr renders the tiebreak flag over
// a payload expression: 1 when the payload carried its own finding_id.
func SupplyChainImpactHasPayloadFindingIDExpr(payload string) string {
	return `CASE WHEN NULLIF(` + payload + `->>'finding_id', '') IS NULL THEN 0 ELSE 1 END`
}

// SupplyChainImpactSuppressionStateExpr renders the suppression_state
// default over a payload expression.
func SupplyChainImpactSuppressionStateExpr(payload string) string {
	return `COALESCE(NULLIF(` + payload + `->>'suppression_state', ''), 'active')`
}

// SupplyChainImpactKnownExploitedFillExpr renders the boolean
// known_exploited payload expression for an alias. It is the single
// source of the expression the projection, the fill, and the winners body
// render.
func SupplyChainImpactKnownExploitedFillExpr(alias string) string {
	return `(COALESCE(` + alias + `.payload->>'known_exploited', 'false') = 'true')`
}

// NonCountingFailureClasses lists the durable failure classes exempt
// from the reducer retry budget, in declaration order. The postgres root
// package registers its derived list here at init; the leaves read it
// through ReducerNonCountingFailureClassPredicateSQL.
var NonCountingFailureClasses []string

// ReducerNonCountingFailureClassPredicateSQL renders the disjunction
// matching any non-counting readiness failure class for the given row
// alias, from the registered NonCountingFailureClasses list.
func ReducerNonCountingFailureClassPredicateSQL(alias string) string {
	predicates := make([]string, 0, len(NonCountingFailureClasses))
	for _, class := range NonCountingFailureClasses {
		predicates = append(predicates, alias+".failure_class = '"+class+"'")
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

// AdvisoryGroupProjectionCause is the reason stamped on every
// advisory_group_projection work item a supply_chain_impact pass admits.
// The claim path surfaces it as the intent's Cause, so a dead letter
// names the winners touch that owed the projection. It is a constant on
// purpose: the group id already rides the entity key, and a per-group
// reason would make the durable cause an unbounded string family.
const AdvisoryGroupProjectionCause = "supply_chain_impact_winners_touch"

// SupplyChainImpactFactWriteStoppedFailureClass classifies a reducer write the
// finding-fact reject trigger refused. It is enrolled in
// nonCountingReducerRetryFailureClasses (queue/reducer/readiness_sql.go): the
// refusal means this pod's image is older than the schema, which a rollout fixes,
// and a counting class would dead-letter every impact intent such a pod claims
// during the roll.
const SupplyChainImpactFactWriteStoppedFailureClass = "supply_chain_impact_fact_write_stopped"

// SupplyChainImpactKnownExploitedFillMarker names the known_exploited backfill
// marker row in supply_chain_impact_finding_supports_backfill. It is shared
// between the root fill driver and the winners TOP-1 readiness guard so both
// read and write the exact same marker name.
const SupplyChainImpactKnownExploitedFillMarker = "supply_chain_impact_known_exploited_fill_v1"
