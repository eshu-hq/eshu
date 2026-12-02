-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: one-shot cleanup of any pre-existing changed_since_* ledger orphans
-- left behind before migration 400 installed ingestion_scopes_changed_since_cleanup.
-- Kept in its own file apart from CREATE TRIGGER per the #7961 lock-shape gate.

DELETE FROM changed_since_link_deltas AS target
WHERE NOT EXISTS (
    SELECT 1 FROM ingestion_scopes AS scope WHERE scope.scope_id = target.scope_id
);

DELETE FROM changed_since_link_bucket_counts AS target
WHERE NOT EXISTS (
    SELECT 1 FROM ingestion_scopes AS scope WHERE scope.scope_id = target.scope_id
);

DELETE FROM changed_since_links AS target
WHERE NOT EXISTS (
    SELECT 1 FROM ingestion_scopes AS scope WHERE scope.scope_id = target.scope_id
);

DELETE FROM changed_since_key_state AS target
WHERE NOT EXISTS (
    SELECT 1 FROM ingestion_scopes AS scope WHERE scope.scope_id = target.scope_id
);

DELETE FROM changed_since_activations AS target
WHERE NOT EXISTS (
    SELECT 1 FROM ingestion_scopes AS scope WHERE scope.scope_id = target.scope_id
);

DELETE FROM changed_since_scope_cursor AS target
WHERE NOT EXISTS (
    SELECT 1 FROM ingestion_scopes AS scope WHERE scope.scope_id = target.scope_id
);
