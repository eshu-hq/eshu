// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package topology persists live Kubernetes topology nodes (KubernetesService,
// KubernetesIngress, KubernetesNode, KubernetesPVC, metadata-only
// KubernetesSecret, KubernetesExternalSecret, KubernetesGatewayRoute,
// KubernetesGitOpsApplication) and the intra-cluster edges between them and
// KubernetesWorkload (OWNS_WORKLOAD, ROUTES_TO_SERVICE, SELECTS_POD,
// SCHEDULED_ON, MOUNTS_PVC, USES_SECRET_REF, MATERIALIZES_SECRET) through the
// storage/cypher Executor seam (#12231).
//
// Node upserts are UNWIND $rows MERGE on uid with every declared property
// SET on every row, so a property an object lost is cleared with SET prop =
// null. Edges are MATCH-MATCH-MERGE, so a missing endpoint writes nothing.
// Every label and relationship type interpolated into Cypher comes from a
// closed vocabulary. Retracts run through sequential Execute, anchor on one
// source label at a time (no label disjunction), name the whole edge
// vocabulary as a typed [rel:A|B] alternation, and scope by scope_id,
// evidence_source, and generation_id. Stale nodes are swept only for a
// complete cluster snapshot.
package topology
