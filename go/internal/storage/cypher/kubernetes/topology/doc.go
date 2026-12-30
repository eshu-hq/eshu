// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package topology persists live Kubernetes topology nodes (KubernetesService,
// KubernetesIngress, KubernetesNode, KubernetesPVC, metadata-only
// KubernetesSecret, KubernetesExternalSecret, KubernetesGatewayRoute,
// KubernetesGitOpsApplication, KubernetesCrossplaneResource) and the
// intra-cluster edges between them and
// KubernetesWorkload (OWNS_WORKLOAD, ROUTES_TO_SERVICE, SELECTS_POD,
// SCHEDULED_ON, MOUNTS_PVC, USES_SECRET_REF, MATERIALIZES_SECRET) through the
// storage/cypher Executor seam (#12231, #13461). It also writes the cross-domain and
// cross-cluster bridges (BACKED_BY, EXPOSED_VIA, READS_REMOTE_SECRET,
// DEPLOYS_FROM, SYNCS_RESOURCE, BINDS_LIVE_WORKLOAD) to CloudResource,
// DNSRecord, Repository, KubernetesWorkload, and WorkloadInstance nodes that
// other domains or cluster scopes own and this package only MATCHes, and reads
// WorkloadInstance candidates for the bridge resolver.
//
// Node upserts are UNWIND $rows MERGE on uid with every declared property
// SET on every row, so a property an object lost is cleared with SET prop =
// null. Edges are MATCH-MATCH-MERGE, so a missing endpoint writes nothing.
// Every label and relationship type interpolated into Cypher comes from a
// closed vocabulary. Retracts run through sequential Execute, anchor on one
// label at a time (no label disjunction), name the whole edge vocabulary as a
// typed [rel:A|B] alternation, and scope by scope_id, evidence_source, and
// generation_id. Bridge retracts key on the desired set per observed source
// (and per observed KubernetesWorkload target for inbound cross-cluster
// SYNCS_RESOURCE) instead of generation_id, so a same-generation reopen is
// correct; a complete snapshot also sweeps prior-generation outbound and
// inbound workload bridges. Stale nodes are swept only for a complete cluster
// snapshot, with desired-uid per-label absent-node retraction available for
// same-generation reopens and isolated kind quarantines.
package topology
