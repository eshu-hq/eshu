// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

// fenceIsWinner admits a row only while the Incident still carries the
// row's exact (scope_id, generation_id) fence: the generation that
// materialized the incident the caller read.
const fenceIsWinner = `n.scope_id = row.scope_id AND n.generation_id = row.generation_id`

// findingLock takes the Incident's write lock before any guard property is
// read, mirroring the TRACKED_BY tracking lock, so a concurrent claim
// cannot slip between this statement's guard check and its write.
const findingLock = `SET n._finding_lock = true
REMOVE n._finding_lock
WITH n, row
WHERE `

// claimHeld extends fenceIsWinner: the node still carries this write's
// claim token.
const claimHeld = ` AND n.finding_claim = row.claim`

// matchedReturn returns how many rows reached the end of the statement, as
// the counted-write column.
const matchedReturn = `
RETURN count(n) AS ` + sourcecypher.MatchedCountColumn

// FindingClaimCypher stamps the write's claim token on each Incident that
// carries the row's exact fence, superseding any earlier claim. It returns
// the claimed count.
const FindingClaimCypher = `UNWIND $rows AS row
MATCH (n:Incident {uid: row.uid})
` + findingLock + fenceIsWinner + `
SET n.finding_claim = row.claim` + matchedReturn

// TriggeredByFindingMergeCypher MERGEs one TRIGGERED_BY_FINDING edge per
// flat row, because row is the only map binding a graph write may store.
// Both anchors are MATCHed by their uid constraints and never created.
// scope_id and evidence_source sit in the MERGE pattern as the edge identity
// beside the endpoints; the statement's only SET is the node lock so the
// index-key guard sweep retains its bound-non-key verdict.
// TriggeredByFindingPropsCypher refreshes the remaining edge properties right
// after under the same claim and generation fence.
const TriggeredByFindingMergeCypher = `UNWIND $rows AS row
MATCH (n:Incident {uid: row.uid})
` + findingLock + fenceIsWinner + claimHeld + `
MATCH (f:CloudSecurityFinding {uid: row.finding_uid})
MERGE (n)-[e:TRIGGERED_BY_FINDING {scope_id: row.scope_id, evidence_source: row.evidence_source}]->(f)`

// TriggeredByFindingPropsCypher updates the closed property set on every
// merged TRIGGERED_BY_FINDING edge, one flat row per edge, while the
// Incident still carries the exact generation fence and claim token. The
// row's generation_id is the incident fence, so the generation stamped on
// the edge travels as edge_generation_id. No wall-clock property is
// written, so replays converge.
const TriggeredByFindingPropsCypher = `UNWIND $rows AS row
MATCH (n:Incident {uid: row.uid})
WHERE ` + fenceIsWinner + claimHeld + `
MATCH (n)-[e:TRIGGERED_BY_FINDING {scope_id: row.scope_id, evidence_source: row.evidence_source}]->(f:CloudSecurityFinding {uid: row.finding_uid})
SET e.resolution_method = row.resolution_method,
    e.source_confidence = row.source_confidence,
    e.matched_key = row.matched_key,
    e.matched_field = row.matched_field,
    e.finding_scope_id = row.finding_scope_id,
    e.generation_id = row.edge_generation_id`

// TriggeredByFindingRetractCypher deletes the TRIGGERED_BY_FINDING edges of
// the Incident whose finding left the desired set, under the same fence
// and claim guard. It touches only edges carrying this scope and bridge
// evidence_source, so a tombstoned incident's (scope_id, evidence_source)
// retract stays exact.
const TriggeredByFindingRetractCypher = `UNWIND $rows AS row
MATCH (n:Incident {uid: row.uid})
` + findingLock + fenceIsWinner + claimHeld + `
MATCH (n)-[e:TRIGGERED_BY_FINDING]->(f:CloudSecurityFinding)
WHERE e.scope_id = row.scope_id AND e.evidence_source = row.evidence_source AND NOT f.uid IN row.keep_finding_uids
DELETE e`

// FindingReleaseCypher removes the claim token from each Incident that
// still carries it. A token a later claim replaced is left alone. It
// returns the released count.
const FindingReleaseCypher = `UNWIND $rows AS row
MATCH (n:Incident {uid: row.uid})
` + findingLock + `n.finding_claim = row.claim
REMOVE n.finding_claim` + matchedReturn

// ExactCandidatesCypher reads committed findings by exact finding_arn or
// finding_id via a UNION of two single-property index seeks
// (cloud_security_finding_finding_arn and cloud_security_finding_finding_id),
// ordered deterministically by f.uid ASC before LIMIT $limit.
const ExactCandidatesCypher = `
CALL {
  MATCH (f:CloudSecurityFinding)
  WHERE f.finding_arn IN $keys
  RETURN f
  UNION
  MATCH (f:CloudSecurityFinding)
  WHERE f.finding_id IN $keys
  RETURN f
}
WITH f
ORDER BY f.uid ASC
LIMIT $limit
RETURN f.uid AS uid, coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.finding_arn, '') AS finding_arn,
       coalesce(f.account_id, '') AS account_id,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.first_seen_at, '') AS first_seen_at,
       coalesce(f.last_seen_at, '') AS last_seen_at,
       coalesce(f.is_sample, false) AS is_sample`

// DerivedCandidatesCypher reads the bounded derived pool: one account and
// finding type whose seen window overlaps the incident window, ordered
// deterministically by f.uid ASC before LIMIT $limit. The caller passes UTC
// RFC3339 bounds widened by the derived window; the matcher applies the exact
// ±15 minute rule and the ambiguity rule.
const DerivedCandidatesCypher = `
MATCH (f:CloudSecurityFinding)
WHERE f.account_id = $account_id AND f.finding_type = $finding_type
  AND coalesce(f.last_seen_at, f.first_seen_at, '') >= $window_start
  AND coalesce(f.first_seen_at, f.last_seen_at, '') <= $window_end
WITH f
ORDER BY f.uid ASC
LIMIT $limit
RETURN f.uid AS uid, coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.finding_arn, '') AS finding_arn,
       coalesce(f.account_id, '') AS account_id,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.first_seen_at, '') AS first_seen_at,
       coalesce(f.last_seen_at, '') AS last_seen_at,
       coalesce(f.is_sample, false) AS is_sample`
