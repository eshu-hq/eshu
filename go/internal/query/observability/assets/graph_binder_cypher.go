// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

type bindingStmt struct {
	assetKind string
	cypher    string
}

type observedCallStmt struct {
	direction string
	cypher    string
}

// Static #12236 workload binding statements. Each starts from a unique-indexed
// Workload.id or KubernetesWorkload.uid anchor, traverses one typed edge to one
// labeled observability node, and applies the caller's scope grant before
// ORDER BY ... LIMIT.
var workloadBindingStmts = []bindingStmt{
	{
		assetKind: AssetKindDashboard,
		cypher: `MATCH (w:Workload {id: $workload_id})<-[:OBSERVES_WORKLOAD]-(n:GrafanaDashboard)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindDashboard,
		cypher: `MATCH (w:KubernetesWorkload {uid: $workload_id})<-[:OBSERVES_WORKLOAD]-(n:GrafanaDashboard)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (w:Workload {id: $workload_id})<-[:MONITORS_WORKLOAD]-(n:AlertRule)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (w:KubernetesWorkload {uid: $workload_id})<-[:MONITORS_WORKLOAD]-(n:AlertRule)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindLogStream,
		cypher: `MATCH (w:Workload {id: $workload_id})<-[:LOGS_FOR]-(n:LokiLogStream)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindLogStream,
		cypher: `MATCH (w:KubernetesWorkload {uid: $workload_id})<-[:LOGS_FOR]-(n:LokiLogStream)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindTracedService,
		cypher: `MATCH (w:Workload {id: $workload_id})<-[:TRACES_WORKLOAD]-(n:TempoService)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid, n.service_name AS service_name
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindTracedService,
		cypher: `MATCH (w:KubernetesWorkload {uid: $workload_id})<-[:TRACES_WORKLOAD]-(n:TempoService)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid, n.service_name AS service_name
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
}

// Static #12236 repository binding statements, anchored on Repository.id:
// DOCUMENTED_IN, OWNED_BY_REPO + PAGES_SERVICE, and repository workloads
// (DEFINES->Workload and DEPLOYS_FROM<-KubernetesGitOpsApplication->SYNCS_RESOURCE->KubernetesWorkload).
var repoBindingStmts = []bindingStmt{
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:DOCUMENTED_IN]-(n:AlertRule)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:OWNED_BY_REPO]-(s:PagerDutyService)<-[:PAGES_SERVICE]-(n:AlertRule)
WHERE ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindDashboard,
		cypher: `MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:OBSERVES_WORKLOAD]-(n:GrafanaDashboard)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindDashboard,
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)<-[:OBSERVES_WORKLOAD]-(n:GrafanaDashboard)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:MONITORS_WORKLOAD]-(n:AlertRule)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)<-[:MONITORS_WORKLOAD]-(n:AlertRule)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindLogStream,
		cypher: `MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:LOGS_FOR]-(n:LokiLogStream)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindLogStream,
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)<-[:LOGS_FOR]-(n:LokiLogStream)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindTracedService,
		cypher: `MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:TRACES_WORKLOAD]-(n:TempoService)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid, n.service_name AS service_name
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindTracedService,
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)<-[:TRACES_WORKLOAD]-(n:TempoService)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid, n.service_name AS service_name
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
}

// Static #12236 PagerDutyService binding statement, anchored on
// PagerDutyService.uid (matching either the derived sha256 uid from provider
// ID or a caller-supplied uid).
var pagerDutyServiceBindingStmts = []bindingStmt{
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (s:PagerDutyService)<-[:PAGES_SERVICE]-(n:AlertRule)
WHERE s.uid IN $service_uids
  AND ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
}

// Static #12236 PagerDutyService workload-level enrichment statements
// (dashboards and alert rules attached to workloads the service supports).
var pagerDutyIncidentWorkloadStmts = []bindingStmt{
	{
		assetKind: AssetKindDashboard,
		cypher: `MATCH (s:PagerDutyService)-[:SUPPORTS_WORKLOAD]->(w:Workload)<-[:OBSERVES_WORKLOAD]-(n:GrafanaDashboard)
WHERE s.uid IN $service_uids
  AND ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (s:PagerDutyService)-[:SUPPORTS_WORKLOAD]->(w:Workload)<-[:MONITORS_WORKLOAD]-(n:AlertRule)
WHERE s.uid IN $service_uids
  AND ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
}

var incidentTriggerRuleStmts = []bindingStmt{
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (inc:Incident)-[:TRIGGERED_BY_RULE]->(n:AlertRule)
WHERE inc.uid IN $incident_uids
  AND ($all_scopes OR coalesce(inc.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
}

var incidentUIDStmts = []bindingStmt{
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (inc:Incident {uid: $uid})-[:TRIGGERED_BY_RULE]->(n:AlertRule)
WHERE ($all_scopes OR coalesce(inc.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (inc:Incident {uid: $uid})-[:AFFECTS_SERVICE]->(s:PagerDutyService)<-[:PAGES_SERVICE]-(n:AlertRule)
WHERE ($all_scopes OR coalesce(inc.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindDashboard,
		cypher: `MATCH (inc:Incident {uid: $uid})-[:AFFECTS_SERVICE]->(s:PagerDutyService)-[:SUPPORTS_WORKLOAD]->(w:Workload)<-[:OBSERVES_WORKLOAD]-(n:GrafanaDashboard)
WHERE ($all_scopes OR coalesce(inc.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(n.scope_id, '') IN $grant_ids)
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
}

var namespaceBindingStmts = []bindingStmt{
	{
		assetKind: AssetKindDashboard,
		cypher: `MATCH (ns:KubernetesNamespace {uid: $uid})<-[:OBSERVES_NAMESPACE]-(n:GrafanaDashboard)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
	{
		assetKind: AssetKindAlertRule,
		cypher: `MATCH (ns:KubernetesNamespace {uid: $uid})<-[:OBSERVES_NAMESPACE]-(n:AlertRule)
WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids
RETURN DISTINCT n.scope_id AS scope_id, n.source_instance_id AS source_instance_id, n.provider_uid AS provider_uid
ORDER BY scope_id, source_instance_id, provider_uid
LIMIT $limit`,
	},
}

var workloadObservedCallStmts = []observedCallStmt{
	{
		direction: "outbound",
		cypher: `MATCH (w:Workload {id: $workload_id})<-[:TRACES_WORKLOAD]-(src:TempoService)-[:OBSERVED_CALLS]->(dst:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       src.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "inbound",
		cypher: `MATCH (w:Workload {id: $workload_id})<-[:TRACES_WORKLOAD]-(dst:TempoService)<-[:OBSERVED_CALLS]-(src:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       dst.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "outbound",
		cypher: `MATCH (w:KubernetesWorkload {uid: $workload_id})<-[:TRACES_WORKLOAD]-(src:TempoService)-[:OBSERVED_CALLS]->(dst:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       src.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "inbound",
		cypher: `MATCH (w:KubernetesWorkload {uid: $workload_id})<-[:TRACES_WORKLOAD]-(dst:TempoService)<-[:OBSERVED_CALLS]-(src:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       dst.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
}

var repoObservedCallStmts = []observedCallStmt{
	{
		direction: "outbound",
		cypher: `MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:TRACES_WORKLOAD]-(src:TempoService)-[:OBSERVED_CALLS]->(dst:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       src.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "inbound",
		cypher: `MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:TRACES_WORKLOAD]-(dst:TempoService)<-[:OBSERVED_CALLS]-(src:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       dst.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "outbound",
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)<-[:TRACES_WORKLOAD]-(src:TempoService)-[:OBSERVED_CALLS]->(dst:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       src.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "inbound",
		cypher: `MATCH (r:Repository {id: $repo_id})<-[:DEPLOYS_FROM]-(:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)<-[:TRACES_WORKLOAD]-(dst:TempoService)<-[:OBSERVED_CALLS]-(src:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       dst.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
}

var pagerDutyObservedCallStmts = []observedCallStmt{
	{
		direction: "outbound",
		cypher: `MATCH (s:PagerDutyService)-[:SUPPORTS_WORKLOAD]->(w:Workload)<-[:TRACES_WORKLOAD]-(src:TempoService)-[:OBSERVED_CALLS]->(dst:TempoService)
WHERE s.uid IN $service_uids
  AND ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       src.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "inbound",
		cypher: `MATCH (s:PagerDutyService)-[:SUPPORTS_WORKLOAD]->(w:Workload)<-[:TRACES_WORKLOAD]-(dst:TempoService)<-[:OBSERVED_CALLS]-(src:TempoService)
WHERE s.uid IN $service_uids
  AND ($all_scopes OR coalesce(s.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       dst.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
}

var tempoServiceObservedCallStmts = []observedCallStmt{
	{
		direction: "outbound",
		cypher: `MATCH (src:TempoService {uid: $uid})-[:OBSERVED_CALLS]->(dst:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       src.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
	{
		direction: "inbound",
		cypher: `MATCH (dst:TempoService {uid: $uid})<-[:OBSERVED_CALLS]-(src:TempoService)
WHERE ($all_scopes OR coalesce(src.scope_id, '') IN $grant_ids)
  AND ($all_scopes OR coalesce(dst.scope_id, '') IN $grant_ids)
RETURN DISTINCT src.service_name AS source_service, src.namespace AS source_namespace,
       dst.service_name AS target_service, dst.namespace AS target_namespace,
       dst.source_instance_id AS source_instance_id
ORDER BY source_service, target_service, source_namespace, target_namespace
LIMIT $limit`,
	},
}
