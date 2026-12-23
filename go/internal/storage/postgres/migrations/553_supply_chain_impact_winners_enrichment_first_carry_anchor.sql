-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- 553_supply_chain_impact_winners_enrichment_first_carry_anchor.sql (#13189):
-- freeze the enrichment generation anchor at stamp time beside first_carried_at
-- on supply_chain_impact_winners_enrichment_first_carry (migration 359).
--
-- Before this migration, arrival-to-rescore lag joined the frozen
-- first_carried_at stamp against the winner row's current evidence_fact_ids.
-- When a subsequent same-value KEV or EPSS re-sync rewrote the winner with a
-- newer generation while keeping value_identity unchanged, the live join moved
-- T_ingest forward past the frozen first_carried_at (producing negative lags /
-- carried-before-ingest exclusions) or lost T_ingest when older generations
-- were pruned. Storing (anchor_generation_id, anchor_ingested_at,
-- anchor_fact_id) once per value episode freezes T_ingest alongside
-- first_carried_at.
--
-- Catalog-only single ALTER TABLE: three nullable columns with no defaults, no
-- backfill, no CHECK constraints, no foreign keys, and no secondary indexes.
-- Pre-553 rows keep NULL anchor columns until their next value flip, and an
-- older binary executing the 4-column INSERT continues to succeed leaving the
-- three anchor columns NULL. Numbered 553 (552 is held by #13180; 359 stays
-- byte-identical per #7002).

ALTER TABLE supply_chain_impact_winners_enrichment_first_carry
    ADD COLUMN IF NOT EXISTS anchor_generation_id TEXT,
    ADD COLUMN IF NOT EXISTS anchor_ingested_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS anchor_fact_id TEXT;

COMMENT ON TABLE supply_chain_impact_winners_enrichment_first_carry IS
    '#11466/#13189: earliest durable resweep instant per winners canonical key and enrichment source at which the winners-visible row carried the stamped value, paired with the stamp-time enrichment generation anchor frozen once per value episode by the resweep carry writer.';

COMMENT ON COLUMN supply_chain_impact_winners_enrichment_first_carry.anchor_generation_id IS
    '#13189: scope_generations.generation_id of the winner''s selected enrichment fact when value_identity was first carried; NULL for anchorless values (such as cisa_kev:false) and pre-553 rows until their next value flip.';

COMMENT ON COLUMN supply_chain_impact_winners_enrichment_first_carry.anchor_ingested_at IS
    '#13189: scope_generations.ingested_at frozen at stamp time for anchor_generation_id so later same-value re-ingests or generation pruning cannot shift T_ingest; NULL for anchorless values and pre-553 rows until their next value flip.';

COMMENT ON COLUMN supply_chain_impact_winners_enrichment_first_carry.anchor_fact_id IS
    '#13189: fact_records.fact_id of the winner''s selected enrichment fact (vulnerability.epss_score or vulnerability.known_exploited) that anchored first_carried_at; NULL for anchorless values and pre-553 rows until their next value flip.';
