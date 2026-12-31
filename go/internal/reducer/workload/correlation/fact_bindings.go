// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// KubernetesLiveHandleBinding declares this package's verified reducer consumption of
// kubernetes_live kinds (issue #6629). Build-time metadata only.
var KubernetesLiveHandleBinding = contract.Bind(contract.Binding{
	ID: "correlation/reducer_handle_kubernetes_live", FamilyID: "kubernetes_live",
	ReducerDir: "go/internal/reducer/workload/correlation", Symbol: "Handle",
	Kinds: []string{"kubernetes_live.namespace", "kubernetes_live.pod_template", "kubernetes_live.warning"},
})
