// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"fmt"
	"testing"
)

// kubernetesTopologySchemaLabels are the #12231 live topology labels, keyed by
// the read-index name prefix their cluster_id index uses.
var kubernetesTopologySchemaLabels = map[string]string{
	"KubernetesService":            "kubernetes_service",
	"KubernetesIngress":            "kubernetes_ingress",
	"KubernetesNode":               "kubernetes_node",
	"KubernetesPVC":                "kubernetes_pvc",
	"KubernetesSecret":             "kubernetes_secret",
	"KubernetesExternalSecret":     "kubernetes_external_secret",
	"KubernetesGatewayRoute":       "kubernetes_gateway_route",
	"KubernetesGitOpsApplication":  "kubernetes_gitops_application",
	"KubernetesCrossplaneResource": "kubernetes_crossplane_resource",
}

func TestSchemaStatementsContainsKubernetesTopologySchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()
	for label, prefix := range kubernetesTopologySchemaLabels {
		assertContainsStatement(t, stmts, fmt.Sprintf(
			"CREATE CONSTRAINT %s_uid_unique IF NOT EXISTS FOR (n:%s) REQUIRE n.uid IS UNIQUE", labelToSnake(label), label))
		assertContainsStatement(t, stmts, fmt.Sprintf(
			"CREATE INDEX %s_cluster_id IF NOT EXISTS FOR (n:%s) ON (n.cluster_id)", prefix, label))
	}
}
