// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// KubernetesLiveProjectBinding declares this package's verified reducer
// consumption of kubernetes_live object and warning kinds (#12230).
// Build-time metadata only.
var KubernetesLiveProjectBinding = contract.Bind(contract.Binding{
	ID:         "objects/objects_project",
	FamilyID:   "kubernetes_live",
	ReducerDir: "go/internal/reducer/kubernetes/objects",
	Symbol:     "Project",
	Kinds: []string{
		"kubernetes_live.config_map_metadata",
		"kubernetes_live.external_secret",
		"kubernetes_live.gateway_route",
		"kubernetes_live.gitops_application",
		"kubernetes_live.hpa",
		"kubernetes_live.ingress",
		"kubernetes_live.namespace",
		"kubernetes_live.network_policy",
		"kubernetes_live.node",
		"kubernetes_live.pdb",
		"kubernetes_live.persistent_volume",
		"kubernetes_live.persistent_volume_claim",
		"kubernetes_live.platform_resource",
		"kubernetes_live.pod_template",
		"kubernetes_live.secret_metadata",
		"kubernetes_live.service",
		"kubernetes_live.warning",
	},
})
