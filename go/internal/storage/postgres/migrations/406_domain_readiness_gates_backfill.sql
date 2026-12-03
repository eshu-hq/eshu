-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11941: idempotent backfill of domain_readiness_gates from pre-existing
-- graph_projection_phase_state rows.
--
-- Split from migration 405 per #7961 so table-locking DDL and bulk DML never
-- share one migration transaction. The triggers installed by 405 already
-- maintain every live insert/update/delete; this backfill OR-merges any rows
-- committed before 405 in deterministic COLLATE "C" key order and is safe to
-- replay.

INSERT INTO domain_readiness_gates (
    scope_id, generation_id, gate_class, gate_unit_id,
    satisfied_mask, required_mask, updated_at
)
SELECT agg.scope_id, agg.generation_id, agg.gate_class, agg.gate_unit_id,
       agg.add_mask, agg.required_mask, NOW()
FROM (
    SELECT r.scope_id,
           r.generation_id,
           b.gate_class,
           b.gate_unit_id,
           bit_or(b.req_bit) AS add_mask,
           max(b.required_mask) AS required_mask
    FROM graph_projection_phase_state AS r
    CROSS JOIN LATERAL domain_readiness_gate_bits(
        r.scope_id, r.acceptance_unit_id, r.source_run_id,
        r.generation_id, r.keyspace, r.phase
    ) AS b
    WHERE r.source_run_id = r.generation_id
      AND r.phase = 'canonical_nodes_committed'
    GROUP BY r.scope_id, r.generation_id, b.gate_class, b.gate_unit_id
) AS agg
ORDER BY agg.scope_id COLLATE "C",
         agg.generation_id COLLATE "C",
         agg.gate_class COLLATE "C",
         agg.gate_unit_id COLLATE "C"
ON CONFLICT (scope_id, generation_id, gate_class, gate_unit_id) DO UPDATE
SET satisfied_mask = domain_readiness_gates.satisfied_mask | EXCLUDED.satisfied_mask,
    required_mask  = EXCLUDED.required_mask,
    updated_at     = NOW();
