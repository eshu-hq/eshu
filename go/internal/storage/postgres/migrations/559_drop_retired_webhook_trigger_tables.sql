-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Wave 2 pure-Go excision (seam 6): drop the four retired webhook
-- trigger tables. Webhook intake moved into cmd/ingester and submits
-- AWS, GCP, incident, and GitHub Actions webhooks directly to
-- eshu-workflow over workflow.v1; repository webhooks keep using
-- webhook_triggers. The retired cmd/webhook-intake drain proved zero
-- queued or claimed rows remained in these tables before this
-- migration shipped, and no Go reader or writer for them remains.
--
-- Pure DDL (zero bulk DML): every drop is schema-qualified via
-- current_schema() and catalog-guarded so isolated schemas never
-- resolve through search_path into public and re-apply is a no-op.

DO $migration$
DECLARE
    v_schema TEXT := current_schema();
BEGIN
    IF to_regclass(format('%I.aws_freshness_triggers', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.aws_freshness_triggers', v_schema);
    END IF;

    IF to_regclass(format('%I.gcp_freshness_triggers', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.gcp_freshness_triggers', v_schema);
    END IF;

    IF to_regclass(format('%I.incident_freshness_triggers', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.incident_freshness_triggers', v_schema);
    END IF;

    IF to_regclass(format('%I.cicd_actions_deliveries', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.cicd_actions_deliveries', v_schema);
    END IF;
END;
$migration$;
