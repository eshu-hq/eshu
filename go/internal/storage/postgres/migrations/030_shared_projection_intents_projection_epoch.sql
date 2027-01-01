-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Track the graph-write projection epoch on completed shared_projection_intents
-- rows so shared projection runners can automatically re-project completed
-- acceptance units when graph-write semantics change without altering upstream
-- intent payloads (Refs #13670). Catalog-only on PostgreSQL 18 (constant
-- NOT NULL DEFAULT 0; zero table rewrite).
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS projection_epoch INTEGER NOT NULL DEFAULT 0;
