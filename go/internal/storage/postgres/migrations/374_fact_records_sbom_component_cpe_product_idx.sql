-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11743: partial expression index backing NVD-to-SBOM arrival-order
-- convergence (FindSBOMProductHolderCandidatesQuery in
-- storage/postgres/supply_chain_impact_package_holders.go). Indexes active
-- sbom.component rows carrying a non-empty CPE 2.3 string by their lowercase
-- (part:vendor:product) product key, then (scope_id, generation_id) for the
-- active-generation join. The fast CASE branch uses split_part when no
-- backslash escape is present (~4.6x lower write cost than regex-only) and
-- falls back to POSIX regex extraction only on escaped colons. Single
-- statement: a concurrent build cannot run inside a transaction block.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_sbom_component_cpe_product_idx
    ON fact_records (
        ((CASE
            WHEN strpos(payload->>'cpe', '\') = 0 THEN
                CASE WHEN lower(left(btrim(payload->>'cpe'), 8) COLLATE "C") = 'cpe:2.3:'
                     THEN lower(split_part(btrim(payload->>'cpe'), ':', 3) || ':' || split_part(btrim(payload->>'cpe'), ':', 4) || ':' || split_part(btrim(payload->>'cpe'), ':', 5) COLLATE "C")
                END
            ELSE substring(lower(btrim(payload->>'cpe') COLLATE "C") FROM '^cpe:2\.3:((?:\\.|[^:\\])+:(?:\\.|[^:\\])+:(?:\\.|[^:\\])+):')
        END) COLLATE "default"),
        scope_id,
        generation_id
    )
    WHERE fact_kind = 'sbom.component'
      AND is_tombstone = FALSE
      AND COALESCE(payload->>'cpe', '') <> '';
