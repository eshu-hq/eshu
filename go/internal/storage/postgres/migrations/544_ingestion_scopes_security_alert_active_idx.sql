-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #9071: partial expression B-tree index on ingestion_scopes for
-- instance-owned active security-alert scope lookups used by
-- storage/postgres/security/alerts/retirement.Reader.RetirementCandidates.
-- Without this index, widening retirement candidate reads beyond configured
-- org-target base scopes to find deleted, renamed, or re-scoped targets
-- owned by an instance would sequentially scan ingestion_scopes.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on ingestion_scopes, never blocking
-- concurrent scope upserts, activations, or alert reads.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ingestion_scopes_security_alert_active_idx
    ON ingestion_scopes ((payload->>'instance_id'), scope_id)
    WHERE collector_kind = 'security_alert'
      AND active_generation_id IS NOT NULL;
