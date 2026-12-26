// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import "fmt"

const scannerDiscoveryPageLimit = 256

const scannerDiscoveryCursorQuery = `
SELECT version,cycle_upper_observation_id,after_observation_id,
       after_authorization_domain
FROM scanner_image_discovery_cursors
WHERE scanner_collector_instance_id=$1 AND authorization_namespace=$2
  AND tenant_id=$3 AND workspace_id=$4 AND subject_class=$5
  AND policy_revision_hash=$6 AND discovery_policy_revision=$7`

const scannerDiscoveryUpperQuery = `
SELECT COALESCE(max(observation_id),0)
FROM scanner_running_image_observations`

// scannerDiscoveryAuthorizedSourcesCore mirrors the source, tenant, registry,
// and cursor-window predicates without joining public.collector_instances.
// Enabled producer keys ($13: kind:instance_id) and scanner registry domains
// ($14: JSONB array) flow in from workflow.v1 ListCollectorInstances.
const scannerDiscoveryAuthorizedSourcesCore = `
FROM scanner_running_image_observations AS observation
JOIN scanner_running_image_generations AS generation
  ON generation.producer_instance_id=observation.producer_instance_id
 AND generation.source_scope_id=observation.source_scope_id
 AND generation.source_generation_id=observation.source_generation_id
 AND generation.status='published'
JOIN scanner_running_image_active_scopes AS active_source
  ON active_source.producer_instance_id=observation.producer_instance_id
 AND active_source.source_scope_id=observation.source_scope_id
 AND active_source.published_generation_id=observation.source_generation_id
 AND active_source.active
JOIN scanner_running_image_producer_grants AS producer_grant
  ON producer_grant.principal_oid=generation.principal_oid
 AND producer_grant.producer_instance_id=observation.producer_instance_id
 AND producer_grant.source_scope_id=observation.source_scope_id
 AND producer_grant.producer_class=observation.producer_class
 AND producer_grant.observation_class=observation.observation_class
 AND producer_grant.grant_epoch=generation.producer_grant_epoch
 AND producer_grant.active
JOIN eshu_security.role_policy_state AS role_policy
  ON role_policy.singleton AND role_policy.active
 AND role_policy.policy_revision=$11
 AND role_policy.database_identity=$12::uuid
CROSS JOIN LATERAL jsonb_array_elements(
  COALESCE($14::jsonb,'[]'::jsonb)) AS domain(value)
LEFT JOIN LATERAL (
  SELECT min(verified.manifest_digest) AS manifest_digest,
         min(verified.verification_id) AS verification_id,
         count(*) AS match_count
  FROM scanner_running_image_manifest_verifications AS verified
  WHERE verified.observation_id=observation.observation_id
    AND verified.registry=observation.registry
    AND verified.repository=observation.repository
    AND verified.config_digest=observation.runtime_digest
) AS verification ON true
WHERE observation.observation_id<=$10
  AND observation.producer_instance_id<>$1
  AND ((CASE WHEN observation.producer_class='kubernetes_pod'
             THEN 'kubernetes_live' ELSE 'aws' END) || ':' ||
       observation.producer_instance_id) = ANY($13::text[])
  AND (observation.observation_id>$8 OR
       (observation.observation_id=$8 AND
        domain.value->>'authorization_domain'>$9))
  AND domain.value->>'registry'=observation.registry
  AND domain.value->>'authorization_domain'<>''
  AND 1=(SELECT count(*) FROM jsonb_array_elements(
         COALESCE($14::jsonb,'[]'::jsonb)) AS peer(value)
         WHERE peer.value->>'authorization_domain'=
               domain.value->>'authorization_domain')
  AND (($2='local' AND observation.source_scope_id=ANY($7::text[])) OR
       ($2='hosted' AND EXISTS (
         SELECT 1 FROM tenant_scope_grants AS scope_grant
         JOIN tenants AS tenant ON tenant.tenant_id=scope_grant.tenant_id
         JOIN workspaces AS workspace
           ON workspace.tenant_id=scope_grant.tenant_id
          AND workspace.workspace_id=scope_grant.workspace_id
         WHERE scope_grant.tenant_id=$3 AND scope_grant.workspace_id=$4
           AND scope_grant.scope_id=observation.source_scope_id
           AND scope_grant.subject_class=$5
           AND scope_grant.policy_revision_hash=$6
           AND scope_grant.tombstoned_at IS NULL
           AND scope_grant.effective_at<=clock_timestamp()
           AND (scope_grant.expires_at IS NULL OR
                scope_grant.expires_at>clock_timestamp())
           AND tenant.status='active' AND tenant.tombstoned_at IS NULL
           AND tenant.policy_revision_hash=$6
           AND workspace.status='active' AND workspace.tombstoned_at IS NULL
           AND workspace.policy_revision_hash=$6
       )))`

func scannerDiscoveryCandidatesQueryCore(limit int) string {
	return fmt.Sprintf(`
SELECT observation.observation_id,observation.producer_instance_id,
       observation.source_scope_id,observation.source_generation_id,
       observation.object_id,observation.slot_id,observation.producer_class,
       observation.observation_class,observation.observed_revision,
       observation.registry,observation.repository,
       observation.runtime_image_reference,observation.runtime_digest,
       observation.runtime_digest_kind,
       CASE WHEN observation.runtime_digest_kind='manifest'
            THEN observation.runtime_digest
            ELSE verification.manifest_digest END,
       CASE WHEN observation.runtime_digest_kind='config'
            THEN verification.verification_id
            ELSE '' END,
       domain.value->>'authorization_domain'
%s
  AND ((observation.runtime_digest_kind='manifest' AND
        observation.runtime_digest ~ '^sha256:[0-9a-f]{64}$') OR
       (observation.runtime_digest_kind='config' AND
        verification.match_count=1 AND
        verification.manifest_digest ~ '^sha256:[0-9a-f]{64}$'))
ORDER BY observation.observation_id ASC,domain.value->>'authorization_domain' ASC
LIMIT %d`, scannerDiscoveryAuthorizedSourcesCore, limit)
}

func scannerDiscoverySkipCountsQueryCore(exhausted bool) string {
	upperBound := ""
	if !exhausted {
		upperBound = `
  AND (observation.observation_id<$15 OR
       (observation.observation_id=$15 AND
        domain.value->>'authorization_domain'<=$16))`
	}
	return fmt.Sprintf(`
SELECT CASE WHEN observation.runtime_digest_kind='unknown' THEN 'tag_only'
            ELSE 'unresolved_config' END AS skip_class,
       COUNT(*)
%s%s
  AND (observation.runtime_digest_kind='unknown' OR
       (observation.runtime_digest_kind='config' AND
        verification.match_count IS DISTINCT FROM 1))
GROUP BY 1`, scannerDiscoveryAuthorizedSourcesCore, upperBound)
}

const scannerDiscoveryAuthorizeQuery = `
SELECT eshu_security.authorize_scanner_discovery_v1($1,$2::uuid)`

const scannerDiscoveryAdvanceQuery = `
SELECT eshu_security.advance_scanner_discovery_cursor_v1($1::jsonb,$2::jsonb,$3::jsonb)`

const scannerCanonicalSourceProofV2Query = `
SELECT source_instance_id,source_scope_id,source_generation_id,
       source_registry,source_repository,source_runtime_ref,
       source_runtime_digest,source_runtime_digest_kind,
       source_payload_sha256,domain_config_sha256,domain_config,
       producer_principal_oid,source_activation_epoch,producer_grant_epoch,
       source_instance_epoch,tenant_epoch,workspace_epoch,scope_grant_epoch,
       registry_epoch,role_policy_revision,database_identity,
       manifest_verification_epoch
FROM eshu_security.validate_scanner_source_admission_v2(
    $1,$2,$3::text[],$4::jsonb,$5,$6,$7,$8,$9,$10,$11,$12,$13::text[],$14,$15::uuid)`

const scannerTargetInsertQuery = `
INSERT INTO scanner_image_targets
(scan_scope_id,authorization_namespace,tenant_id,workspace_id,subject_class,
 authorization_domain,manifest_digest)
VALUES ($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT DO NOTHING`

const scannerBindingInsertQuery = `
INSERT INTO scanner_image_target_sources
(binding_id,scan_scope_id,source_fact_id,source_collector_instance_id,
 source_scope_id,source_generation_id,source_payload_sha256,
 scanner_collector_instance_id,policy_revision_hash,registry,repository,
 runtime_digest,runtime_digest_kind,runtime_image_reference,
 manifest_evidence_fact_id,manifest_evidence_scope_id,
 manifest_evidence_generation_id,manifest_evidence_payload_sha256,
 registry_domain_config_sha256,validated_at,canonical_observation_id,
 pinned_producer_principal_oid,pinned_source_activation_epoch,
 pinned_producer_grant_epoch,pinned_source_instance_epoch,
 pinned_tenant_epoch,pinned_workspace_epoch,pinned_scope_grant_epoch,
 pinned_registry_epoch,pinned_role_policy_revision,pinned_database_identity,
 manifest_verification_id,pinned_manifest_verification_epoch)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,
        NOW(),$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32)
ON CONFLICT DO NOTHING`

// scannerTargetClosedCoreQuery checks core-owned completion and terminal
// failure state without joining workflow_work_items or workflow_runs.
const scannerTargetClosedCoreQuery = `
SELECT EXISTS (
         SELECT 1 FROM scanner_image_scan_results AS result
         JOIN scanner_image_target_attempts AS completed_attempt
           ON completed_attempt.work_item_id=result.work_item_id
          AND completed_attempt.status='completed'
         WHERE result.scan_scope_id=target.scan_scope_id
           AND result.binding_id=$2
       ) OR EXISTS (
         SELECT 1 FROM scanner_image_target_attempts AS terminal_attempt
         WHERE terminal_attempt.scan_scope_id=target.scan_scope_id
           AND terminal_attempt.binding_id=$2
           AND terminal_attempt.status IN ('completed','failed_terminal')
       )
FROM scanner_image_targets AS target
WHERE target.scan_scope_id = $1`

const scannerAttemptInsertQuery = `
INSERT INTO scanner_image_target_attempts
(work_item_id,scan_scope_id,binding_id,status,created_at,run_id,scan_generation_id)
VALUES ($1,$2,$3,'pending',NOW(),$4,$5)
ON CONFLICT DO NOTHING`

const scannerAdvisoryLockQuery = `SELECT pg_advisory_xact_lock($1)`

const scannerSyncInstanceEpochQuery = `
SELECT eshu_security.sync_scanner_instance_authority_epoch_v1($1,$2,$3,$4::uuid)`

const scannerRecordAttemptStatusQuery = `
SELECT eshu_security.record_scanner_attempt_status_v1($1,$2,$3,$4::uuid)`

// scannerListPendingAttemptsQuery lists bounded non-terminal attempts using
// core-only tables so derived-planner can reconcile attempt completion or
// terminal failure via workflow.v1 GetRunStatus(run_id) without the legacy
// workflow_work_items trigger. When $1 is empty, attempts across all scanner
// instances (including disabled or opted-out instances) are returned.
const scannerListPendingAttemptsQuery = `
SELECT attempt.work_item_id,
       attempt.run_id,
       attempt.created_at,
       EXISTS (
         SELECT 1 FROM scanner_image_scan_results AS res
         WHERE res.work_item_id=attempt.work_item_id
       ) AS has_scan_result
FROM scanner_image_target_attempts AS attempt
JOIN scanner_image_target_sources AS binding
  ON binding.binding_id=attempt.binding_id
 AND binding.scan_scope_id=attempt.scan_scope_id
WHERE ($1='' OR binding.scanner_collector_instance_id=$1)
  AND attempt.status NOT IN ('completed','failed_terminal','expired')
ORDER BY attempt.created_at ASC, attempt.work_item_id ASC
LIMIT $2`

// scannerAuthorizeAttemptV2Query re-proves live core authority for one
// workflow.v1-fenced scanner worker claim without joining collector_instances
// or workflow_* tables (#13319).
const scannerAuthorizeAttemptV2Query = `
SELECT scan_scope_id,scan_generation_id,binding_id,work_item_id,claim_id,
       claim_fencing_token,claim_owner_id,authorization_namespace,tenant_id,
       workspace_id,subject_class,policy_revision_hash,authorization_domain,
       manifest_digest,canonical_observation_id,source_collector_instance_id,
       source_scope_id,source_generation_id,registry,repository,runtime_digest,
       runtime_digest_kind,runtime_image_reference,manifest_verification_id,
       scanner_collector_instance_id,domain_config,authority_vector
FROM eshu_security.authorize_scanner_attempt_v2(
    $1,$2,$3,$4,$5::jsonb,$6,$7,$8,$9,$10,$11,$12)`

// scannerRecordScanResultV1Query re-proves live core authority via
// authorize_scanner_attempt_v2, inserts an immutable scanner_image_scan_results
// receipt, and marks the attempt completed atomically (#13319).
const scannerRecordScanResultV1Query = `
SELECT eshu_security.record_scanner_scan_result_v1(
    $1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11,$12,$13)`
