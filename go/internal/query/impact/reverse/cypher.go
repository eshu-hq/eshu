// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

// ReverseProvenanceByCloudUIDsCypher resolves provisioning repositories (APPLIED_AS
// <- MATCHES_STATE / TRACKS_STATE / owning_repo_id), build repositories (RUNS_IMAGE
// -> BUILT_FROM directly or via WorkloadInstance), and consuming workloads
// (WorkloadInstance -[:USES]-> CloudResource) for exact CloudResource UIDs.
// Each role arm bounds independently via LIMIT $role_limit so high-cardinality
// consuming_workload or build rows never starve provisioning attribution.
const ReverseProvenanceByCloudUIDsCypher = `
CALL {
  UNWIND $cloud_uids AS target_cloud_uid
  MATCH (c:CloudResource {uid: target_cloud_uid})
  CALL {
    WITH c
    WITH c WHERE c.owning_repo_id IS NOT NULL AND c.owning_repo_id <> ''
    OPTIONAL MATCH (r:Repository {id: c.owning_repo_id})
    RETURN 'provisioning' AS role,
           'owning_repo_id' AS resolution_path,
           c.owning_repo_id AS repo_id,
           coalesce(r.name, '') AS repo_name,
           c.uid AS cloud_uid,
           '' AS state_uid,
           '' AS state_address,
           '' AS tf_resource_name,
           '' AS tf_file_path,
           '' AS backend_uid,
           '' AS image_uid,
           '' AS image_digest,
           '' AS image_ref,
           '' AS instance_id,
           '' AS instance_name,
           '' AS instance_env,
           '' AS instance_repo_id,
           '' AS workload_id,
           '' AS workload_name,
           'OWNING_REPO' AS rel_type,
           'owning_repo_id' AS rel_reason
    UNION
    WITH c
    MATCH (c)<-[:APPLIED_AS]-(s:TerraformStateResource)<-[:MATCHES_STATE]-(t:TerraformResource)<-[:CONTAINS]-(f:File)<-[:REPO_CONTAINS|CONTAINS]-(r:Repository)
    RETURN 'provisioning' AS role,
           'applied_as_matches_state' AS resolution_path,
           r.id AS repo_id,
           coalesce(r.name, '') AS repo_name,
           c.uid AS cloud_uid,
           coalesce(s.uid, s.id, '') AS state_uid,
           coalesce(s.address, '') AS state_address,
           coalesce(t.name, '') AS tf_resource_name,
           coalesce(t.path, f.relative_path, '') AS tf_file_path,
           '' AS backend_uid,
           '' AS image_uid,
           '' AS image_digest,
           '' AS image_ref,
           '' AS instance_id,
           '' AS instance_name,
           '' AS instance_env,
           '' AS instance_repo_id,
           '' AS workload_id,
           '' AS workload_name,
           'APPLIED_AS' AS rel_type,
           'matches_state' AS rel_reason
    UNION
    WITH c
    MATCH (c)<-[:APPLIED_AS]-(s:TerraformStateResource)<-[:TRACKS_STATE]-(b:TerraformBackend)<-[:CONTAINS]-(f:File)<-[:REPO_CONTAINS|CONTAINS]-(r:Repository)
    RETURN 'provisioning' AS role,
           'applied_as_tracks_state' AS resolution_path,
           r.id AS repo_id,
           coalesce(r.name, '') AS repo_name,
           c.uid AS cloud_uid,
           coalesce(s.uid, s.id, '') AS state_uid,
           coalesce(s.address, '') AS state_address,
           '' AS tf_resource_name,
           coalesce(b.path, f.relative_path, '') AS tf_file_path,
           coalesce(b.uid, b.id, '') AS backend_uid,
           '' AS image_uid,
           '' AS image_digest,
           '' AS image_ref,
           '' AS instance_id,
           '' AS instance_name,
           '' AS instance_env,
           '' AS instance_repo_id,
           '' AS workload_id,
           '' AS workload_name,
           'APPLIED_AS' AS rel_type,
           'tracks_state' AS rel_reason
  }
  RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
         state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
         image_uid, image_digest, image_ref,
         instance_id, instance_name, instance_env, instance_repo_id,
         workload_id, workload_name, rel_type, rel_reason
  ORDER BY repo_id, resolution_path, state_uid, cloud_uid
  LIMIT $role_limit
}
RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
       state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
       image_uid, image_digest, image_ref,
       instance_id, instance_name, instance_env, instance_repo_id,
       workload_id, workload_name, rel_type, rel_reason
UNION
CALL {
  UNWIND $cloud_uids AS target_cloud_uid
  MATCH (c:CloudResource {uid: target_cloud_uid})
  CALL {
    WITH c
    MATCH (c)-[:RUNS_IMAGE|AWS_lambda_function_uses_image]->(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
    RETURN 'build' AS role,
           'runs_image_built_from' AS resolution_path,
           r.id AS repo_id,
           coalesce(r.name, '') AS repo_name,
           c.uid AS cloud_uid,
           '' AS state_uid,
           '' AS state_address,
           '' AS tf_resource_name,
           '' AS tf_file_path,
           '' AS backend_uid,
           coalesce(img.uid, img.id, '') AS image_uid,
           coalesce(img.digest, '') AS image_digest,
           coalesce(img.image_ref, img.name, img.digest, '') AS image_ref,
           '' AS instance_id,
           '' AS instance_name,
           '' AS instance_env,
           '' AS instance_repo_id,
           '' AS workload_id,
           '' AS workload_name,
           'RUNS_IMAGE' AS rel_type,
           'built_from' AS rel_reason
    UNION
    WITH c
    MATCH (c)<-[:USES]-(wi:WorkloadInstance)-[:RUNS_IMAGE]->(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
    OPTIONAL MATCH (wi)-[:INSTANCE_OF]->(w:Workload)
    OPTIONAL MATCH (wi)-[:DEPLOYMENT_SOURCE]->(dr:Repository)
    RETURN 'build' AS role,
           'workload_instance_runs_image_built_from' AS resolution_path,
           r.id AS repo_id,
           coalesce(r.name, '') AS repo_name,
           c.uid AS cloud_uid,
           '' AS state_uid,
           '' AS state_address,
           '' AS tf_resource_name,
           '' AS tf_file_path,
           '' AS backend_uid,
           coalesce(img.uid, img.id, '') AS image_uid,
           coalesce(img.digest, '') AS image_digest,
           coalesce(img.image_ref, img.name, img.digest, '') AS image_ref,
           coalesce(wi.id, wi.uid, '') AS instance_id,
           coalesce(wi.name, '') AS instance_name,
           coalesce(wi.environment, '') AS instance_env,
           coalesce(w.repo_id, wi.repo_id, dr.id, '') AS instance_repo_id,
           coalesce(w.id, wi.workload_id, '') AS workload_id,
           coalesce(w.name, wi.name, '') AS workload_name,
           'RUNS_IMAGE' AS rel_type,
           'workload_instance_built_from' AS rel_reason
  }
  RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
         state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
         image_uid, image_digest, image_ref,
         instance_id, instance_name, instance_env, instance_repo_id,
         workload_id, workload_name, rel_type, rel_reason
  ORDER BY repo_id, resolution_path, image_uid, instance_id, cloud_uid
  LIMIT $role_limit
}
RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
       state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
       image_uid, image_digest, image_ref,
       instance_id, instance_name, instance_env, instance_repo_id,
       workload_id, workload_name, rel_type, rel_reason
UNION
CALL {
  UNWIND $cloud_uids AS target_cloud_uid
  MATCH (c:CloudResource {uid: target_cloud_uid})
  MATCH (c)<-[rel:USES]-(wi:WorkloadInstance)
  OPTIONAL MATCH (wi)-[:INSTANCE_OF]->(w:Workload)
  OPTIONAL MATCH (wi)-[:DEPLOYMENT_SOURCE]->(dr:Repository)
  OPTIONAL MATCH (w)<-[:DEFINES]-(wr:Repository)
  RETURN 'consuming_workload' AS role,
         'uses_workload_instance' AS resolution_path,
         coalesce(w.repo_id, wi.repo_id, dr.id, wr.id, '') AS repo_id,
         coalesce(dr.name, wr.name, '') AS repo_name,
         c.uid AS cloud_uid,
         '' AS state_uid,
         '' AS state_address,
         '' AS tf_resource_name,
         '' AS tf_file_path,
         '' AS backend_uid,
         '' AS image_uid,
         '' AS image_digest,
         '' AS image_ref,
         coalesce(wi.id, wi.uid, '') AS instance_id,
         coalesce(wi.name, '') AS instance_name,
         coalesce(wi.environment, '') AS instance_env,
         coalesce(w.repo_id, wi.repo_id, dr.id, wr.id, '') AS instance_repo_id,
         coalesce(w.id, wi.workload_id, '') AS workload_id,
         coalesce(w.name, wi.name, '') AS workload_name,
         type(rel) AS rel_type,
         coalesce(rel.reason, rel.evidence_type, 'uses') AS rel_reason
  ORDER BY repo_id, instance_id, workload_id, cloud_uid
  LIMIT $role_limit
}
RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
       state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
       image_uid, image_digest, image_ref,
       instance_id, instance_name, instance_env, instance_repo_id,
       workload_id, workload_name, rel_type, rel_reason
`

// ReverseProvenanceByStateUIDsCypher resolves provisioning repositories and linked
// CloudResource consumption/build provenance for TerraformStateResource anchors.
// Each role arm bounds independently via LIMIT $role_limit so high-cardinality
// consuming_workload rows never starve provisioning attribution.
const ReverseProvenanceByStateUIDsCypher = `
CALL {
  UNWIND $state_uids AS target_state_uid
  MATCH (s:TerraformStateResource {uid: target_state_uid})
  CALL {
    WITH s
    MATCH (s)<-[:MATCHES_STATE]-(t:TerraformResource)<-[:CONTAINS]-(f:File)<-[:REPO_CONTAINS|CONTAINS]-(r:Repository)
    RETURN 'provisioning' AS role,
           'matches_state' AS resolution_path,
           r.id AS repo_id,
           coalesce(r.name, '') AS repo_name,
           '' AS cloud_uid,
           coalesce(s.uid, s.id, '') AS state_uid,
           coalesce(s.address, '') AS state_address,
           coalesce(t.name, '') AS tf_resource_name,
           coalesce(t.path, f.relative_path, '') AS tf_file_path,
           '' AS backend_uid,
           '' AS image_uid,
           '' AS image_digest,
           '' AS image_ref,
           '' AS instance_id,
           '' AS instance_name,
           '' AS instance_env,
           '' AS instance_repo_id,
           '' AS workload_id,
           '' AS workload_name,
           'MATCHES_STATE' AS rel_type,
           'matches_state' AS rel_reason
    UNION
    WITH s
    MATCH (s)<-[:TRACKS_STATE]-(b:TerraformBackend)<-[:CONTAINS]-(f:File)<-[:REPO_CONTAINS|CONTAINS]-(r:Repository)
    RETURN 'provisioning' AS role,
           'tracks_state' AS resolution_path,
           r.id AS repo_id,
           coalesce(r.name, '') AS repo_name,
           '' AS cloud_uid,
           coalesce(s.uid, s.id, '') AS state_uid,
           coalesce(s.address, '') AS state_address,
           '' AS tf_resource_name,
           coalesce(b.path, f.relative_path, '') AS tf_file_path,
           coalesce(b.uid, b.id, '') AS backend_uid,
           '' AS image_uid,
           '' AS image_digest,
           '' AS image_ref,
           '' AS instance_id,
           '' AS instance_name,
           '' AS instance_env,
           '' AS instance_repo_id,
           '' AS workload_id,
           '' AS workload_name,
           'TRACKS_STATE' AS rel_type,
           'tracks_state' AS rel_reason
  }
  RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
         state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
         image_uid, image_digest, image_ref,
         instance_id, instance_name, instance_env, instance_repo_id,
         workload_id, workload_name, rel_type, rel_reason
  ORDER BY repo_id, resolution_path, state_uid
  LIMIT $role_limit
}
RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
       state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
       image_uid, image_digest, image_ref,
       instance_id, instance_name, instance_env, instance_repo_id,
       workload_id, workload_name, rel_type, rel_reason
UNION
CALL {
  UNWIND $state_uids AS target_state_uid
  MATCH (s:TerraformStateResource {uid: target_state_uid})
  MATCH (s)-[:APPLIED_AS]->(c:CloudResource)<-[rel:USES]-(wi:WorkloadInstance)
  OPTIONAL MATCH (wi)-[:INSTANCE_OF]->(w:Workload)
  OPTIONAL MATCH (wi)-[:DEPLOYMENT_SOURCE]->(dr:Repository)
  OPTIONAL MATCH (w)<-[:DEFINES]-(wr:Repository)
  RETURN 'consuming_workload' AS role,
         'applied_as_uses_workload_instance' AS resolution_path,
         coalesce(w.repo_id, wi.repo_id, dr.id, wr.id, '') AS repo_id,
         coalesce(dr.name, wr.name, '') AS repo_name,
         c.uid AS cloud_uid,
         coalesce(s.uid, s.id, '') AS state_uid,
         coalesce(s.address, '') AS state_address,
         '' AS tf_resource_name,
         '' AS tf_file_path,
         '' AS backend_uid,
         '' AS image_uid,
         '' AS image_digest,
         '' AS image_ref,
         coalesce(wi.id, wi.uid, '') AS instance_id,
         coalesce(wi.name, '') AS instance_name,
         coalesce(wi.environment, '') AS instance_env,
         coalesce(w.repo_id, wi.repo_id, dr.id, wr.id, '') AS instance_repo_id,
         coalesce(w.id, wi.workload_id, '') AS workload_id,
         coalesce(w.name, wi.name, '') AS workload_name,
         type(rel) AS rel_type,
         coalesce(rel.reason, rel.evidence_type, 'uses') AS rel_reason
  ORDER BY repo_id, instance_id, workload_id, cloud_uid, state_uid
  LIMIT $role_limit
}
RETURN role, resolution_path, repo_id, repo_name, cloud_uid,
       state_uid, state_address, tf_resource_name, tf_file_path, backend_uid,
       image_uid, image_digest, image_ref,
       instance_id, instance_name, instance_env, instance_repo_id,
       workload_id, workload_name, rel_type, rel_reason
`
