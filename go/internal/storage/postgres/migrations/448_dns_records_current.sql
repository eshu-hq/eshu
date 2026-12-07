-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12224: bounded current-generation read model for materialized multi-cloud
-- DNS records (aws_dns_record, gcp_dns_record, azure_dns_record) consumed by
-- DomainDNSRecordMaterialization and served by GET /api/v0/cloud/dns-records.
--
-- Rows are keyed by (scope_id, generation_id, record_uid) so active-generation
-- reads join cleanly against ingestion_scopes and scope_generations while
-- retries or pending generations replace atomically without mutating an active
-- generation in place. ON DELETE CASCADE removes rows on scope retirement.
CREATE TABLE IF NOT EXISTS dns_records_current (
    record_uid TEXT NOT NULL,
    provider TEXT NOT NULL CHECK (provider IN ('aws', 'gcp', 'azure')),
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL,
    account_id TEXT NOT NULL DEFAULT '',
    region TEXT NOT NULL DEFAULT '',
    hosted_zone_id TEXT NOT NULL DEFAULT '',
    hosted_zone_name TEXT NOT NULL DEFAULT '',
    record_name TEXT NOT NULL DEFAULT '',
    normalized_record_name TEXT NOT NULL DEFAULT '',
    record_type TEXT NOT NULL DEFAULT '',
    ttl BIGINT NULL,
    targets TEXT[] NOT NULL DEFAULT '{}'::text[],
    alias_target_dns_name TEXT NOT NULL DEFAULT '',
    alias_target_hosted_zone_id TEXT NOT NULL DEFAULT '',
    target_cloud_resource_uid TEXT NOT NULL DEFAULT '',
    zone_cloud_resource_uid TEXT NOT NULL DEFAULT '',
    is_fingerprinted BOOLEAN NOT NULL DEFAULT FALSE,
    owning_repo_id TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id, record_uid)
);

CREATE INDEX IF NOT EXISTS dns_records_current_provider_account_type_name_idx
    ON dns_records_current (provider, account_id, record_type, record_name);

CREATE INDEX IF NOT EXISTS dns_records_current_hosted_zone_id_idx
    ON dns_records_current (hosted_zone_id);

CREATE INDEX IF NOT EXISTS dns_records_current_scope_generation_idx
    ON dns_records_current (scope_id, generation_id);

CREATE INDEX IF NOT EXISTS dns_records_current_keyset_idx
    ON dns_records_current (normalized_record_name, record_type, hosted_zone_id, record_uid);

CREATE INDEX IF NOT EXISTS dns_records_current_record_name_idx
    ON dns_records_current (record_name);

CREATE INDEX IF NOT EXISTS dns_records_current_hosted_zone_name_idx
    ON dns_records_current ((lower(trim(trailing '.' from hosted_zone_name))));

CREATE INDEX IF NOT EXISTS dns_records_current_alias_target_dns_name_idx
    ON dns_records_current ((lower(trim(trailing '.' from alias_target_dns_name))))
    WHERE alias_target_dns_name <> '';

CREATE INDEX IF NOT EXISTS dns_records_current_target_cloud_uid_idx
    ON dns_records_current (target_cloud_resource_uid)
    WHERE target_cloud_resource_uid <> '';

CREATE INDEX IF NOT EXISTS dns_records_current_owning_repo_idx
    ON dns_records_current (owning_repo_id)
    WHERE owning_repo_id <> '';

CREATE INDEX IF NOT EXISTS dns_records_current_targets_gin_idx
    ON dns_records_current USING GIN (targets);
