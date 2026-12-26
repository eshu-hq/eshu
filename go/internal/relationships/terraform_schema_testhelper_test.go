// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

func resetTerraformSchemaRegistryForTest() {
	terraformSchemaBootstrapMu.Lock()
	defer terraformSchemaBootstrapMu.Unlock()
	terraformSchemaRegistryMu.Lock()
	defer terraformSchemaRegistryMu.Unlock()

	terraformResourceExtractors = map[string][]terraformResourceExtractor{}
	terraformSchemaBootstrap = false
	terraformSchemaFSRegisterCalls.Store(0)
}
