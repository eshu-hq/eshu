-- 488_aws_freshness_triggers_not_before.sql
--
-- Adds not_before to aws_freshness_triggers (#12470). When the workflow
-- coordinator routes a claimed AWS freshness trigger to a component
-- activation and cannot admit a work item this handoff (the activation's
-- target is open in another run, or the rate-limit bucket's triggered run
-- already exists), it returns the trigger to 'queued' with a not_before time
-- instead of marking it handed off. ClaimQueuedTriggers skips a queued row
-- until its claim time reaches not_before, and the StoreTrigger upsert never
-- writes the column, so a burst of deliveries for one freshness key cannot
-- clear the wait.
--
-- The column is nullable with no default, so ADD COLUMN changes only the
-- catalog and rewrites no rows. NULL means claimable now, which is every
-- existing row. IF NOT EXISTS keeps the statement idempotent beside the
-- store's own EnsureSchema DDL, which adds the same column.

ALTER TABLE aws_freshness_triggers ADD COLUMN IF NOT EXISTS not_before TIMESTAMPTZ NULL;
