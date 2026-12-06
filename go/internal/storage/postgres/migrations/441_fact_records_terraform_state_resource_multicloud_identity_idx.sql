-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12219: Multi-cloud identity probe for cloud inventory origin enrichment and
-- multi_cloud_runtime_drift active Terraform state joins.
--
-- listActiveStateResourcesForMultiCloudIdentitiesQuery joins GCP (//...) and
-- Azure (/subscriptions/... case-folded via lower()) cloud identities against
-- active, non-tombstone managed terraform_state_resource rows. Without this
-- partial expression index, every GCP/Azure inventory admission generation
-- scanned all active terraform_state_resource rows (55,421-55,423 shared
-- buffers under stale stats and 322 scope-generation index loops under fresh
-- stats across 320 state scopes x 3 generations = 23,040 rows).
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode. The schema
-- executor clears an invalid same-name index before retrying a failed build.
-- The expression and predicate MUST stay identical to the LATERAL probe in
-- listActiveStateResourcesForMultiCloudIdentitiesQuery.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_state_resource_multicloud_identity_idx
    ON fact_records ((
        CASE
            WHEN lower(COALESCE(
                NULLIF(btrim(payload->'attributes'->>'arn'), ''),
                NULLIF(btrim(payload->'attributes'->>'id'), ''),
                NULLIF(btrim(payload->'attributes'->>'self_link'), '')
            )) LIKE '/subscriptions/%'
            THEN lower(COALESCE(
                NULLIF(btrim(payload->'attributes'->>'arn'), ''),
                NULLIF(btrim(payload->'attributes'->>'id'), ''),
                NULLIF(btrim(payload->'attributes'->>'self_link'), '')
            ))
            ELSE COALESCE(
                NULLIF(btrim(payload->'attributes'->>'arn'), ''),
                NULLIF(btrim(payload->'attributes'->>'id'), ''),
                NULLIF(btrim(payload->'attributes'->>'self_link'), '')
            )
        END
    ))
    WHERE fact_kind = 'terraform_state_resource'
      AND is_tombstone = FALSE
      AND COALESCE(NULLIF(btrim(payload->>'mode'), ''), 'managed') = 'managed'
      AND (
          lower(COALESCE(
              NULLIF(btrim(payload->'attributes'->>'arn'), ''),
              NULLIF(btrim(payload->'attributes'->>'id'), ''),
              NULLIF(btrim(payload->'attributes'->>'self_link'), '')
          )) LIKE '/subscriptions/%'
          OR COALESCE(
              NULLIF(btrim(payload->'attributes'->>'arn'), ''),
              NULLIF(btrim(payload->'attributes'->>'id'), ''),
              NULLIF(btrim(payload->'attributes'->>'self_link'), '')
          ) LIKE '//%'
      );
