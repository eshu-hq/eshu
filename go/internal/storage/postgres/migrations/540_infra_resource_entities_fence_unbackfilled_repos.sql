-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Upgrade-safety fence for retiring InfraInventoryBackfillRunner (#12922).
--
-- Databases that completed migration 109's one-shot backfill already hold
-- marker_name = 'infra_resource_entities_v2' in
-- infra_resource_entity_backfill_markers (primary-key short-circuit;
-- content_entities is untouched). Fresh databases have empty content_entities
-- (0 rows inserted, immediately ready). Any pre-109, v1-only (missing v2
-- TerraformModule/TerraformOutput rows), or partially-backfilled database that
-- upgrades directly without passing through an intermediate release fences
-- every repository with an unmirrored infra entity into
-- infra_resource_entity_dirty_repos before serving starts, keeping readers on
-- the graph until the surviving InfraInventoryReconcileRunner derives each
-- repository and clears its mark.
--
-- The label array below must equal inventory.Labels;
-- TestInfraInventoryFenceTriggerLabels pins migration 109 and migration 540.
INSERT INTO infra_resource_entity_dirty_repos (repo_id, marked_at)
SELECT DISTINCT ce.repo_id, now()
FROM content_entities AS ce
WHERE ce.entity_type = ANY (ARRAY[
    'K8sResource',
    'KustomizeOverlay',
    'TerraformResource',
    'TerraformModule',
    'TerraformVariable',
    'TerraformOutput',
    'TerraformDataSource',
    'TerraformProvider',
    'TerraformLocal',
    'TerraformBackend',
    'TerraformImport',
    'TerraformMovedBlock',
    'TerraformRemovedBlock',
    'TerraformCheck',
    'TerraformLockProvider',
    'TerraformBlock',
    'TerragruntConfig',
    'TerragruntDependency',
    'CloudFormationResource',
    'ArgoCDApplication',
    'ArgoCDApplicationSet',
    'CrossplaneXRD',
    'CrossplaneComposition',
    'HelmChart',
    'HelmValues'
]::text[])
  AND NOT EXISTS (
      SELECT 1
      FROM infra_resource_entity_backfill_markers
      WHERE marker_name = 'infra_resource_entities_v2'
  )
  AND NOT EXISTS (
      SELECT 1
      FROM infra_resource_entities AS ire
      WHERE ire.entity_id = ce.entity_id
  )
ON CONFLICT (repo_id) DO NOTHING;
