-- 500_identity_bootstrap_setup_completed_at.sql
--
-- Adds the permanent setup_completed_at seal on identity_bootstrap_credentials
-- (issue #12776, epic #12773). Once first-run setup completes,
-- setup_completed_at is recorded and never cleared by
-- `eshu admin reset-initial-credential` (which only rotates the local admin
-- password and MFA recovery code). Only the explicit, env-gated, audited
-- `eshu admin reopen-setup --confirm` CLI clears setup_completed_at.
--
-- Locking (#7961): DDL only. The idempotent backfill for pre-existing consumed
-- rows lives in 500b_identity_bootstrap_setup_completed_at_backfill.sql so no
-- table lock is held through DML.

ALTER TABLE identity_bootstrap_credentials
    ADD COLUMN IF NOT EXISTS setup_completed_at TIMESTAMPTZ NULL;
