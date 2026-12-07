-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12219: Multi-cloud identity probe for cloud inventory origin enrichment and
-- multi_cloud_runtime_drift active Terraform state joins.
--
-- listActiveStateResourcesForMultiCloudIdentitiesQuery joins GCP (//... plus
-- normalized Terraform google-provider self_link URLs) and Azure
-- (/subscriptions/... case-folded via lower()) cloud identities against
-- active, non-tombstone managed terraform_state_resource rows. Without this
-- partial expression index, every GCP/Azure inventory admission generation
-- scanned all active terraform_state_resource rows (55,421-55,423 shared
-- buffers under stale stats and 322 scope-generation index loops under fresh
-- stats across 320 state scopes x 3 generations = 23,040 rows).
--
-- Checking attributes.self_link before attributes.id prevents short Terraform
-- GCP resource ids (projects/...) from shadowing canonical Google API
-- self_link URLs, and regexp_replace rewrites
-- https://www.googleapis.com/<svc>/<ver>/<rest> and
-- https://<svc>.googleapis.com/<ver>/<rest> onto CAI //<svc>.googleapis.com/<rest>.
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
                NULLIF(btrim(payload->'attributes'->>'self_link'), ''),
                NULLIF(btrim(payload->'attributes'->>'id'), '')
            )) LIKE '/subscriptions/%'
            THEN lower(COALESCE(
                NULLIF(btrim(payload->'attributes'->>'arn'), ''),
                NULLIF(btrim(payload->'attributes'->>'self_link'), ''),
                NULLIF(btrim(payload->'attributes'->>'id'), '')
            ))
            ELSE regexp_replace(
                regexp_replace(
                    COALESCE(
                        NULLIF(btrim(payload->'attributes'->>'arn'), ''),
                        NULLIF(btrim(payload->'attributes'->>'self_link'), ''),
                        NULLIF(btrim(payload->'attributes'->>'id'), '')
                    ),
                    '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$',
                    '//\1.googleapis.com/\2'
                ),
                '^https://((?!www\.)[a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$',
                '//\1.googleapis.com/\2'
            )
        END
    ))
    WHERE fact_kind = 'terraform_state_resource'
      AND is_tombstone = FALSE
      AND COALESCE(NULLIF(btrim(payload->>'mode'), ''), 'managed') = 'managed'
      AND (
          lower(COALESCE(
              NULLIF(btrim(payload->'attributes'->>'arn'), ''),
              NULLIF(btrim(payload->'attributes'->>'self_link'), ''),
              NULLIF(btrim(payload->'attributes'->>'id'), '')
          )) LIKE '/subscriptions/%'
          OR regexp_replace(
              regexp_replace(
                  COALESCE(
                      NULLIF(btrim(payload->'attributes'->>'arn'), ''),
                      NULLIF(btrim(payload->'attributes'->>'self_link'), ''),
                      NULLIF(btrim(payload->'attributes'->>'id'), '')
                  ),
                  '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$',
                  '//\1.googleapis.com/\2'
              ),
              '^https://((?!www\.)[a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$',
              '//\1.googleapis.com/\2'
          ) LIKE '//%'
      );
