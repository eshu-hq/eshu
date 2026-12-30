-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Ordered keyset index for provider-filtered GET /api/v0/cloud/dns-records
-- (eshu-hq/eshu#13544, eshu-hq/eshu-api#929). Covering (scope_id, generation_id)
-- lets the active-generation EXISTS semi-join filter stale rows without heap
-- fetches while preserving exact keyset order across scopes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS dns_records_current_provider_keyset_idx
    ON dns_records_current (provider, normalized_record_name, record_type, hosted_zone_id, record_uid)
    INCLUDE (scope_id, generation_id);
