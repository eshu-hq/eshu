// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

const (
	// DNSRouteToEdgeType matches the canonical #12224 DNSRecord -> CloudResource routing edge.
	DNSRouteToEdgeType = "ROUTES_TO"
	// DNSInZoneEdgeType matches the canonical #12224 DNSRecord -> CloudResource zone edge.
	DNSInZoneEdgeType = "IN_ZONE"
	dnsEdgePattern    = DNSRouteToEdgeType + "|" + DNSInZoneEdgeType

	// MaxCandidateRowsPerLeg bounds per-leg graph reads to prevent unbounded scans
	// while detecting partial truncation cleanly via limit+1.
	MaxCandidateRowsPerLeg = 2000
)

// RepoLookupCypher resolves the repository node by unique id index.
const RepoLookupCypher = `
MATCH (r:Repository {id: $repo_id})
RETURN r.id AS id, r.name AS name
LIMIT 1
`

// RepoIaCDeployedInfraCypher traverses IaC declarations and state backends
// owned by $repo_id to TerraformStateResource and CloudResource nodes.
// Anchors on Repository(id) uniqueness constraint; applies scoped grants to
// any connected CloudResource via CALL/WHERE without label scans.
const RepoIaCDeployedInfraCypher = `
MATCH (r:Repository {id: $repo_id})
CALL {
  WITH r
  MATCH (r)-[:REPO_CONTAINS|CONTAINS]->(:File)-[:CONTAINS]->(t:TerraformResource)-[:MATCHES_STATE]->(s:TerraformStateResource)
  OPTIONAL MATCH (s)-[:APPLIED_AS]->(c:CloudResource)
  WHERE $scoped = false OR c.owning_repo_id IS NULL OR c.owning_repo_id = '' OR c.owning_repo_id IN $granted_repo_ids
  RETURN 'iac_state_apply' AS hop_type,
         t.name AS tf_resource_name,
         t.path AS tf_resource_path,
         s.uid AS state_uid,
         s.address AS state_address,
         s.resource_type AS state_type,
         s.name AS state_name,
         s.provider AS state_provider,
         s.region AS state_region,
         s.environment AS state_env,
         '' AS backend_uid,
         '' AS backend_kind,
         '' AS backend_path,
         c.uid AS cloud_uid,
         c.name AS cloud_name,
         c.resource_type AS cloud_type,
         c.provider AS cloud_provider,
         c.collector_kind AS cloud_collector,
         c.account_id AS cloud_account,
         c.region AS cloud_region,
         c.environment AS cloud_env,
         c.arn AS cloud_arn,
         c.resource_id AS cloud_resource_id,
         c.state AS cloud_state,
         c.service_name AS cloud_service,
         c.service_kind AS cloud_service_k,
         c.workload_id AS cloud_workload,
         c.owning_repo_id AS cloud_owner_repo,
         c.terraform_state_address AS cloud_tf_addr
  UNION
  WITH r
  MATCH (r)-[:REPO_CONTAINS|CONTAINS]->(:File)-[:CONTAINS]->(b:TerraformBackend)-[:TRACKS_STATE]->(s:TerraformStateResource)
  OPTIONAL MATCH (s)-[:APPLIED_AS]->(c:CloudResource)
  WHERE $scoped = false OR c.owning_repo_id IS NULL OR c.owning_repo_id = '' OR c.owning_repo_id IN $granted_repo_ids
  RETURN 'iac_backend_tracks' AS hop_type,
         '' AS tf_resource_name,
         '' AS tf_resource_path,
         s.uid AS state_uid,
         s.address AS state_address,
         s.resource_type AS state_type,
         s.name AS state_name,
         s.provider AS state_provider,
         s.region AS state_region,
         s.environment AS state_env,
         b.uid AS backend_uid,
         b.backend_kind AS backend_kind,
         b.path AS backend_path,
         c.uid AS cloud_uid,
         c.name AS cloud_name,
         c.resource_type AS cloud_type,
         c.provider AS cloud_provider,
         c.collector_kind AS cloud_collector,
         c.account_id AS cloud_account,
         c.region AS cloud_region,
         c.environment AS cloud_env,
         c.arn AS cloud_arn,
         c.resource_id AS cloud_resource_id,
         c.state AS cloud_state,
         c.service_name AS cloud_service,
         c.service_kind AS cloud_service_k,
         c.workload_id AS cloud_workload,
         c.owning_repo_id AS cloud_owner_repo,
         c.terraform_state_address AS cloud_tf_addr
}
RETURN hop_type, tf_resource_name, tf_resource_path,
       state_uid, state_address, state_type, state_name, state_provider, state_region, state_env,
       backend_uid, backend_kind, backend_path,
       cloud_uid, cloud_name, cloud_type, cloud_provider, cloud_collector, cloud_account, cloud_region, cloud_env,
       cloud_arn, cloud_resource_id, cloud_state, cloud_service, cloud_service_k, cloud_workload, cloud_owner_repo, cloud_tf_addr
LIMIT $limit
`

// RepoDirectCloudResourcesCypher seeks CloudResource nodes directly attributed
// to $repo_id via cloud_resource_owning_repo_id.
const RepoDirectCloudResourcesCypher = `
MATCH (c:CloudResource {owning_repo_id: $repo_id})
RETURN 'cloud_resource_owner' AS hop_type,
       c.uid AS cloud_uid,
       c.name AS cloud_name,
       c.resource_type AS cloud_type,
       c.provider AS cloud_provider,
       c.collector_kind AS cloud_collector,
       c.account_id AS cloud_account,
       c.region AS cloud_region,
       c.environment AS cloud_env,
       c.arn AS cloud_arn,
       c.resource_id AS cloud_resource_id,
       c.state AS cloud_state,
       c.service_name AS cloud_service,
       c.service_kind AS cloud_service_k,
       c.workload_id AS cloud_workload,
       c.owning_repo_id AS cloud_owner_repo,
       c.terraform_state_address AS cloud_tf_addr,
       c.running_image_ref AS cloud_image_ref,
       c.running_image_digest AS cloud_image_dig
LIMIT $limit
`

// RepoImageDeployedInfraCypher traces container images built from $repo_id
// to CloudResource nodes running them directly or via WorkloadInstance USES.
// Enforces scoped grant filters on WorkloadInstance and CloudResource so shared
// images never leak ungranted tenant workloads or cloud resources.
const RepoImageDeployedInfraCypher = `
MATCH (r:Repository {id: $repo_id})<-[:BUILT_FROM]-(img:ContainerImage)
CALL {
  WITH img
  MATCH (c:CloudResource)-[:RUNS_IMAGE|AWS_lambda_function_uses_image]->(img)
  WHERE $scoped = false OR c.owning_repo_id IS NULL OR c.owning_repo_id = '' OR c.owning_repo_id IN $granted_repo_ids
  RETURN 'image_runtime_build' AS hop_type,
         img.uid AS image_uid,
         img.digest AS image_digest,
         coalesce(img.image_ref, img.name, img.digest) AS image_ref,
         '' AS instance_uid,
         '' AS instance_name,
         '' AS instance_env,
         '' AS instance_repo_id,
         '' AS workload_id,
         '' AS workload_name,
         c.uid AS cloud_uid,
         c.name AS cloud_name,
         c.resource_type AS cloud_type,
         c.provider AS cloud_provider,
         c.collector_kind AS cloud_collector,
         c.account_id AS cloud_account,
         c.region AS cloud_region,
         c.environment AS cloud_env,
         c.arn AS cloud_arn,
         c.resource_id AS cloud_resource_id,
         c.state AS cloud_state,
         c.service_name AS cloud_service,
         c.service_kind AS cloud_service_k,
         c.workload_id AS cloud_workload,
         c.owning_repo_id AS cloud_owner_repo,
         c.terraform_state_address AS cloud_tf_addr,
         c.running_image_ref AS cloud_image_ref,
         c.running_image_digest AS cloud_image_dig
  UNION
  WITH img
  MATCH (wi:WorkloadInstance)-[:RUNS_IMAGE]->(img)
  WHERE $scoped = false OR (
    (wi.repo_id IS NULL OR wi.repo_id = '' OR wi.repo_id IN $granted_repo_ids)
    AND NOT EXISTS {
      MATCH (other_repo:Repository)-[:DEFINES]->(:Workload)<-[:INSTANCE_OF]-(wi)
      WHERE NOT other_repo.id IN $granted_repo_ids
    }
  )
  MATCH (wi)-[:USES]->(c:CloudResource)
  WHERE $scoped = false OR c.owning_repo_id IS NULL OR c.owning_repo_id = '' OR c.owning_repo_id IN $granted_repo_ids
  OPTIONAL MATCH (wi)-[:INSTANCE_OF]->(w:Workload)
  RETURN 'image_workload_instance_use' AS hop_type,
         img.uid AS image_uid,
         img.digest AS image_digest,
         coalesce(img.image_ref, img.name, img.digest) AS image_ref,
         wi.uid AS instance_uid,
         wi.name AS instance_name,
         wi.environment AS instance_env,
         wi.repo_id AS instance_repo_id,
         w.id AS workload_id,
         w.name AS workload_name,
         c.uid AS cloud_uid,
         c.name AS cloud_name,
         c.resource_type AS cloud_type,
         c.provider AS cloud_provider,
         c.collector_kind AS cloud_collector,
         c.account_id AS cloud_account,
         c.region AS cloud_region,
         c.environment AS cloud_env,
         c.arn AS cloud_arn,
         c.resource_id AS cloud_resource_id,
         c.state AS cloud_state,
         c.service_name AS cloud_service,
         c.service_kind AS cloud_service_k,
         c.workload_id AS cloud_workload,
         c.owning_repo_id AS cloud_owner_repo,
         c.terraform_state_address AS cloud_tf_addr,
         c.running_image_ref AS cloud_image_ref,
         c.running_image_digest AS cloud_image_dig
}
RETURN hop_type, image_uid, image_digest, image_ref,
       instance_uid, instance_name, instance_env, instance_repo_id, workload_id, workload_name,
       cloud_uid, cloud_name, cloud_type, cloud_provider, cloud_collector, cloud_account, cloud_region, cloud_env,
       cloud_arn, cloud_resource_id, cloud_state, cloud_service, cloud_service_k, cloud_workload,
       cloud_owner_repo, cloud_tf_addr, cloud_image_ref, cloud_image_dig
LIMIT $limit
`

// RepoWorkloadDeployedInfraCypher traces Repository -> DEFINES -> Workload <- INSTANCE_OF <- WorkloadInstance -> USES -> CloudResource.
const RepoWorkloadDeployedInfraCypher = `
MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:INSTANCE_OF]-(wi:WorkloadInstance)-[:USES]->(c:CloudResource)
WHERE $scoped = false OR (
  (wi.repo_id IS NULL OR wi.repo_id = '' OR wi.repo_id IN $granted_repo_ids)
  AND (c.owning_repo_id IS NULL OR c.owning_repo_id = '' OR c.owning_repo_id IN $granted_repo_ids)
)
RETURN 'workload_instance_use' AS hop_type,
       w.id AS workload_id,
       w.name AS workload_name,
       wi.uid AS instance_uid,
       wi.name AS instance_name,
       wi.environment AS instance_env,
       wi.repo_id AS instance_repo_id,
       c.uid AS cloud_uid,
       c.name AS cloud_name,
       c.resource_type AS cloud_type,
       c.provider AS cloud_provider,
       c.collector_kind AS cloud_collector,
       c.account_id AS cloud_account,
       c.region AS cloud_region,
       c.environment AS cloud_env,
       c.arn AS cloud_arn,
       c.resource_id AS cloud_resource_id,
       c.state AS cloud_state,
       c.service_name AS cloud_service,
       c.service_kind AS cloud_service_k,
       c.workload_id AS cloud_workload,
       c.owning_repo_id AS cloud_owner_repo,
       c.terraform_state_address AS cloud_tf_addr,
       c.running_image_ref AS cloud_image_ref,
       c.running_image_digest AS cloud_image_dig
LIMIT $limit
`

// RepoDNSRecordsCypher fetches DNSRecord nodes pointing to already-discovered
// CloudResource UIDs via ROUTES_TO/IN_ZONE or directly owned by $repo_id via
// dns_record_owning_repo_id. Uses CALL UNION + NodeUniqueIndexSeek/NodeIndexSeek.
const RepoDNSRecordsCypher = `
CALL {
  UNWIND $cloud_uids AS cloud_uid
  MATCH (c:CloudResource {uid: cloud_uid})<-[rel:` + dnsEdgePattern + `]-(d:DNSRecord)
  WHERE $scoped = false OR d.owning_repo_id IS NULL OR d.owning_repo_id = '' OR d.owning_repo_id IN $granted_repo_ids
  RETURN CASE WHEN type(rel) = 'IN_ZONE' THEN 'dns_in_zone' ELSE 'dns_routes_to' END AS hop_type,
         c.uid AS linked_cloud_uid,
         coalesce(d.uid, d.id, '') AS dns_uid,
         coalesce(d.record_name, d.name, '') AS dns_name,
         d.normalized_record_name AS dns_normalized,
         d.record_type AS dns_record_type,
         d.provider AS dns_provider,
         d.account_id AS dns_account_id,
         d.region AS dns_region,
         d.hosted_zone_id AS dns_hosted_zone_id,
         d.hosted_zone_name AS dns_hosted_zone_name,
         d.targets AS dns_targets,
         d.alias_target_dns_name AS dns_alias_target,
         d.target_cloud_resource_uid AS dns_target_cloud_uid,
         d.zone_cloud_resource_uid AS dns_zone_cloud_uid,
         d.owning_repo_id AS dns_owner_repo
  UNION
  MATCH (d:DNSRecord {owning_repo_id: $repo_id})
  RETURN 'dns_owner' AS hop_type,
         '' AS linked_cloud_uid,
         coalesce(d.uid, d.id, '') AS dns_uid,
         coalesce(d.record_name, d.name, '') AS dns_name,
         d.normalized_record_name AS dns_normalized,
         d.record_type AS dns_record_type,
         d.provider AS dns_provider,
         d.account_id AS dns_account_id,
         d.region AS dns_region,
         d.hosted_zone_id AS dns_hosted_zone_id,
         d.hosted_zone_name AS dns_hosted_zone_name,
         d.targets AS dns_targets,
         d.alias_target_dns_name AS dns_alias_target,
         d.target_cloud_resource_uid AS dns_target_cloud_uid,
         d.zone_cloud_resource_uid AS dns_zone_cloud_uid,
         d.owning_repo_id AS dns_owner_repo
}
RETURN hop_type, linked_cloud_uid,
       dns_uid, dns_name, dns_normalized, dns_record_type, dns_provider,
       dns_account_id, dns_region, dns_hosted_zone_id, dns_hosted_zone_name,
       dns_targets, dns_alias_target, dns_target_cloud_uid, dns_zone_cloud_uid, dns_owner_repo
LIMIT $limit
`
