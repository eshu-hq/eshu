-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Partitioned active fact_kind read index parent for the generic FactReader
-- port (eshu-hq/eshu#13745, Refs #13643). ON ONLY is metadata-only: the
-- parent starts invalid until every domain_family leaf is built concurrently
-- (009-016) and attached (017). CREATE INDEX CONCURRENTLY cannot run on a
-- partitioned parent.
CREATE INDEX IF NOT EXISTS fact_records_active_fact_kind_idx
    ON ONLY fact_records (domain_family, fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;
