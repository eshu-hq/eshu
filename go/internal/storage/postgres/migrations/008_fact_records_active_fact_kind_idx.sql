-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Partitioned active fact_kind read index for the generic FactReader port
-- (eshu-hq/eshu#13745, Refs #13643). Declarative rule packs read active facts
-- by fact_kind across scopes; until now every such reader needed its own
-- partial index. One index, led by fact_kind and ordered by the keyset the
-- reader pages on (fact_kind, scope_id, generation_id, observed_at, fact_id),
-- serves them all. is_tombstone = FALSE is part of the predicate, so the
-- reader's literal is_tombstone = FALSE filter is what makes it eligible.
--
-- Shape: the parent index is created ON ONLY (instant, starts invalid), each
-- of the eight domain_family leaves gets its own build, and each leaf index
-- is attached to the parent. This is the shape 001_baseline.sql already uses
-- for fact_records_scope_generation_idx. CREATE INDEX CONCURRENTLY cannot
-- run on a partitioned parent and cannot run inside this multi-statement
-- migration, so each leaf build takes SHARE on its leaf and blocks that
-- leaf's writers until the migration commits. Every statement is idempotent:
-- a re-run builds nothing and attaches nothing already attached.
CREATE INDEX IF NOT EXISTS fact_records_active_fact_kind_idx
    ON ONLY fact_records (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_cloud_infra_active_fact_kind_idx
    ON fact_records_cloud_infra (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_cloud_infra_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_cloud_infra_active_fact_kind_idx; END IF; END $migration$;

CREATE INDEX IF NOT EXISTS fact_records_code_active_fact_kind_idx
    ON fact_records_code (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_code_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_code_active_fact_kind_idx; END IF; END $migration$;

CREATE INDEX IF NOT EXISTS fact_records_documentation_active_fact_kind_idx
    ON fact_records_documentation (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_documentation_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_documentation_active_fact_kind_idx; END IF; END $migration$;

CREATE INDEX IF NOT EXISTS fact_records_identity_secrets_active_fact_kind_idx
    ON fact_records_identity_secrets (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_identity_secrets_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_identity_secrets_active_fact_kind_idx; END IF; END $migration$;

CREATE INDEX IF NOT EXISTS fact_records_kubernetes_runtime_active_fact_kind_idx
    ON fact_records_kubernetes_runtime (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_kubernetes_runtime_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_kubernetes_runtime_active_fact_kind_idx; END IF; END $migration$;

CREATE INDEX IF NOT EXISTS fact_records_operations_active_fact_kind_idx
    ON fact_records_operations (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_operations_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_operations_active_fact_kind_idx; END IF; END $migration$;

CREATE INDEX IF NOT EXISTS fact_records_reducer_derived_active_fact_kind_idx
    ON fact_records_reducer_derived (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_reducer_derived_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_reducer_derived_active_fact_kind_idx; END IF; END $migration$;

CREATE INDEX IF NOT EXISTS fact_records_supply_chain_active_fact_kind_idx
    ON fact_records_supply_chain (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;

DO $migration$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent = 'fact_records_active_fact_kind_idx'::regclass AND inhrelid = 'fact_records_supply_chain_active_fact_kind_idx'::regclass) THEN ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_supply_chain_active_fact_kind_idx; END IF; END $migration$;
