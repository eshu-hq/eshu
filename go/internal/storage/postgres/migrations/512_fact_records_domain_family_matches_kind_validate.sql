-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR3a: validate the additive NOT VALID CHECK constraint
-- fact_records_domain_family_matches_kind_chk (installed by 506) ahead of
-- the PR3b writer cutover. Validation needs no backfill convergence: the
-- constraint permits domain_family IS NULL, so residual NULL rows validate
-- cleanly.
--
-- Lock profile: VALIDATE CONSTRAINT scans fact_records while taking only
-- SHARE UPDATE EXCLUSIVE, so it never blocks concurrent collector inserts,
-- reducer reads, or writer updates on live deployments.
--
-- NULL safety: the constraint permits domain_family IS NULL, so validating
-- stays safe while eshu-extracted-api still writes NULL rows. Mismatched
-- (fact_kind, domain_family) pairs keep failing closed with SQLSTATE 23514.
ALTER TABLE fact_records
    VALIDATE CONSTRAINT fact_records_domain_family_matches_kind_chk;
