// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

const workflowControlSchemaSQL = `
CREATE TABLE IF NOT EXISTS workflow_runs (
    run_id TEXT PRIMARY KEY,
    trigger_kind TEXT NOT NULL,
    status TEXT NOT NULL,
    requested_scope_set JSONB NOT NULL DEFAULT '[]'::jsonb,
    requested_collector TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ NULL
);
CREATE INDEX IF NOT EXISTS workflow_runs_status_updated_idx
    ON workflow_runs (status, updated_at DESC);
CREATE INDEX IF NOT EXISTS workflow_runs_vuln_intel_latest_idx
    ON workflow_runs (
        (COALESCE(NULLIF(TRIM(requested_scope_set->>'collector_instance_id'), ''), requested_collector)),
        updated_at DESC
    )
    WHERE requested_collector = 'vulnerability_intelligence';

CREATE TABLE IF NOT EXISTS workflow_work_items (
    work_item_id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL REFERENCES workflow_runs(run_id) ON DELETE CASCADE,
    collector_kind TEXT NOT NULL,
    collector_instance_id TEXT NOT NULL,
    source_system TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    authorization_scope_id TEXT NOT NULL DEFAULT '',
    tenant_id TEXT NOT NULL DEFAULT '',
    workspace_id TEXT NOT NULL DEFAULT '',
    subject_class TEXT NOT NULL DEFAULT '',
    policy_revision_hash TEXT NOT NULL DEFAULT '',
    acceptance_unit_id TEXT NOT NULL,
    source_run_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fairness_key TEXT NULL,
    status TEXT NOT NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    current_claim_id TEXT NULL,
    current_fencing_token BIGINT NOT NULL DEFAULT 0,
    current_owner_id TEXT NULL,
    lease_expires_at TIMESTAMPTZ NULL,
    visible_at TIMESTAMPTZ NULL,
    last_claimed_at TIMESTAMPTZ NULL,
    last_completed_at TIMESTAMPTZ NULL,
    last_failure_class TEXT NULL,
    last_failure_message TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS workflow_work_items_claimable_idx
    ON workflow_work_items (
        collector_kind,
        collector_instance_id,
        status,
        visible_at,
        updated_at DESC
    );
CREATE INDEX IF NOT EXISTS workflow_work_items_lease_idx
    ON workflow_work_items (lease_expires_at)
    WHERE lease_expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS workflow_work_items_run_idx
    ON workflow_work_items (run_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS workflow_work_items_registry_status_updated_idx
    ON workflow_work_items (collector_kind, status, updated_at DESC)
    WHERE collector_kind IN ('oci_registry', 'package_registry');
CREATE INDEX IF NOT EXISTS workflow_work_items_collector_scope_generation_updated_idx
    ON workflow_work_items (
        collector_kind,
        scope_id,
        generation_id,
        updated_at DESC,
        work_item_id ASC
    );
CREATE UNIQUE INDEX IF NOT EXISTS workflow_work_items_tfstate_candidate_nonterminal_idx
    ON workflow_work_items (
        collector_instance_id,
        scope_id,
        generation_id
    )
    WHERE collector_kind = 'terraform_state'
      AND generation_id LIKE 'terraform_state_candidate:%'
      AND status IN ('pending', 'claimed', 'failed_retryable', 'expired');

-- Scanner image identity is stable across work-item retention and policy changes.
-- Registry credentials and local artifact paths are never stored here.
CREATE TABLE IF NOT EXISTS scanner_image_targets (
    scan_scope_id TEXT PRIMARY KEY,
    authorization_namespace TEXT NOT NULL,
    tenant_id TEXT NOT NULL DEFAULT '',
    workspace_id TEXT NOT NULL DEFAULT '',
    subject_class TEXT NOT NULL DEFAULT '',
    authorization_domain TEXT NOT NULL,
    manifest_digest TEXT NOT NULL,
    completed_at TIMESTAMPTZ NULL,
    CONSTRAINT scanner_image_targets_namespace_check
      CHECK (authorization_namespace IN ('local', 'hosted')),
    CONSTRAINT scanner_image_targets_boundary_digest_key
      UNIQUE (authorization_namespace, tenant_id, workspace_id, subject_class,
              authorization_domain, manifest_digest)
);

-- Each row is a historical validation of one exact running source fact and
-- registry policy. New policy/configuration revisions add rows rather than
-- overwriting provenance used by prior attempts.
CREATE TABLE IF NOT EXISTS scanner_image_target_sources (
    binding_id TEXT PRIMARY KEY,
    scan_scope_id TEXT NOT NULL REFERENCES scanner_image_targets(scan_scope_id),
    source_fact_id TEXT NOT NULL,
    source_collector_instance_id TEXT NOT NULL,
    source_scope_id TEXT NOT NULL,
    source_generation_id TEXT NOT NULL,
    source_payload_sha256 TEXT NOT NULL,
    scanner_collector_instance_id TEXT NOT NULL,
    policy_revision_hash TEXT NOT NULL DEFAULT '',
    registry TEXT NOT NULL,
    repository TEXT NOT NULL,
    runtime_digest TEXT NOT NULL,
    runtime_digest_kind TEXT NOT NULL,
    runtime_image_reference TEXT NOT NULL,
    manifest_evidence_fact_id TEXT NOT NULL DEFAULT '',
    manifest_evidence_scope_id TEXT NOT NULL DEFAULT '',
    manifest_evidence_generation_id TEXT NOT NULL DEFAULT '',
    manifest_evidence_payload_sha256 TEXT NOT NULL DEFAULT '',
    registry_domain_config_sha256 TEXT NOT NULL,
    validated_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS scanner_image_target_sources_scope_idx
    ON scanner_image_target_sources (scan_scope_id, source_scope_id);

-- Work rows may be retained/deleted; this record keeps the pinned binding and
-- terminal outcome so a failed attempt never poisons the completed ledger.
CREATE TABLE IF NOT EXISTS scanner_image_target_attempts (
    work_item_id TEXT PRIMARY KEY,
    scan_scope_id TEXT NOT NULL REFERENCES scanner_image_targets(scan_scope_id),
    binding_id TEXT NOT NULL REFERENCES scanner_image_target_sources(binding_id),
    status TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ NULL
);
CREATE INDEX IF NOT EXISTS scanner_image_target_attempts_scope_idx
    ON scanner_image_target_attempts (scan_scope_id, created_at DESC);

CREATE OR REPLACE FUNCTION mark_scanner_image_target_attempt() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE target_scope TEXT;
BEGIN
    UPDATE scanner_image_target_attempts
    SET status = NEW.status,
        finished_at = CASE WHEN NEW.status IN ('completed', 'failed_terminal', 'expired')
                           THEN NEW.updated_at ELSE NULL END
    WHERE work_item_id = NEW.work_item_id
    RETURNING scan_scope_id INTO target_scope;
    IF NEW.status = 'completed' AND target_scope IS NOT NULL THEN
        UPDATE scanner_image_targets
        SET completed_at = COALESCE(NEW.last_completed_at, NEW.updated_at)
        WHERE scan_scope_id = target_scope AND completed_at IS NULL;
    END IF;
    RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER workflow_scanner_image_attempt_state
AFTER UPDATE OF status ON workflow_work_items
FOR EACH ROW
WHEN (NEW.collector_kind = 'scanner_worker' AND OLD.status IS DISTINCT FROM NEW.status)
EXECUTE FUNCTION mark_scanner_image_target_attempt();

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS authorization_scope_id TEXT NOT NULL DEFAULT '';

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS source_system TEXT DEFAULT '';

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS tenant_id TEXT DEFAULT '';

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS workspace_id TEXT DEFAULT '';

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS subject_class TEXT DEFAULT '';

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS policy_revision_hash TEXT DEFAULT '';

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS acceptance_unit_id TEXT DEFAULT '';

ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS source_run_id TEXT DEFAULT '';

ALTER TABLE workflow_work_items
    ALTER COLUMN source_system SET DEFAULT '',
    ALTER COLUMN acceptance_unit_id SET DEFAULT '',
    ALTER COLUMN source_run_id SET DEFAULT '';

UPDATE workflow_work_items
SET generation_id = work_item_id || ':legacy-missing-generation',
    status = CASE WHEN status IN ('pending', 'claimed') THEN 'failed_terminal' ELSE status END,
    current_claim_id = CASE WHEN status IN ('pending', 'claimed') THEN NULL ELSE current_claim_id END,
    current_owner_id = CASE WHEN status IN ('pending', 'claimed') THEN NULL ELSE current_owner_id END,
    lease_expires_at = CASE WHEN status IN ('pending', 'claimed') THEN NULL ELSE lease_expires_at END,
    last_failure_class = CASE
        WHEN status IN ('pending', 'claimed') THEN 'legacy_missing_generation_identity'
        ELSE last_failure_class
    END,
    last_failure_message = CASE
        WHEN status IN ('pending', 'claimed') THEN 'workflow work item predates required generation identity'
        ELSE last_failure_message
    END,
    updated_at = NOW()
WHERE generation_id IS NULL OR generation_id = '';

UPDATE workflow_work_items
SET source_system = collector_kind
WHERE source_system IS NULL OR source_system = '';

UPDATE workflow_work_items
SET tenant_id = ''
WHERE tenant_id IS NULL;

UPDATE workflow_work_items
SET workspace_id = ''
WHERE workspace_id IS NULL;

UPDATE workflow_work_items
SET subject_class = ''
WHERE subject_class IS NULL;

UPDATE workflow_work_items
SET policy_revision_hash = ''
WHERE policy_revision_hash IS NULL;

UPDATE workflow_work_items
SET acceptance_unit_id = scope_id
WHERE acceptance_unit_id IS NULL OR acceptance_unit_id = '';

UPDATE workflow_work_items
SET source_run_id = generation_id
WHERE source_run_id IS NULL OR source_run_id = '';

ALTER TABLE workflow_work_items
    ALTER COLUMN generation_id SET NOT NULL,
    ALTER COLUMN source_system SET NOT NULL,
    ALTER COLUMN tenant_id SET NOT NULL,
    ALTER COLUMN workspace_id SET NOT NULL,
    ALTER COLUMN subject_class SET NOT NULL,
    ALTER COLUMN policy_revision_hash SET NOT NULL,
    ALTER COLUMN acceptance_unit_id SET NOT NULL,
    ALTER COLUMN source_run_id SET NOT NULL;

CREATE INDEX IF NOT EXISTS workflow_work_items_phase_tuple_idx
    ON workflow_work_items (run_id, scope_id, acceptance_unit_id, source_run_id, generation_id);

-- Created after the source_system upgrade migration above so installations whose
-- workflow_work_items table predates the source_system column add the column
-- before this index references it. Backs the per-family queue-depth gauge (#2857).
CREATE INDEX IF NOT EXISTS workflow_work_items_family_queue_depth_idx
    ON workflow_work_items (collector_kind, source_system, status)
    WHERE status IN ('pending', 'claimed', 'failed_retryable', 'expired');

CREATE TABLE IF NOT EXISTS workflow_claims (
    claim_id TEXT PRIMARY KEY,
    work_item_id TEXT NOT NULL REFERENCES workflow_work_items(work_item_id) ON DELETE CASCADE,
    fencing_token BIGINT NOT NULL,
    owner_id TEXT NOT NULL,
    status TEXT NOT NULL,
    claimed_at TIMESTAMPTZ NOT NULL,
    heartbeat_at TIMESTAMPTZ NOT NULL,
    lease_expires_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ NULL,
    failure_class TEXT NULL,
    failure_message TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (work_item_id, fencing_token)
);
CREATE INDEX IF NOT EXISTS workflow_claims_active_expiry_idx
    ON workflow_claims (status, lease_expires_at ASC);
CREATE INDEX IF NOT EXISTS workflow_claims_work_item_idx
    ON workflow_claims (work_item_id, updated_at DESC);

-- #7926 structured terminal failure classification: bounded operation token,
-- HTTP status code, and terminal flag persisted alongside failure_class and
-- failure_message so consecutive terminal failures stay distinguishable.
-- Nullable with no backfill: legacy rows read as unknown. Placed after both
-- tables exist so fresh EnsureSchema runs succeed. Rollback drops the six
-- columns with ALTER TABLE ... DROP COLUMN IF EXISTS; no index, predicate,
-- or unique constraint depends on them.
ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS last_failure_operation TEXT,
    ADD COLUMN IF NOT EXISTS last_failure_status_code INTEGER,
    ADD COLUMN IF NOT EXISTS last_failure_terminal BOOLEAN;

ALTER TABLE workflow_claims
    ADD COLUMN IF NOT EXISTS failure_operation TEXT,
    ADD COLUMN IF NOT EXISTS failure_status_code INTEGER,
    ADD COLUMN IF NOT EXISTS failure_terminal BOOLEAN;

-- #8469 step 2 fair-claim priority and ecosystem columns, mirroring
-- migrations 201 (columns) and 204 (backfill). Written once at enqueue by
-- the schedulers and never touched by the claim path. The backfill classes
-- pre-existing backlog from the old four-segment key exactly as migration
-- 204 does, so EnsureSchema-upgraded databases agree with
-- migration-upgraded ones.
ALTER TABLE workflow_work_items
    ADD COLUMN IF NOT EXISTS claim_priority INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS claim_ecosystem TEXT NOT NULL DEFAULT '';

UPDATE workflow_work_items
SET claim_ecosystem = NULLIF(BTRIM(SPLIT_PART(fairness_key, ':', 4)), '')
WHERE collector_kind = 'package_registry'
  AND claim_ecosystem = ''
  AND NULLIF(BTRIM(SPLIT_PART(fairness_key, ':', 4)), '') IS NOT NULL;

UPDATE workflow_work_items
SET claim_priority = CASE BTRIM(SPLIT_PART(fairness_key, ':', 3))
    WHEN 'configured_direct' THEN 0
    WHEN 'owned_package' THEN 1
    WHEN 'installed_os_package' THEN 2
    WHEN 'sbom_component' THEN 2
    WHEN 'broad' THEN 3
    ELSE 4
END
WHERE collector_kind IN ('package_registry', 'vulnerability_intelligence')
  AND claim_priority = 0
  AND fairness_key IS NOT NULL
  AND SPLIT_PART(fairness_key, ':', 3) <> ''
  AND SPLIT_PART(fairness_key, ':', 4) <> '';

UPDATE workflow_work_items
SET claim_priority = 4
WHERE collector_kind IN ('package_registry', 'vulnerability_intelligence')
  AND claim_priority = 0
  AND fairness_key IS NOT NULL
  AND BTRIM(SPLIT_PART(fairness_key, ':', 3)) = ''
  AND SPLIT_PART(fairness_key, ':', 4) <> '';

-- #8469 step 3 fair-claim rotation index, mirroring migration 202. The
-- priority-then-rotation claim's loose distinct-pair walk and per-pair head
-- probe depend on this composite; without it the claim falls back to
-- per-pair backlog scans and sorts off claimable_idx. Plain CREATE INDEX,
-- not CONCURRENTLY: EnsureSchema runs once at provisioning time with no
-- concurrent writers, and CONCURRENTLY cannot run inside a transaction
-- block. Placed after the 201 columns so the indexed columns exist.
CREATE INDEX IF NOT EXISTS workflow_work_items_fair_claim_idx
    ON workflow_work_items (
        collector_kind,
        collector_instance_id,
        status,
        claim_priority,
        (COALESCE(fairness_key, '')),
        (COALESCE(visible_at, created_at)),
        created_at,
        work_item_id
    );

-- #8470 claim-pacing latch table, mirroring migration 205. The depth-pacing
-- verdict's hysteresis bit lives here in shared storage so coordinators
-- cannot disagree about whether pacing is on. Rows appear only through
-- runtime upserts after a first engagement; no backfill exists to mirror.
CREATE TABLE IF NOT EXISTS workflow_claim_pacing (
    signal TEXT NOT NULL,
    domain TEXT NOT NULL,
    engaged BOOLEAN NOT NULL DEFAULT FALSE,
    engaged_at TIMESTAMPTZ NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (signal, domain)
);
-- #8471 per-component generation-quota usage windows, mirroring migration
-- 206. One row per (component, scope, hour window) counts grants issued in
-- that window; the quota-gated claim statement upserts it in the same
-- statement that grants the claim.
CREATE TABLE IF NOT EXISTS component_quota_windows (
    component TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    grants INTEGER NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (component, scope_id, window_start)
);
`
