-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12444: narrow satellite read model holding every cloud management-origin
-- evidence candidate (identity uid/raw legs and tfstate scan/arn/multi-cloud
-- legs) so count_cloud_resources and list_cloud_resources can resolve
-- management_origin without reading fact_records once the materializer
-- marker exists. Query-time active-generation and caller-grant checks stay
-- in the readers; this table is grant-free candidate storage.
CREATE TABLE IF NOT EXISTS cloud_resource_origin_inputs (
    leg               TEXT NOT NULL CHECK (leg IN
        ('identity_uid', 'identity_raw', 'tfstate_scan', 'tfstate_arn', 'tfstate_mc')),
    match_key         TEXT NOT NULL,
    fact_id           TEXT NOT NULL,
    scope_id          TEXT NOT NULL,
    generation_id     TEXT NOT NULL,
    management_origin TEXT,
    config_repo_id    TEXT NOT NULL DEFAULT '',
    observed_at       TIMESTAMPTZ NOT NULL,
    is_tombstone      BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at        TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (leg, fact_id),
    CHECK ((leg IN ('identity_uid', 'identity_raw')) = (management_origin IS NOT NULL))
);
