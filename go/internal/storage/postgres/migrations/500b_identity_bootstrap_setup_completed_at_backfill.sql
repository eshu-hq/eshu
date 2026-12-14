-- 500b_identity_bootstrap_setup_completed_at_backfill.sql
--
-- Split from 500_identity_bootstrap_setup_completed_at.sql per #7961 so
-- table-locking DDL and DML never share a file. Idempotently backfills
-- setup_completed_at from consumed_at on pre-existing deployments whose
-- bootstrap credential was already consumed, keeping upgraded instances
-- permanently sealed (issue #12776, epic #12773).

UPDATE identity_bootstrap_credentials
SET setup_completed_at = consumed_at
WHERE consumed_at IS NOT NULL
  AND setup_completed_at IS NULL;
