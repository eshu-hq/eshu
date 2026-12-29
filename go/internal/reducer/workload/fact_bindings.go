// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// ECSBindingHandleBinding declares this package's verified reducer
// consumption of the applied-state kind for workload↔ECS-service binding
// (issue #9661, mechanism 1b; wired via awscloud.ECSTfstateStore in
// go/cmd/reducer/cross_scope_readiness_wiring.go for #12221). The ecs_binding
// and workload_cloud paths read active aws_ecs_service terraform_state_resource
// facts produced by terraformstate snapshots. Build-time metadata only.
var ECSBindingHandleBinding = contract.Bind(contract.Binding{
	ID: "workload/reducer_handle_ecs_binding", FamilyID: "terraform_state",
	ReducerDir: "go/internal/reducer/workload", Symbol: "Handle",
	Kinds: []string{"terraform_state_resource"},
})
