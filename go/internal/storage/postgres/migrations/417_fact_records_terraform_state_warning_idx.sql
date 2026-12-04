-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12029: terraformStateRecentWarningsQuery reads terraform_state_warning facts
-- across both active and superseded generations (generation-blind contract) and
-- ranks them per locator by (observed_at DESC, fact_id DESC). Without a
-- kind-partial index, PostgreSQL probes fact_records_scope_generation_idx once
-- per matching scope across every historical generation. Keep this the sole
-- statement in the file (CONCURRENTLY cannot run inside a multi-statement
-- string, and the runner lifts lock_timeout only for a sole concurrent index
-- statement per #7004).
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_state_warning_idx
    ON fact_records (scope_id, observed_at DESC, fact_id DESC)
    WHERE fact_kind = 'terraform_state_warning';
