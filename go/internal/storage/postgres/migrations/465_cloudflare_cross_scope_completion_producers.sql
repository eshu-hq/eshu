-- #12303: admit gcp_resource_materialization and cloudflare_resource_materialization
-- as cross-scope completion producer domains on installs that already applied
-- migration 120 (which itself converged 093/112's seven-domain baseline).
--
-- Mirrors 112 and 120: fresh bootstraps that have not yet run this file still
-- see the earlier CHECK/trigger definition, so the guards below converge them
-- once and no-op on every boot after. New-path ACKs bump
-- cross_scope_completion_ack_epoch directly and emit into
-- cross_scope_completion_events in the same statement; the rolling-upgrade
-- fallback trigger fires only when an older writer leaves the epoch unchanged.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'cross_scope_completion_events_producer_domain_check'
          AND conrelid = 'cross_scope_completion_events'::regclass
          AND (
              pg_get_constraintdef(oid) NOT LIKE '%cloudflare_resource_materialization%'
              OR pg_get_constraintdef(oid) NOT LIKE '%gcp_resource_materialization%'
          )
    ) THEN
        ALTER TABLE cross_scope_completion_events
            DROP CONSTRAINT cross_scope_completion_events_producer_domain_check;
        ALTER TABLE cross_scope_completion_events
            ADD CONSTRAINT cross_scope_completion_events_producer_domain_check
            CHECK (producer_domain IN ('aws_resource_materialization', 'ci_cd_run_correlation', 'cloudflare_resource_materialization', 'code_function_summary', 'container_image_identity', 'gcp_resource_materialization', 'iam_can_perform_materialization', 'workload_cloud_relationship_materialization', 'workload_materialization')) NOT VALID;
        ALTER TABLE cross_scope_completion_events
            VALIDATE CONSTRAINT cross_scope_completion_events_producer_domain_check;
    END IF;
    IF EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'cross_scope_completion_events_producer_domain_check'
          AND conrelid = 'cross_scope_completion_events'::regclass
          AND NOT convalidated
    ) THEN
        ALTER TABLE cross_scope_completion_events
            VALIDATE CONSTRAINT cross_scope_completion_events_producer_domain_check;
    END IF;
    IF EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgname = 'fact_work_items_cross_scope_completion'
          AND tgrelid = 'fact_work_items'::regclass
          AND NOT tgisinternal
          AND (
              pg_get_triggerdef(oid) NOT LIKE '%cloudflare_resource_materialization%'
              OR pg_get_triggerdef(oid) NOT LIKE '%gcp_resource_materialization%'
          )
    ) THEN
        DROP TRIGGER fact_work_items_cross_scope_completion ON fact_work_items;
        CREATE TRIGGER fact_work_items_cross_scope_completion
        AFTER UPDATE OF status ON fact_work_items
        FOR EACH ROW
        WHEN (
            OLD.stage = 'reducer'
            AND NEW.stage = 'reducer'
            AND OLD.domain = NEW.domain
            AND NEW.domain IN ('aws_resource_materialization', 'ci_cd_run_correlation', 'cloudflare_resource_materialization', 'code_function_summary', 'container_image_identity', 'gcp_resource_materialization', 'iam_can_perform_materialization', 'workload_cloud_relationship_materialization', 'workload_materialization')
            AND OLD.status IN ('claimed', 'running')
            AND NEW.status = 'succeeded'
            AND OLD.cross_scope_completion_ack_epoch = NEW.cross_scope_completion_ack_epoch
        )
        EXECUTE FUNCTION enqueue_cross_scope_completion_event();
    END IF;
END
$$;
