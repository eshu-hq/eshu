-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Partitioned active fact_kind read index parent without leading constant
-- domain_family (eshu-hq/eshu#13789, Refs #13745). Leading on fact_kind avoids
-- the constant-partition-key correlation=1.0 trap in PostgreSQL 18
-- btcostestimate, while keeping domain_family IN (all 8 families) in the
-- partial predicate prevents legacy queries without a domain_family predicate
-- from selecting this index over narrower partial expression indexes under
-- stale statistics. ON ONLY is metadata-only: the parent starts invalid until
-- every leaf is built concurrently (020-027) and attached (028).
CREATE INDEX IF NOT EXISTS fact_records_active_fact_kind_idx
    ON ONLY fact_records (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE
      AND domain_family IN (
          'code', 'documentation', 'cloud_infra', 'identity_secrets',
          'kubernetes_runtime', 'supply_chain', 'operations', 'reducer_derived'
      );
