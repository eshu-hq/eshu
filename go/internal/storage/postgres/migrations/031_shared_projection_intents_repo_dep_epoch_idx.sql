-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Partial index serving idle stale-epoch scans on completed repo_dependency
-- intents (Refs #13670). Covers only the repo_dependency subset so steady-state
-- probes at projection_epoch < N return 0 rows with zero heap fetches.
-- Single-statement concurrent build so coordination.ConcurrentIndexBuildPlan
-- disables lock_timeout and the build takes ShareUpdateExclusiveLock instead
-- of blocking writers.
CREATE INDEX CONCURRENTLY IF NOT EXISTS shared_projection_intents_repo_dep_epoch_idx
    ON shared_projection_intents (projection_epoch, acceptance_unit_id, created_at DESC, intent_id DESC)
    WHERE projection_domain = 'repo_dependency' AND completed_at IS NOT NULL;
