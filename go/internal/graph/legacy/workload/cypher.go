// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

// The reads below are deliberately single-clause, identity-anchored matches
// with a bound relationship variable. The negative clauses (no instance, a
// scoped twin, only safe relationships) are decided in Go by [Evaluate] over
// these reads, so the readiness check, the dry run, and the pre-delete
// verification share one code path. That also keeps the reads clear of the
// shapes the graph backend pitfalls notes records as unreliable on
// the graph backend (relationship-existence predicates, `EXISTS {}`, `OPTIONAL MATCH`
// with an aggregate); the graph backend was not tested here, by owner direction.

// candidatePageCypher pages the name-only Workload nodes without a
// generation_id, keyset-ordered by id. Both parameters are always bound:
// $after as a string (empty to start) and $limit as an integer.
const candidatePageCypher = `MATCH (w:Workload)
WHERE 'workload:' + w.name = w.id AND w.generation_id IS NULL AND w.id > $after
RETURN w.id AS id, w.name AS name, w.repo_id AS repo_id
ORDER BY w.id
LIMIT $limit`

// candidatesByIDsCypher reads the named nodes that still have the legacy
// shape. $ids is always bound as a non-nil list: `IN null` is null and would
// silently match nothing.
const candidatesByIDsCypher = `MATCH (w:Workload)
WHERE w.id IN $ids AND 'workload:' + w.name = w.id AND w.generation_id IS NULL
RETURN w.id AS id, w.name AS name, w.repo_id AS repo_id
ORDER BY w.id`

// instanceEdgeCypher finds candidates a WorkloadInstance reaches by edge and
// returns the instance fields Evaluate needs to decide whether every
// referencing instance is a verified superseded legacy WorkloadInstance.
const instanceEdgeCypher = `MATCH (i:WorkloadInstance)-[r:INSTANCE_OF]->(w:Workload)
WHERE w.id IN $ids
RETURN DISTINCT w.id AS id,
  i.id AS instance_id,
  i.name AS instance_name,
  i.repo_id AS instance_repo_id,
  i.environment AS instance_environment,
  i.workload_id AS instance_workload_id,
  (i.generation_id IS NOT NULL) AS instance_has_generation`

// instancePropertyCypher finds candidates a WorkloadInstance names in its
// workload_id property, the join the handle resolver uses, along with the
// instance fields needed for superseded-instance verification. It seeks the
// workload_instance_workload_id index.
const instancePropertyCypher = `MATCH (i:WorkloadInstance)
WHERE i.workload_id IN $ids
RETURN DISTINCT i.workload_id AS id,
  i.id AS instance_id,
  i.name AS instance_name,
  i.repo_id AS instance_repo_id,
  i.environment AS instance_environment,
  i.workload_id AS instance_workload_id,
  (i.generation_id IS NOT NULL) AS instance_has_generation`

// twinCypher finds the generation-stamped scoped Workloads among $twin_ids
// and the Repository nodes that DEFINE them. It anchors on the Workload id
// constraint.
const twinCypher = `MATCH (rp:Repository)-[d:DEFINES]->(t:Workload)
WHERE t.id IN $twin_ids AND t.generation_id IS NOT NULL
RETURN t.id AS id, rp.id AS repo_id`

// twinInstanceCypher finds the generation-stamped canonical WorkloadInstances
// among $twin_instance_ids that are linked by INSTANCE_OF to a Workload whose
// id matches ci.workload_id. It anchors on the WorkloadInstance id constraint.
const twinInstanceCypher = `MATCH (ci:WorkloadInstance)-[r:INSTANCE_OF]->(t:Workload)
WHERE ci.id IN $twin_instance_ids AND ci.generation_id IS NOT NULL AND ci.workload_id = t.id
RETURN ci.id AS id, t.id AS workload_id, ci.repo_id AS repo_id`

// relationshipsCypher lists every relationship incident on the candidates.
const relationshipsCypher = `MATCH (w:Workload)-[r]-(o)
WHERE w.id IN $ids
RETURN w.id AS id, type(r) AS type, startNode(r) = w AS outgoing, o.id AS other_id, labels(o) AS other_labels`

// instanceRelationshipsCypher lists every relationship incident on the
// candidate-referencing WorkloadInstance nodes. It anchors on the
// WorkloadInstance id constraint.
const instanceRelationshipsCypher = `MATCH (i:WorkloadInstance)-[r]-(o)
WHERE i.id IN $instance_ids
RETURN i.id AS id, type(r) AS type, startNode(r) = i AS outgoing, o.id AS other_id, labels(o) AS other_labels`

// DeleteNeo4jCypher retires the named legacy Workload nodes and atomically
// co-retires any verified superseded legacy WorkloadInstance nodes that
// reference them. It is Neo4j-only (the only backend tested; see the evidence
// note) and runs as one auto-commit transaction over at most MaxBatch workload
// ids, anchored on the Workload id constraint (`w.id IN $ids`). It does not
// UNWIND the delete.
//
// Lock boundary: it takes the write lock on each named Workload first (a
// marker property set and removed in the same statement, so nothing persists),
// collects the referencing WorkloadInstance nodes via two index/adjacency-
// backed OPTIONAL MATCH clauses into deduplicated `insts`, takes the write
// lock on every `x IN insts`, and only then re-evaluates every retirement
// clause (including two separate NOT EXISTS guards against newly-arrived
// instances outside `insts`). What that guarantees on Neo4j 2026.08.1:
//
//   - A writer that changes `w` or any locked `x IN insts` (a property, a
//     label) holds that node's lock until it commits; this statement waits and
//     then reads the committed value, so the node is kept.
//   - A writer that has created an INSTANCE_OF or any other relationship to
//     `w` or a locked `x` but not yet committed does not hold the node's lock
//     while it runs; both transactions then need the other's lock, and Neo4j
//     aborts one of them with DeadlockDetected. Either outcome is safe: if
//     this statement is aborted nothing is deleted and the transient error is
//     retried, and the retry sees the relationship; if the writer is aborted
//     its relationship never existed.
//   - It does not protect against a writer that touches neither `w`, its
//     locked `insts`, nor their relationships: a new WorkloadInstance created
//     with only a workload_id property naming `w`, a canonical Workload twin
//     losing its DEFINES edge, or a canonical WorkloadInstance twin losing its
//     INSTANCE_OF edge can commit while this statement runs and is not seen.
//     Run retirement in a quiet window, against one reducer pod.
//
// NodesDeleted() reporting caveat: Neo4j's transaction summary counts every
// deleted node in the statement. When a legacy Workload is retired together
// with k verified superseded legacy WorkloadInstance nodes, NodesDeleted()
// returns 1 + k for that workload (so the runner's `deleted` counter can
// exceed the eligible Workload candidate count).
//
// Null review: $ids is always a bound list; a null name, repo_id, environment,
// or twin makes its equality null and `coalesce(..., false)` rejects it; every
// unsafe-relationship subquery wraps its predicate in coalesce so a null
// other-end id counts as unsafe instead of passing. Dynamic label checks use
// `'L' IN labels(o)`, the form the repository's label-predicate gate requires.
const DeleteNeo4jCypher = deleteLockClause + deleteGateClause + deleteActionClause

// deleteLockClause matches the named Workload nodes, takes their write locks,
// collects every referencing WorkloadInstance (by incoming INSTANCE_OF edge or
// by workload_id property) without a Cartesian product into deduplicated
// `insts`, and takes each instance's write lock before any retirement clause
// is evaluated.
const deleteLockClause = `MATCH (w:Workload)
WHERE w.id IN $ids
SET w.__eshu_retire_lock = true
REMOVE w.__eshu_retire_lock
WITH w
OPTIONAL MATCH (ie:WorkloadInstance)-[:INSTANCE_OF]->(w)
WITH w, collect(DISTINCT ie) AS edge_insts
OPTIONAL MATCH (ip:WorkloadInstance)
WHERE ip.workload_id = w.id
WITH w, edge_insts, collect(DISTINCT ip) AS prop_insts
WITH w, edge_insts + [x IN prop_insts WHERE NOT x IN edge_insts] AS insts
FOREACH (x IN insts | SET x.__eshu_retire_lock = true REMOVE x.__eshu_retire_lock)
WITH w, insts
`

// deleteGateClause is every retirement clause, evaluated after all locks are
// held. The legacy-shape clauses join byte for byte (a padded id carries its
// padding, so it still matches); only the twin construction and the
// own-repository/name/environment comparisons trim, exactly as TwinID,
// TwinInstanceID, and Evaluate do in Go. trim() and Go TrimSpace agree on
// ASCII space, tab, LF, and CR by live probe, and the live seed proves space;
// no-break space is out of claim scope.
const deleteGateClause = `WHERE 'workload:' + w.name = w.id
  AND w.generation_id IS NULL
  AND coalesce(trim(w.repo_id) <> '', false)
  AND coalesce(trim(w.name) <> '', false)
  AND coalesce(NOT (trim(w.name) CONTAINS ':'), false)
  AND NOT EXISTS {
    MATCH (i:WorkloadInstance)-[:INSTANCE_OF]->(w)
    WHERE NOT i IN insts
  }
  AND NOT EXISTS {
    MATCH (i:WorkloadInstance)
    WHERE i.workload_id = w.id AND NOT i IN insts
  }
  AND EXISTS {
    MATCH (:Repository {id: trim(w.repo_id)})-[:DEFINES]->(t:Workload {id: 'workload:' + trim(w.repo_id) + ':' + trim(w.name)})
    WHERE t.generation_id IS NOT NULL
      AND ALL(x IN insts WHERE
        coalesce(x.name <> '', false)
        AND coalesce(x.environment <> '', false)
        AND coalesce('workload-instance:' + x.name + ':' + x.environment = x.id, false)
        AND x.generation_id IS NULL
        AND coalesce(trim(x.name) = trim(w.name), false)
        AND coalesce(trim(x.repo_id) <> '', false)
        AND coalesce(trim(x.repo_id) = trim(w.repo_id), false)
        AND (x.workload_id IS NULL OR x.workload_id = '' OR x.workload_id = w.id)
        AND coalesce(trim(x.environment) <> '', false)
        AND coalesce(NOT (trim(x.environment) CONTAINS ':'), false)
        AND EXISTS {
          MATCH (ci:WorkloadInstance {id: 'workload-instance:' + trim(w.repo_id) + ':' + trim(w.name) + ':' + trim(x.environment)})-[:INSTANCE_OF]->(t)
          WHERE ci.generation_id IS NOT NULL
            AND coalesce(trim(ci.repo_id) = trim(w.repo_id), false)
            AND coalesce(ci.workload_id = t.id, false)
        }
        AND NOT EXISTS {
          MATCH (x)-[ir]-(io)
          WHERE NOT (
            (type(ir) = 'INSTANCE_OF' AND startNode(ir) = x AND 'Workload' IN labels(io) AND coalesce(io.id = w.id, false))
            OR (type(ir) = 'DEPLOYMENT_SOURCE' AND startNode(ir) = x AND 'Repository' IN labels(io))
            OR (type(ir) = 'RUNS_ON' AND startNode(ir) = x AND 'Platform' IN labels(io))
          )
        }
      )
  }
  AND NOT EXISTS {
    MATCH (w)-[r]-(o)
    WHERE NOT (
      (type(r) = 'SAME_NAME' AND 'Workload' IN labels(o))
      OR (type(r) = 'DEFINES' AND startNode(r) = o AND 'Repository' IN labels(o) AND coalesce(trim(o.id) = trim(w.repo_id), false))
      OR (type(r) = 'INSTANCE_OF' AND startNode(r) = o AND 'WorkloadInstance' IN labels(o) AND coalesce(o IN insts, false))
    )
  }
`

const deleteActionClause = `FOREACH (x IN insts | DETACH DELETE x)
DETACH DELETE w`

// MaxBatch bounds the ids one detection page or delete statement carries.
const MaxBatch = 100
